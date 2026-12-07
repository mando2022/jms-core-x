package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"

	"github.com/google/uuid"
)

type managedTopologyDevice struct {
	MAC        string `json:"mac"`
	Name       string `json:"name"`
	IPv4       string `json:"ipv4"`
	LocationID string `json:"location_id"`
}

type managedTopologyEdge struct {
	ID         string `json:"id"`
	Upstream   string `json:"upstream_mac"`
	Downstream string `json:"downstream_mac"`
	Priority   int    `json:"priority"`
	Enabled    bool   `json:"enabled"`
}

func canonicalTopologyMAC(v string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(v, "-", ":")))
}

func (s *Server) handleTopologyDeviceLinksList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted_db_not_ready", http.StatusServiceUnavailable)
		return
	}
	rows, err := db.Query(`SELECT d.mac, COALESCE(d.name,''), COALESCE(d.ipv4,''), COALESCE(m.group_id,'')
		FROM trusted_devices d LEFT JOIN device_group_memberships m
		ON lower(m.mac)=lower(d.mac) AND lower(m.kind)='location' ORDER BY d.name, d.mac`)
	if err != nil {
		http.Error(w, "device_list_failed", http.StatusInternalServerError)
		return
	}
	devices := make([]managedTopologyDevice, 0)
	for rows.Next() {
		var d managedTopologyDevice
		if err = rows.Scan(&d.MAC, &d.Name, &d.IPv4, &d.LocationID); err != nil {
			break
		}
		devices = append(devices, d)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		http.Error(w, "device_list_failed", http.StatusInternalServerError)
		return
	}
	links, err := readManagedTopologyEdges(db)
	if err != nil {
		http.Error(w, "device_links_failed", http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "devices": devices, "links": links})
}

type topologyEdgeReader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func readManagedTopologyEdges(db topologyEdgeReader) ([]managedTopologyEdge, error) {
	rows, err := db.Query(`SELECT id, upstream_device_mac, downstream_device_mac, priority, enabled
		FROM device_topology_links ORDER BY enabled DESC, upstream_device_mac, downstream_device_mac, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := make([]managedTopologyEdge, 0)
	for rows.Next() {
		var l managedTopologyEdge
		var enabled int
		if err := rows.Scan(&l.ID, &l.Upstream, &l.Downstream, &l.Priority, &enabled); err != nil {
			return nil, err
		}
		l.Enabled = enabled != 0
		links = append(links, l)
	}
	return links, rows.Err()
}

// Build the post-change graph without mutating any existing branch. Reboot and
// map consumers must agree about the parent of every managed device.
func planManagedDeviceParent(links []managedTopologyEdge, child, parent string) error {
	active := make([]topology.DeviceTopologyEdge, 0, len(links)+1)
	for _, l := range links {
		if l.Enabled && canonicalTopologyMAC(l.Downstream) != child {
			active = append(active, topology.DeviceTopologyEdge{ID: l.ID, Upstream: l.Upstream, Downstream: l.Downstream, Priority: l.Priority})
		}
	}
	if parent != "" {
		active = append(active, topology.DeviceTopologyEdge{ID: "candidate", Upstream: parent, Downstream: child, Priority: 1})
	}
	_, err := topology.PlanDeviceExecutionFromEdges(active, []string{child}, topology.OrderManual)
	return err
}

// Set a device's parent, or clear only that device's incoming link. Outgoing
// links are never touched, so editing one child cannot disconnect its siblings.
func (s *Server) handleTopologyDeviceParent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ChildMAC  string `json:"child_mac"`
		ParentMAC string `json:"parent_mac"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid_json", http.StatusBadRequest)
		return
	}
	child, parent := canonicalTopologyMAC(req.ChildMAC), canonicalTopologyMAC(req.ParentMAC)
	if !trusted.IsValidMAC(child) || (parent != "" && (!trusted.IsValidMAC(parent) || parent == child)) {
		http.Error(w, "invalid_device_link", http.StatusBadRequest)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted_db_not_ready", http.StatusServiceUnavailable)
		return
	}
	trusted.DbMu.Lock()
	tx, err := db.Begin()
	if err != nil {
		trusted.DbMu.Unlock()
		http.Error(w, "topology_write_failed", http.StatusInternalServerError)
		return
	}
	defer func() { _ = tx.Rollback(); trusted.DbMu.Unlock() }()
	for _, mac := range []string{child, parent} {
		if mac == "" {
			continue
		}
		var count int
		if err = tx.QueryRow(`SELECT COUNT(*) FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, mac).Scan(&count); err != nil || count != 1 {
			http.Error(w, "managed_device_not_found", http.StatusBadRequest)
			return
		}
	}
	links, err := readManagedTopologyEdges(tx)
	if err != nil {
		http.Error(w, "device_links_failed", http.StatusInternalServerError)
		return
	}
	// Reuse the reboot planner's graph validation so a link accepted here can
	// never introduce a cycle or a second active parent into its execution graph.
	if err = planManagedDeviceParent(links, child, parent); err != nil {
		http.Error(w, "invalid_device_graph: "+err.Error(), http.StatusConflict)
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err = tx.Exec(`UPDATE device_topology_links SET enabled=0, updated_at=?
		WHERE enabled=1 AND lower(replace(downstream_device_mac,'-',':'))=?`, now, child); err != nil {
		http.Error(w, "topology_write_failed", http.StatusInternalServerError)
		return
	}
	if parent != "" {
		var id string
		err = tx.QueryRow(`SELECT id FROM device_topology_links
			WHERE lower(replace(upstream_device_mac,'-',':'))=? AND lower(replace(downstream_device_mac,'-',':'))=?
			ORDER BY id LIMIT 1`, parent, child).Scan(&id)
		if err == sql.ErrNoRows {
			id = strings.ReplaceAll(uuid.NewString(), "-", "")
			_, err = tx.Exec(`INSERT INTO device_topology_links(id,upstream_device_mac,downstream_device_mac,priority,enabled,created_at,updated_at)
				VALUES(?,?,?,?,1,?,?)`, id, parent, child, 1, now, now)
		} else if err == nil {
			_, err = tx.Exec(`UPDATE device_topology_links SET enabled=1,priority=1,updated_at=? WHERE id=?`, now, id)
		}
		if err != nil {
			http.Error(w, "topology_write_failed", http.StatusInternalServerError)
			return
		}
	}
	if err = tx.Commit(); err != nil {
		http.Error(w, "topology_write_failed", http.StatusInternalServerError)
		return
	}
	_ = audit.Emit(db, audit.Event{EntityType: "device_topology", EntityID: child,
		Action: "set_parent", After: map[string]string{"parent_mac": parent},
		Meta: map[string]any{"source": "api", "endpoint": "/api/topology/devices/parent"}})
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "child_mac": child, "parent_mac": parent})
}
