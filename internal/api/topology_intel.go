package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

// --- Sprint: Explainable Topology (devices + trace) ---

type TopologyLocationDevice struct {
	MAC   string `json:"mac"`
	IPv4  string `json:"ipv4"`
	Name  string `json:"name"`
	DType string `json:"dtype"`

	// Health (optional; from ping v2)
	State              string   `json:"state,omitempty"`
	Confidence         int      `json:"confidence,omitempty"`
	AvgLatencyMs       float64  `json:"avg_latency_ms,omitempty"`
	LossRate           float64  `json:"loss_rate,omitempty"`
	UpdatedAt          string   `json:"updated_at,omitempty"`
	DataAgeSec         int      `json:"data_age_sec,omitempty"`
	MonitoringEvidence []string `json:"monitoring_evidence,omitempty"`
	FlapTransitions    int      `json:"flap_transitions,omitempty"`
}

func (s *Server) handleTopologyLocationDevices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	locationID := strings.TrimSpace(r.URL.Query().Get("location_id"))
	if locationID == "" {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "location_id required"})
		return
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "devices": []TopologyLocationDevice{}})
		return
	}

	rows, err := db.Query(`
		SELECT d.mac, d.ipv4, d.name, d.dtype
		FROM trusted_devices d
		JOIN device_group_memberships m ON m.mac = d.mac
		WHERE m.group_id = ?
		ORDER BY d.name, d.mac
	`, locationID)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	devs := make([]TopologyLocationDevice, 0)
	macs := make([]string, 0)
	for rows.Next() {
		var d TopologyLocationDevice
		if err := rows.Scan(&d.MAC, &d.IPv4, &d.Name, &d.DType); err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		devs = append(devs, d)
		macs = append(macs, d.MAC)
	}
	if err := rows.Err(); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// Attach ping v2 health if available.
	if PingDB != nil && PingDB.SQL != nil && len(macs) > 0 {
		health, _ := loadDeviceHealthIntel(macs)

		// Device-level inference (additive): if a device appears offline by ping but has downstream devices online,
		// show it as a monitoring issue (ICMP blocked) rather than a hard outage.
		devState := map[string]string{}
		for _, mac := range macs {
			if h, ok := health[mac]; ok {
				devState[mac] = h.State
			}
		}
		links, _ := topology.ListLinks(db)
		// Load downstream device states (may be outside this location) for upstream devices in this location.
		needDown := map[string]bool{}
		for _, l := range links {
			if !l.Enabled || l.UpstreamDeviceMAC == nil || l.DownstreamDeviceMAC == nil {
				continue
			}
			u := strings.TrimSpace(*l.UpstreamDeviceMAC)
			d := strings.TrimSpace(*l.DownstreamDeviceMAC)
			if u == "" || d == "" {
				continue
			}
			if _, ok := devState[u]; !ok {
				continue
			}
			if _, ok := devState[d]; ok {
				continue
			}
			needDown[d] = true
		}
		if len(needDown) > 0 {
			ids := make([]string, 0, len(needDown))
			for id := range needDown {
				ids = append(ids, id)
			}
			extra, _ := loadDeviceHealthIntel(ids)
			for id, h := range extra {
				devState[id] = h.State
			}
		}
		miEvidence := inferMonitoringIssue(links, devState)
		flapTransitions := inferFlapping(10*time.Minute, 3, devState)

		for i := range devs {
			if h, ok := health[devs[i].MAC]; ok {
				// Apply inferred state if present.
				if st, ok2 := devState[devs[i].MAC]; ok2 && strings.TrimSpace(st) != "" {
					devs[i].State = st
				} else {
					devs[i].State = h.State
				}
				if devs[i].State == "monitoring_issue" {
					if ev, ok3 := miEvidence[devs[i].MAC]; ok3 && len(ev) > 0 {
						devs[i].MonitoringEvidence = ev
					}
				}
				if devs[i].State == "flapping" {
					if n, ok3 := flapTransitions[devs[i].MAC]; ok3 {
						devs[i].FlapTransitions = n
					}
				}
				devs[i].Confidence = h.Confidence
				devs[i].AvgLatencyMs = h.AvgLatencyMs
				devs[i].LossRate = h.LossRate
				devs[i].UpdatedAt = h.UpdatedAt
				devs[i].DataAgeSec = h.DataAgeSec
			}
		}
	}

	json.NewEncoder(w).Encode(map[string]any{"ok": true, "devices": devs})
}

type deviceHealthIntel struct {
	State        string
	Confidence   int
	AvgLatencyMs float64
	LossRate     float64
	UpdatedAt    string
	DataAgeSec   int
}

func loadDeviceHealthIntel(deviceIDs []string) (map[string]deviceHealthIntel, error) {
	out := map[string]deviceHealthIntel{}
	if PingDB == nil || PingDB.SQL == nil || len(deviceIDs) == 0 {
		return out, nil
	}
	// Build an IN (...) list safely.
	placeholders := make([]string, 0, len(deviceIDs))
	args := make([]any, 0, len(deviceIDs))
	for _, id := range deviceIDs {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	q := "SELECT device_id, state, confidence, avg_latency_ms, loss_rate, updated_at FROM device_health WHERE device_id IN (" + strings.Join(placeholders, ",") + ")"
	rows, err := PingDB.SQL.Query(q, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, st, updated string
		var conf int
		var avg, loss float64
		if err := rows.Scan(&id, &st, &conf, &avg, &loss, &updated); err != nil {
			return out, err
		}
		ageSec := 0
		if strings.TrimSpace(updated) != "" {
			// parseSQLiteTime is defined in topology.go (same package).
			ageSec = int(time.Since(parseSQLiteTime(updated)).Seconds())
			if ageSec < 0 {
				ageSec = 0
			}
		}
		out[id] = deviceHealthIntel{State: st, Confidence: conf, AvgLatencyMs: avg, LossRate: loss, UpdatedAt: updated, DataAgeSec: ageSec}
	}
	return out, rows.Err()
}

type TopologyTraceStep struct {
	LocationID               string `json:"location_id"`
	Name                     string `json:"name"`
	Status                   string `json:"status,omitempty"`
	Cause                    string `json:"cause,omitempty"`
	EffectiveStatus          string `json:"effective_status,omitempty"`
	LocalStatus              string `json:"local_status,omitempty"`
	UplinkStatus             string `json:"uplink_status,omitempty"`
	ViaLinkID                string `json:"via_link_id,omitempty"`
	ViaUpstreamDeviceMAC     string `json:"via_upstream_device_mac,omitempty"`
	ViaPriority              int    `json:"via_priority,omitempty"`
	UpstreamDeviceState      string `json:"upstream_device_state,omitempty"`
	UpstreamDeviceConfidence int    `json:"upstream_device_confidence,omitempty"`
}

func (s *Server) handleTopologyLocationTrace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	startID := strings.TrimSpace(r.URL.Query().Get("location_id"))
	if startID == "" {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "location_id required"})
		return
	}

	// Build full state index (same as tree) to provide status/cause.
	locationIDs, locMeta, err := loadLocationIndex()
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "trace": []TopologyTraceStep{}})
		return
	}

	links, err := topology.ListLinks(db)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := topology.ValidateLinks(links, 4); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// Compute effective status for each location (index).
	locDevices, err := loadLocationDevices(locationIDs)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	devState := map[string]string{}
	devConf := map[string]int{}
	if PingDB != nil {
		meta, _ := loadDeviceHealthMeta()
		for mac, m := range meta {
			devState[mac] = m.State
			devConf[mac] = m.Confidence
		}
	}
	edgeUp := map[string]map[string]*string{}
	for i := range links {
		l := links[i]
		if !l.Enabled {
			continue
		}
		m := edgeUp[l.FromLocationID]
		if m == nil {
			m = map[string]*string{}
			edgeUp[l.FromLocationID] = m
		}
		m[l.ToLocationID] = l.UpstreamDeviceMAC
	}
	// Build a forest tree to annotate status; then index nodes.
	tree := topology.BuildLocationTree(locMeta, links)
	annotateLocationTree(tree, "", "", locDevices, devState, devConf, edgeUp)
	nodeIdx := map[string]topology.LocationNode{}
	var walk func(ns []topology.LocationNode)
	walk = func(ns []topology.LocationNode) {
		for _, n := range ns {
			nodeIdx[n.ID] = n
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(tree)

	// Build inbound index: child -> enabled inbound links
	inbound := map[string][]topology.TopologyLink{}
	for i := range links {
		l := links[i]
		if !l.Enabled {
			continue
		}
		inbound[l.ToLocationID] = append(inbound[l.ToLocationID], l)
	}
	for k := range inbound {
		sort.Slice(inbound[k], func(i, j int) bool {
			if inbound[k][i].Priority != inbound[k][j].Priority {
				return inbound[k][i].Priority < inbound[k][j].Priority
			}
			// Stable tie-breaker.
			if inbound[k][i].FromLocationID != inbound[k][j].FromLocationID {
				return inbound[k][i].FromLocationID < inbound[k][j].FromLocationID
			}
			return inbound[k][i].ID < inbound[k][j].ID
		})
	}

	trace := make([]TopologyTraceStep, 0)
	cur := startID
	seen := map[string]bool{}
	for steps := 0; steps < 10; steps++ {
		if cur == "" || seen[cur] {
			break
		}
		seen[cur] = true

		n, ok := nodeIdx[cur]
		name := ""
		if ok {
			name = n.Name
		} else if m, ok2 := locMeta[cur]; ok2 {
			name = m.Name
		}
		step := TopologyTraceStep{LocationID: cur, Name: name}
		if ok {
			step.Status = n.EffectiveStatus
			step.Cause = n.Cause
			step.EffectiveStatus = n.EffectiveStatus
			step.LocalStatus = n.LocalStatus
			step.UplinkStatus = n.UplinkStatus
		}
		trace = append(trace, step)

		parents := inbound[cur]
		if len(parents) == 0 {
			break
		}
		best := parents[0]
		// Append a hop record on the next step via fields.
		// Move upward.
		cur = best.FromLocationID
		// Update the previous trace entry with link info.
		trace[len(trace)-1].ViaLinkID = best.ID
		trace[len(trace)-1].ViaPriority = best.Priority
		if best.UpstreamDeviceMAC != nil {
			mac := strings.TrimSpace(*best.UpstreamDeviceMAC)
			trace[len(trace)-1].ViaUpstreamDeviceMAC = mac
			// Attach upstream device health (optional) for explainability.
			if mac != "" {
				if PingDB != nil && PingDB.SQL != nil {
					m, _ := loadDeviceHealthIntel([]string{mac})
					if h, ok := m[mac]; ok {
						trace[len(trace)-1].UpstreamDeviceState = h.State
						trace[len(trace)-1].UpstreamDeviceConfidence = h.Confidence
					}
				}
			}
		}
	}

	json.NewEncoder(w).Encode(map[string]any{"ok": true, "trace": trace})
}
