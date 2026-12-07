package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/groups"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

// --- Topology (Locations tree) ---

func (s *Server) handleTopologyLinksList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "links": []topology.TopologyLink{}})
		return
	}
	links, err := topology.ListLinks(db)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "links": links})
}

func (s *Server) handleTopologyLinksAdd(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req topology.TopologyLink
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	locIDs, locMeta, err := loadLocationIndex()
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Normalize optional MACs
	if req.UpstreamDeviceMAC != nil {
		v := strings.TrimSpace(*req.UpstreamDeviceMAC)
		req.UpstreamDeviceMAC = &v
	}
	if req.DownstreamDeviceMAC != nil {
		v := strings.TrimSpace(*req.DownstreamDeviceMAC)
		req.DownstreamDeviceMAC = &v
	}
	_ = locMeta // reserved for future

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	created, err := topology.CreateLink(db, req, locIDs)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	_ = audit.Emit(db, audit.Event{
		EntityType: "technology",
		EntityID:   created.ID,
		Action:     "create",
		Before:     nil,
		After:      created,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/topology/links/add"},
	})
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "link": created})
}

func (s *Server) handleTopologyLinksUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req topology.TopologyLink
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	locIDs, _, err := loadLocationIndex()
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if req.UpstreamDeviceMAC != nil {
		v := strings.TrimSpace(*req.UpstreamDeviceMAC)
		req.UpstreamDeviceMAC = &v
	}
	if req.DownstreamDeviceMAC != nil {
		v := strings.TrimSpace(*req.DownstreamDeviceMAC)
		req.DownstreamDeviceMAC = &v
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}

	// Snapshot before (best-effort)
	var before any
	if bl, err := topology.GetLinkByID(db, req.ID); err == nil {
		before = bl
	}

	updated, err := topology.UpdateLink(db, req, locIDs)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	_ = audit.Emit(db, audit.Event{
		EntityType: "technology",
		EntityID:   updated.ID,
		Action:     "update",
		Before:     before,
		After:      updated,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/topology/links/update"},
	})
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "link": updated})
}

func (s *Server) handleTopologyLinksDelete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	// Snapshot before (best-effort)
	var before any
	if lk, err := topology.GetLinkByID(db, req.ID); err == nil {
		before = lk
	}

	err := topology.DeleteLink(db, req.ID)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	_ = audit.Emit(db, audit.Event{
		EntityType: "technology",
		EntityID:   req.ID,
		Action:     "delete",
		Before:     before,
		After:      nil,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/topology/links/delete"},
	})
	json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleTopologyLocationsTree(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	locationIDs, locMeta, err := loadLocationIndex()
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "tree": []topology.LocationNode{}})
		return
	}
	links, err := topology.ListLinks(db)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Validate enabled graph before building tree.
	if err := topology.ValidateLinks(links, 4); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	tree := topology.BuildLocationTree(locMeta, links)

	// Phase B (additive): annotate tree with computed health status per location.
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
	// Build edge map: parentLocationID -> childLocationID -> upstreamDeviceMAC (optional)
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

	// Device-level inference (additive): if an upstream device is ping-OFFLINE but downstream evidence is ONLINE,
	// treat it as a monitoring issue rather than a hard outage.
	miEvidence := inferMonitoringIssue(links, devState)
	// Device-level inference (additive): detect flapping devices to reduce noise.
	flapTransitions := inferFlapping(10*time.Minute, 3, devState)

	annotateLocationTree(tree, "", "", locDevices, devState, devConf, edgeUp)
	annotateBlastRadius(tree)

	json.NewEncoder(w).Encode(map[string]any{"ok": true, "tree": tree, "monitoring_evidence": miEvidence, "flap_transitions": flapTransitions})
}

// loadLocationIndex reads groups and returns:
// - set of location group ids
// - map of location id => {Name, Color}
func loadLocationIndex() (map[string]bool, map[string]struct{ Name, Color string }, error) {
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		return map[string]bool{}, map[string]struct{ Name, Color string }{}, nil
	}
	gs, err := groups.List(db)
	if err != nil {
		return nil, nil, err
	}
	ids := map[string]bool{}
	meta := map[string]struct{ Name, Color string }{}
	for _, g := range gs {
		if strings.ToLower(strings.TrimSpace(g.GroupType)) != "location" {
			continue
		}
		ids[g.ID] = true
		meta[g.ID] = struct{ Name, Color string }{Name: g.Name, Color: g.Color}
	}
	return ids, meta, nil
}

// loadLocationDevices returns mapping locationID => []deviceMAC for devices assigned to that location group.
// It reads trusted.db device_group_memberships joined with groups where group_type='location'.
func loadLocationDevices(locationIDs map[string]bool) (map[string][]string, error) {
	out := map[string][]string{}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		return out, nil
	}
	rows, err := db.Query(`
        SELECT m.mac, m.group_id
        FROM device_group_memberships m
        JOIN groups g ON g.id = m.group_id
        WHERE lower(trim(g.group_type)) = 'location'
    `)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var mac, gid string
		if err := rows.Scan(&mac, &gid); err != nil {
			return nil, err
		}
		if locationIDs != nil && len(locationIDs) > 0 {
			if !locationIDs[gid] {
				continue
			}
		}
		out[gid] = append(out[gid], mac)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadDeviceHealthStates loads current health state per device_id from ping v2 DB.
// It returns map[device_id]state.
func loadDeviceHealthStates() (map[string]string, error) {
	out := map[string]string{}
	if PingDB == nil || PingDB.SQL == nil {
		return out, nil
	}
	rows, err := PingDB.SQL.Query(`SELECT device_id, state FROM device_health`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, st string
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		out[id] = st
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type DeviceHealthMeta struct {
	State        string
	Confidence   int
	Since        time.Time
	LastChange   time.Time
	AvgLatencyMs float64
	LossRate     float64
	UpdatedAt    time.Time
}

func parseSQLiteTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	// sqlite datetime('now') default format: "2006-01-02 15:04:05"
	if ts, err := time.ParseInLocation("2006-01-02 15:04:05", s, time.UTC); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC()
	}
	return time.Time{}
}

// loadDeviceHealthMeta loads current health state + timestamps per device_id from ping v2 DB.
// This is used for freshness/age and flap protection.
func loadDeviceHealthMeta() (map[string]DeviceHealthMeta, error) {
	out := map[string]DeviceHealthMeta{}
	if PingDB == nil || PingDB.SQL == nil {
		return out, nil
	}
	rows, err := PingDB.SQL.Query(`SELECT device_id, state, confidence, since, last_change, avg_latency_ms, loss_rate, updated_at FROM device_health`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, st, sinceS, lcS, updS string
		var conf int
		var avg, loss float64
		if err := rows.Scan(&id, &st, &conf, &sinceS, &lcS, &avg, &loss, &updS); err != nil {
			return nil, err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		out[id] = DeviceHealthMeta{
			State:        st,
			Confidence:   conf,
			Since:        parseSQLiteTime(sinceS),
			LastChange:   parseSQLiteTime(lcS),
			AvgLatencyMs: avg,
			LossRate:     loss,
			UpdatedAt:    parseSQLiteTime(updS),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func isDeviceOnlineState(st string) bool {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "online", "online_warning", "degraded", "monitoring_issue", "flapping":
		return true
	default:
		return false
	}
}

func isDeviceOfflineState(st string) bool {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "offline", "likely_offline":
		return true
	default:
		return false
	}
}

func isDeviceDegradedState(st string) bool {
	st = strings.ToLower(strings.TrimSpace(st))
	switch st {
	case "online_warning", "degraded", "monitoring_issue", "flapping":
		return true
	default:
		return false
	}
}

// inferFlapping marks devices as "flapping" when their health state transitions frequently
// within a recent time window.
//
// Implementation notes:
// - Uses health_snapshots (timeline) from ping v2 DB.
// - Additive: does not change raw ping data; only mutates devState for display/aggregation.
// - Priority: does not override "monitoring_issue".
func inferFlapping(window time.Duration, minTransitions int, devState map[string]string) map[string]int {
	res := map[string]int{}
	if PingDB == nil || PingDB.SQL == nil || len(devState) == 0 {
		return res
	}
	if window <= 0 {
		window = 10 * time.Minute
	}
	if minTransitions <= 0 {
		minTransitions = 3
	}

	// Build an IN (...) list for the devices we currently know about.
	ids := make([]string, 0, len(devState))
	for id := range devState {
		id = strings.TrimSpace(id)
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return res
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids)+1)
	for _, id := range ids {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	from := time.Now().Add(-window).UTC().Format(time.RFC3339Nano)
	args = append(args, from)

	q := "SELECT device_id, state, at FROM health_snapshots WHERE device_id IN (" + strings.Join(placeholders, ",") + ") AND at >= ? ORDER BY device_id ASC, at ASC"
	rows, err := PingDB.SQL.Query(q, args...)
	if err != nil {
		return res
	}
	defer rows.Close()

	// Count transitions per device.
	var curID, curState string
	var prevID, prevState string
	var transitions int
	for rows.Next() {
		var id, st, atS string
		if err := rows.Scan(&id, &st, &atS); err != nil {
			continue
		}
		curID = strings.TrimSpace(id)
		curState = strings.ToLower(strings.TrimSpace(st))
		if curID == "" {
			continue
		}
		if prevID == "" {
			prevID = curID
			prevState = curState
			transitions = 0
			continue
		}
		if curID != prevID {
			// finalize previous
			if transitions >= minTransitions {
				res[prevID] = transitions
			}
			prevID = curID
			prevState = curState
			transitions = 0
			continue
		}
		if curState != prevState {
			transitions++
			prevState = curState
		}
	}
	if prevID != "" && transitions >= minTransitions {
		res[prevID] = transitions
	}

	// Apply to devState (do not override monitoring_issue).
	for id, n := range res {
		if strings.ToLower(strings.TrimSpace(devState[id])) == "monitoring_issue" {
			continue
		}
		if n >= minTransitions {
			devState[id] = "flapping"
		}
	}

	return res
}

// inferMonitoringIssue mutates devState by marking an upstream device as "monitoring_issue" when:
// - upstream ping state is offline/likely_offline
// - at least one configured downstream device is currently online/degraded
// This implements the "device is forwarding but monitoring (ICMP) is blocked" scenario.
func inferMonitoringIssue(links []topology.TopologyLink, devState map[string]string) map[string][]string {
	// Returns evidence: upstreamMAC -> []downstreamMAC that are currently online.
	evidence := map[string][]string{}
	if len(links) == 0 || len(devState) == 0 {
		return evidence
	}
	for _, l := range links {
		if !l.Enabled {
			continue
		}
		if l.UpstreamDeviceMAC == nil || l.DownstreamDeviceMAC == nil {
			continue
		}
		u := strings.TrimSpace(*l.UpstreamDeviceMAC)
		d := strings.TrimSpace(*l.DownstreamDeviceMAC)
		if u == "" || d == "" {
			continue
		}
		ust := devState[u]
		dst := devState[d]
		if isDeviceOfflineState(ust) && isDeviceOnlineState(dst) {
			devState[u] = "monitoring_issue"
			evidence[u] = append(evidence[u], d)
		}
	}
	return evidence
}

// annotateLocationTree fills Status/Cause/Counts for each location node and propagates upstream failures.
//
// parentStatus: effective status of parent location. If parent is OFFLINE or UNREACHABLE_UPSTREAM, child becomes UNREACHABLE_UPSTREAM.
// annotateLocationTree fills Status/Cause/Counts for each location node and propagates upstream failures.
//
// Propagation rules (Phase B):
// 1) If parent location is OFFLINE or UNREACHABLE_UPSTREAM => child becomes UNREACHABLE_UPSTREAM (CAUSE=ANCESTOR_DOWN)
// 2) If the edge (parent->child) has an upstream_device_mac and that device is OFFLINE/LIKELY_OFFLINE => child becomes UNREACHABLE_UPSTREAM (CAUSE=UPSTREAM_DEVICE_DOWN)
// 3) Otherwise child status is derived from its own devices:
//
//   - No devices => UNKNOWN
//   - Any online => ONLINE
//   - Devices exist but none online => OFFLINE
func annotateLocationTree(
	nodes []topology.LocationNode,
	parentID string,
	parentEffective string,
	locDevices map[string][]string,
	devState map[string]string,
	devConf map[string]int,
	edgeUp map[string]map[string]*string,
) {
	for i := range nodes {
		n := &nodes[i]

		// --- compute local status from device states ---
		devs := locDevices[n.ID]
		total := len(devs)
		online := 0
		offline := 0
		degraded := 0

		for _, mac := range devs {
			st := devState[mac]
			if isDeviceOnlineState(st) {
				online++
			}
			if isDeviceOfflineState(st) {
				offline++
			}
			if isDeviceDegradedState(st) {
				degraded++
			}
		}

		n.Counts = &topology.LocationCounts{Total: total, Online: online, Offline: offline}

		// --- confidence (best-effort; derived from local devices) ---
		minConf := 0
		for _, mac := range devs {
			if c, ok := devConf[mac]; ok {
				if minConf == 0 || c < minConf {
					minConf = c
				}
			}
		}
		n.Confidence = minConf

		localStatus := "UNKNOWN"
		switch {
		case total == 0:
			localStatus = "UNKNOWN"
		case online == 0:
			localStatus = "OFFLINE"
		case degraded > 0:
			localStatus = "DEGRADED"
		default:
			localStatus = "ONLINE"
		}

		// --- compute uplink status (from parent + edge upstream device if present) ---
		uplinkStatus := "UNKNOWN"
		uplinkCauseDevice := ""

		// If parent is down/unreachable, uplink is effectively down.
		if parentEffective == "OFFLINE" || parentEffective == "UNREACHABLE_UPSTREAM" {
			uplinkStatus = "OFFLINE"
		} else if parentEffective != "" {
			// parent is reachable; default uplink to ONLINE unless overridden by upstream device state
			uplinkStatus = "ONLINE"
		}

		// Edge-level upstream device (optional)
		if parentID != "" && edgeUp != nil {
			if m := edgeUp[parentID]; m != nil {
				if up := m[n.ID]; up != nil {
					mac := strings.TrimSpace(*up)
					if mac != "" {
						if st, ok := devState[mac]; ok {
							// Only judge if we have state for that MAC.
							uplinkCauseDevice = mac
							if isDeviceOfflineState(st) {
								uplinkStatus = "OFFLINE"
							} else if isDeviceDegradedState(st) {
								uplinkStatus = "DEGRADED"
							} else if strings.ToLower(strings.TrimSpace(st)) == "online" {
								uplinkStatus = "ONLINE"
							}
						}
					}
				}
			}
		}

		// --- effective status (propagation) ---
		effective := "UNKNOWN"
		cause := "UNKNOWN"
		causeDevice := ""

		// Rule 1: ancestor outage propagates
		if parentEffective == "OFFLINE" || parentEffective == "UNREACHABLE_UPSTREAM" {
			effective = "UNREACHABLE_UPSTREAM"
			cause = "ANCESTOR_DOWN"
		} else if uplinkStatus == "OFFLINE" && uplinkCauseDevice != "" {
			// Rule 2: explicit upstream device on edge is down
			effective = "UNREACHABLE_UPSTREAM"
			cause = "UPSTREAM_DEVICE_DOWN"
			causeDevice = uplinkCauseDevice
		} else {
			// Rule 3: local outcome
			switch localStatus {
			case "OFFLINE":
				effective = "OFFLINE"
				cause = "LOCAL_DOWN"
			case "DEGRADED":
				effective = "DEGRADED"
				cause = "NONE"
			case "ONLINE":
				// If uplink is degraded, descendants are at risk.
				if uplinkStatus == "DEGRADED" {
					effective = "AT_RISK"
					cause = "LINK_DEGRADED"
					causeDevice = uplinkCauseDevice
				} else {
					effective = "ONLINE"
					cause = "NONE"
				}
			default:
				// UNKNOWN local
				if uplinkStatus == "DEGRADED" {
					effective = "AT_RISK"
					cause = "LINK_DEGRADED"
					causeDevice = uplinkCauseDevice
				} else {
					effective = "UNKNOWN"
					cause = "UNKNOWN"
				}
			}
		}

		// Fill additive explainable fields
		n.LocalStatus = localStatus
		n.UplinkStatus = uplinkStatus
		n.EffectiveStatus = effective
		n.CauseDeviceID = causeDevice

		// Backward-compatible fields
		n.Status = effective
		n.Cause = cause

		// Recurse
		annotateLocationTree(n.Children, n.ID, n.EffectiveStatus, locDevices, devState, devConf, edgeUp)
	}
}

// annotateBlastRadius fills impact_devices / impact_locations per node (subtree totals).
// Additive and safe for older clients.
func annotateBlastRadius(nodes []topology.LocationNode) (impactDevices int, impactLocations int) {
	for i := range nodes {
		n := &nodes[i]
		childDevices, childLocations := annotateBlastRadius(n.Children)

		localDevices := 0
		if n.Counts != nil {
			localDevices = n.Counts.Total
		}

		n.ImpactDevices = localDevices + childDevices
		n.ImpactLocations = 1 + childLocations

		impactDevices += n.ImpactDevices
		impactLocations += n.ImpactLocations
	}
	return impactDevices, impactLocations
}
