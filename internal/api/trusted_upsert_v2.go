package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/groups"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"

	"github.com/google/uuid"
)

// Trusted Upsert V2
// -----------------
// Zero-breaking addition:
// - Keeps legacy endpoints unchanged.
// - Adds atomic (device + memberships) upsert.
// - Enforces mandatory role + location in BACKEND.
// - Allows firmware single-select (0..1).
// - Applies name fallback: if name empty -> use dtype.
//
// Request shape is intentionally explicit to avoid guessing kinds:
//
//	{
//	  "device": { ...trusted.DeviceInfo... },
//	  "memberships": {
//	     "role": ["<group_id>"],
//	     "location": ["<group_id>"],
//	     "firmware": ["<group_id>"],
//	     "tag": ["..."],
//	  }
//	}
func (s *Server) handleTrustedUpsertV2(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	type Req struct {
		Device      trusted.DeviceInfo  `json:"device"`
		Memberships map[string][]string `json:"memberships"`
		Topology    *struct {
			UpstreamMac   string `json:"upstream_mac"`
			DownstreamMac string `json:"downstream_mac"`
		} `json:"topology,omitempty"`
		// future-proof fields (ignored for now): e.g. onboarding overrides
		_ map[string]any `json:"-"`
	}

	var req Req
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_json"})
		return
	}

	mac := strings.TrimSpace(req.Device.MAC)
	if mac == "" {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "missing_mac"})
		return
	}
	req.Device.MAC = mac

	// Snapshot before (best-effort) for audit/change history.
	action := "create"
	var before any
	previousLocationID := ""
	if bd, bm, err := trusted.GetByMAC(mac); err == nil && bd != nil {
		action = "update"
		// Keep the stored MAC spelling across inventory, membership, monitoring,
		// and the subsequent topology operation for this existing device.
		mac = bd.MAC
		req.Device.MAC = bd.MAC
		before = map[string]any{"device": bd, "memberships": bm}
		if xs := bm["location"]; len(xs) > 0 {
			previousLocationID = strings.TrimSpace(xs[0])
		}
	}

	// Name fallback: if empty, use dtype (project rule)
	if strings.TrimSpace(req.Device.Name) == "" {
		dt := strings.TrimSpace(req.Device.DType)
		if dt != "" {
			req.Device.Name = dt
		}
	}

	// Current IPv4 ownership is unique across Managed devices. Do not merge or
	// overwrite another device just because the same IP was observed.
	if ip := strings.TrimSpace(req.Device.IPv4); ip != "" {
		if otherMAC, err := trusted.FindIPConflict(ip, mac); err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "ip_conflict_check_failed"})
			return
		} else if otherMAC != "" {
			json.NewEncoder(w).Encode(map[string]any{
				"ok": false, "error": "ip_conflict", "ipv4": ip, "owner_mac": otherMAC,
			})
			return
		}
	}

	// Collect all requested group IDs (across kinds) for orchestration validation.
	allIDs := make([]string, 0, 16)
	for _, ids := range req.Memberships {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			allIDs = append(allIDs, id)
		}
	}

	// Mandatory enforcement:
	// - exactly 1 role
	// - exactly 1 location
	// - firmware max 1
	if err := validateTrustedV2MandatoryMemberships(req.Memberships); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// Validate that the provided group IDs actually exist and match their intended group_type.
	if err := validateMembershipIDsAgainstGroups(req.Memberships); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// V1.9 Smart Onboarding: Inventory is the authoritative core save.
	// Monitoring, topology and control are downstream subsystems and must not make
	// a valid Managed-device save look like it failed. The device + memberships
	// are already atomic inside trusted.db; derived monitoring state is reconciled
	// immediately when possible and returned as a warning when it is temporarily
	// unavailable.
	now := time.Now().Format("2006-01-02 15:04:05")
	if req.Device.FirstSeen == "" {
		req.Device.FirstSeen = now
	}
	req.Device.LastSeen = now

	if err := trusted.UpsertDeviceWithMembershipsV2(req.Device, req.Memberships); err != nil {
		// A second writer can claim the IP after the friendly preflight check.
		// The DB trigger remains authoritative; present the same actionable
		// conflict response rather than a raw SQLite constraint message.
		if strings.Contains(err.Error(), "ipv4_conflict") {
			ownerMAC, lookupErr := trusted.FindIPConflict(req.Device.IPv4, mac)
			if lookupErr == nil {
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "ip_conflict", "ipv4": req.Device.IPv4, "owner_mac": ownerMAC})
				return
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	warnings := make([]map[string]string, 0, 3)
	if err := ApplyTrustedMembershipOrchestration(mac, allIDs); err != nil {
		_ = enqueueTrustedReconcile(mac, "membership_orchestration", err.Error())
		warnings = append(warnings, map[string]string{
			"code":   "monitoring_sync_pending",
			"detail": err.Error(),
		})
	} else if trusted.DB() != nil {
		_, _ = trusted.DB().Exec(`DELETE FROM device_reconcile_queue WHERE mac=?`, mac)
	}

	// V2.0.1: software is observational metadata, not a persisted Group kind.
	// Do not synthesize non-existent software-* group memberships.

	// Optional: apply topology relationships (parent/child) using topology_links.
	// This is part of the "single source of truth" onboarding flow:
	// when a trusted device is added/edited, user can wire its upstream/downstream once.
	if req.Topology != nil {
		up := strings.TrimSpace(req.Topology.UpstreamMac)
		down := strings.TrimSpace(req.Topology.DownstreamMac)

		locID := ""
		if ids := req.Memberships["location"]; len(ids) > 0 {
			locID = strings.TrimSpace(ids[0])
		}
		// Device topology + location topology represent one user instruction. Apply both
		// inside one transaction so a validation/SQL failure cannot leave half-applied topology.
		if err := applyTrustedTopologyTransaction(locID, mac, up, down); err != nil {
			warnings = append(warnings, map[string]string{
				"code":   "topology_not_applied",
				"detail": err.Error(),
			})
		}
	}

	// V2.0 topology-safe Location move: changing only the Location no longer leaves
	// stale location-level projections behind. The device graph remains authoritative;
	// we rebuild only projections touching this MAC inside one transaction.
	currentLocationID := ""
	if xs := req.Memberships["location"]; len(xs) > 0 {
		currentLocationID = strings.TrimSpace(xs[0])
	}
	if req.Topology == nil && previousLocationID != "" && currentLocationID != "" && previousLocationID != currentLocationID {
		if err := reconcileLocationProjectionForMovedDevice(mac); err != nil {
			warnings = append(warnings, map[string]string{"code": "topology_location_move_pending", "detail": err.Error()})
		}
	}

	// Snapshot after (best-effort) for audit/change history.
	var after any
	if ad, am, err := trusted.GetByMAC(mac); err == nil && ad != nil {
		after = map[string]any{"device": ad, "memberships": am}
	}
	_ = audit.Emit(trusted.DB(), audit.Event{
		EntityType: "trusted",
		EntityID:   mac,
		Action:     action,
		Before:     before,
		After:      after,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/trusted/upsert_v2", "core_saved": true, "warning_count": len(warnings)},
	})

	json.NewEncoder(w).Encode(map[string]any{"ok": true, "warnings": warnings})
}

func applyTrustedTopologyTransaction(currentLocationID, currentMac, upstreamMac, downstreamMac string) error {
	db := trusted.DB()
	if db == nil {
		return nil
	}
	if strings.TrimSpace(currentLocationID) == "" {
		return errorsNew("missing_location_group")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := applyTrustedDeviceTopologyLinksTx(tx, currentMac, upstreamMac, downstreamMac); err != nil {
		return err
	}
	if err := applyTrustedLocationTopologyLinksTx(tx, currentLocationID, currentMac, upstreamMac, downstreamMac); err != nil {
		return err
	}
	return tx.Commit()
}

func applyTrustedLocationTopologyLinksTx(tx *sql.Tx, currentLocationID, currentMac, upstreamMac, downstreamMac string) error {
	curr := strings.ToLower(strings.TrimSpace(currentMac))
	up := strings.ToLower(strings.TrimSpace(upstreamMac))
	down := strings.ToLower(strings.TrimSpace(downstreamMac))
	now := time.Now().UTC().Format(time.RFC3339)

	if upstreamMac == "" {
		if _, err := tx.Exec(`UPDATE topology_links SET enabled=0, updated_at=? WHERE enabled=1 AND lower(downstream_device_mac)=lower(?)`, now, curr); err != nil {
			return err
		}
	}
	// An empty downstream selector means this request does not choose a child.
	// It must never disconnect every branch fed by a switch or site gateway.

	if up != "" {
		upLoc, err := findLocationForDeviceMacTx(tx, up)
		if err != nil {
			return err
		}
		if upLoc != "" && upLoc != currentLocationID {
			if _, err := topology.CreateLinkTx(tx, topology.TopologyLink{
				FromLocationID: upLoc, ToLocationID: currentLocationID, Enabled: true,
				UpstreamDeviceMAC: &up, DownstreamDeviceMAC: &curr, Priority: 1,
			}, nil); err != nil {
				return err
			}
		}
	}
	if down != "" {
		downLoc, err := findLocationForDeviceMacTx(tx, down)
		if err != nil {
			return err
		}
		if downLoc != "" && downLoc != currentLocationID {
			if _, err := topology.CreateLinkTx(tx, topology.TopologyLink{
				FromLocationID: currentLocationID, ToLocationID: downLoc, Enabled: true,
				UpstreamDeviceMAC: &curr, DownstreamDeviceMAC: &down, Priority: 1,
			}, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyTrustedDeviceTopologyLinksTx(tx *sql.Tx, currentMac, upstreamMac, downstreamMac string) error {
	curr := strings.ToLower(strings.TrimSpace(currentMac))
	up := strings.ToLower(strings.TrimSpace(upstreamMac))
	down := strings.ToLower(strings.TrimSpace(downstreamMac))
	now := time.Now().UTC().Format(time.RFC3339)

	if strings.TrimSpace(upstreamMac) == "" {
		if _, err := tx.Exec(`UPDATE device_topology_links SET enabled=0, updated_at=? WHERE enabled=1 AND lower(downstream_device_mac)=lower(?)`, now, curr); err != nil {
			return err
		}
	}
	// Clearing all outgoing links is a separate, explicit operation. The legacy
	// one-child field cannot safely represent a parent with multiple children.
	if up != "" {
		if err := upsertDeviceTopologyLinkTx(tx, up, curr, 1, true); err != nil {
			return err
		}
	}
	if down != "" {
		if err := upsertDeviceTopologyLinkTx(tx, curr, down, 1, true); err != nil {
			return err
		}
	}
	return nil
}

func upsertDeviceTopologyLinkTx(tx *sql.Tx, up, down string, priority int, enabled bool) error {
	up = strings.ToLower(strings.TrimSpace(up))
	down = strings.ToLower(strings.TrimSpace(down))
	if up == "" || down == "" {
		return nil
	}
	if priority <= 0 {
		priority = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if enabled {
		if _, err := tx.Exec(`UPDATE device_topology_links SET enabled=0, updated_at=? WHERE enabled=1 AND lower(downstream_device_mac)=lower(?)`, now, down); err != nil {
			return err
		}
	}
	var existingID string
	err := tx.QueryRow(`SELECT id FROM device_topology_links WHERE lower(upstream_device_mac)=lower(?) AND lower(downstream_device_mac)=lower(?) LIMIT 1`, up, down).Scan(&existingID)
	if err == nil && strings.TrimSpace(existingID) != "" {
		en := 1
		if !enabled {
			en = 0
		}
		_, err = tx.Exec(`UPDATE device_topology_links SET priority=?, enabled=?, updated_at=? WHERE id=?`, priority, en, now, existingID)
		return err
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	en := 1
	if !enabled {
		en = 0
	}
	_, err = tx.Exec(`INSERT INTO device_topology_links(id, upstream_device_mac, downstream_device_mac, priority, enabled, created_at, updated_at) VALUES(?, ?, ?, ?, ?, ?, ?)`, id, up, down, priority, en, now, now)
	return err
}

func findLocationForDeviceMacTx(tx *sql.Tx, mac string) (string, error) {
	var loc string
	err := tx.QueryRow(`
		SELECT m.group_id
		FROM device_group_memberships m
		JOIN groups g ON g.id = m.group_id
		WHERE lower(m.mac)=lower(?) AND lower(g.group_type)='location'
		LIMIT 1
	`, mac).Scan(&loc)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(loc), nil
}

func reconcileLocationProjectionForMovedDevice(mac string) error {
	db := trusted.DB()
	if db == nil {
		return nil
	}
	mac = strings.ToLower(strings.TrimSpace(mac))
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	type edge struct {
		up, down string
		priority int
	}
	rows, err := tx.Query(`SELECT upstream_device_mac,downstream_device_mac,priority FROM device_topology_links WHERE enabled=1 AND (lower(upstream_device_mac)=lower(?) OR lower(downstream_device_mac)=lower(?))`, mac, mac)
	if err != nil {
		return err
	}
	var edges []edge
	for rows.Next() {
		var e edge
		if err := rows.Scan(&e.up, &e.down, &e.priority); err != nil {
			rows.Close()
			return err
		}
		edges = append(edges, e)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err = tx.Exec(`UPDATE topology_links SET enabled=0,updated_at=? WHERE enabled=1 AND (lower(upstream_device_mac)=lower(?) OR lower(downstream_device_mac)=lower(?))`, now, mac, mac); err != nil {
		return err
	}
	for _, e := range edges {
		up := strings.ToLower(strings.TrimSpace(e.up))
		down := strings.ToLower(strings.TrimSpace(e.down))
		upLoc, err := findLocationForDeviceMacTx(tx, up)
		if err != nil {
			return err
		}
		downLoc, err := findLocationForDeviceMacTx(tx, down)
		if err != nil {
			return err
		}
		if upLoc == "" || downLoc == "" || upLoc == downLoc {
			continue
		}
		upCopy, downCopy := up, down
		if _, err := topology.CreateLinkTx(tx, topology.TopologyLink{FromLocationID: upLoc, ToLocationID: downLoc, UpstreamDeviceMAC: &upCopy, DownstreamDeviceMAC: &downCopy, Priority: e.priority, Enabled: true}, nil); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validateTrustedV2MandatoryMemberships(m map[string][]string) error {
	role := m["role"]
	loc := m["location"]
	firm := m["firmware"]

	// role mandatory, single-select
	if len(role) != 1 || strings.TrimSpace(role[0]) == "" {
		return ErrNoRoleGroupAssigned
	}
	// location mandatory, single-select
	if len(loc) != 1 || strings.TrimSpace(loc[0]) == "" {
		return errorsNew("missing_location_group")
	}
	// firmware optional, single-select
	if len(firm) > 1 {
		return errorsNew("multiple_firmware_groups_not_allowed")
	}
	return nil
}

func validateMembershipIDsAgainstGroups(m map[string][]string) error {
	// Load all groups once
	gs, err := groups.List(trusted.DB())
	if err != nil {
		return err
	}
	byID := make(map[string]groups.Group, len(gs))
	for _, g := range gs {
		byID[g.ID] = g
	}

	check := func(kind string, expectedType string, max int) error {
		ids := m[kind]
		if max >= 0 && len(ids) > max {
			return errorsNew("too_many_" + kind)
		}
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			g, ok := byID[id]
			if !ok {
				return errorsNew("unknown_group_id")
			}
			if expectedType != "" && strings.ToLower(strings.TrimSpace(g.GroupType)) != expectedType {
				return errorsNew("wrong_group_type")
			}
		}
		return nil
	}

	// Mandatory kinds must match their group_type.
	if err := check("role", "role", 1); err != nil {
		return err
	}
	if err := check("location", "location", 1); err != nil {
		return err
	}
	if err := check("firmware", "firmware", 1); err != nil {
		return err
	}
	// Tags remain multi-select, but must still reference a real tag group.
	if err := check("tag", "tag", -1); err != nil {
		return err
	}

	return nil
}

// local tiny helper to avoid importing errors in many places while keeping error text stable.
func errorsNew(s string) error { return &simpleErr{s: s} }

type simpleErr struct{ s string }

func (e *simpleErr) Error() string { return e.s }
