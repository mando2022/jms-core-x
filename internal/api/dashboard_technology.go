package api

import (
	"database/sql"
	"net/http"
	"sort"
	"strings"
	"time"

	"discoverypro/internal/groups"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

type dashboardTechNode struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	IPv4         string `json:"ip"`
	DType        string `json:"dtype"`
	Firmware     string `json:"firmware"`
	RoleName     string `json:"role_name"`
	RoleID       string `json:"role_id"`
	LocationID   string `json:"location_id,omitempty"`
	LocationName string `json:"location_name,omitempty"`
	Icon         string `json:"icon"`
	// Raw ping v2 state from device_health (e.g. online/offline/degraded/flapping).
	State string `json:"state"`
	// Normalized status used for rendering (online/offline/unstable/degraded/unknown).
	Status string `json:"status"`
	// Cut indicates a "technology break": this device is offline but at least one downstream
	// device is currently non-offline (online/unstable/degraded/unknown).
	Cut bool `json:"cut"`
}

type dashboardTechEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Enabled  bool   `json:"enabled"`
	Priority int    `json:"priority"`
	// Status is derived from endpoint device states.
	// down: either endpoint is offline; up: otherwise.
	Status string `json:"status"`
	// CutEdge indicates an edge affected by an upstream cut device.
	CutEdge bool `json:"cut_edge"`
}

type dashboardTechnologyResponse struct {
	OK          bool                `json:"ok"`
	LastUpdated string              `json:"last_updated"`
	Nodes       []dashboardTechNode `json:"nodes"`
	Edges       []dashboardTechEdge `json:"edges"`
}

type deviceTopologyLinkRow struct {
	Up       string
	Down     string
	Priority int
	Enabled  bool
}

// handleDashboardTechnology exposes a minimal device-level topology graph.
//
// Goal (per requirements): return ONLY device identity fields needed for a visual map
// (name/ip/dtype/firmware/role) and upstream/downstream links.
//
// Optional/Beta: gated by DASHBOARD_TECH_ENABLED=1.
func (s *Server) handleDashboardTechnology(w http.ResponseWriter, r *http.Request) {
	if !dashboardTechEnabled() {
		http.NotFound(w, r)
		return
	}
	// Note: This endpoint is independent of DASHBOARD_ENABLED. It is a separate Optional/Beta.

	db := trusted.DB()
	if db == nil {
		// Zero-crash: return empty response.
		writeJSON(w, http.StatusOK, dashboardTechnologyResponse{OK: true, LastUpdated: time.Now().UTC().Format(time.RFC3339), Nodes: []dashboardTechNode{}, Edges: []dashboardTechEdge{}})
		return
	}

	includeDisabled := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("include_disabled")))
	includeDisabledLinks := includeDisabled == "1" || includeDisabled == "true" || includeDisabled == "yes" || includeDisabled == "on"

	// 1) Load device identity
	devs, err := loadTrustedDevicesBasic(db)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, dashboardTechnologyResponse{OK: false, LastUpdated: time.Now().UTC().Format(time.RFC3339), Nodes: []dashboardTechNode{}, Edges: []dashboardTechEdge{}})
		return
	}

	// 2) Load role + firmware + location per device from memberships.
	roleByMAC, firmwareByMAC, excluded := loadRoleAndFirmwareByMAC(db)
	locationByMAC := loadLocationByMAC(db)

	// 3) Health state map from ping v2 (device_health). Keys are device_id (MAC).
	devState, _ := loadDeviceHealthStates()
	_ = inferFlapping(10*time.Minute, 3, devState)
	statusOf := func(st string) string {
		st = strings.ToLower(strings.TrimSpace(st))
		switch {
		case st == "":
			return "unknown"
		case st == "flapping":
			return "unstable"
		case isDeviceOnlineState(st):
			return "online"
		case isDeviceOfflineState(st):
			return "offline"
		case isDeviceDegradedState(st):
			return "degraded"
		default:
			return "unknown"
		}
	}

	// 4) Load device topology links (edges)
	devLinks, err := loadDeviceTopologyLinks(db, includeDisabledLinks)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, dashboardTechnologyResponse{OK: false, LastUpdated: time.Now().UTC().Format(time.RFC3339), Nodes: []dashboardTechNode{}, Edges: []dashboardTechEdge{}})
		return
	}

	edgeSet := map[string]dashboardTechEdge{}
	nodeSet := map[string]dashboardTechNode{}

	// Build edges from device MACs (ignore empty MACs).
	for _, l := range devLinks {
		up := strings.TrimSpace(l.Up)
		down := strings.TrimSpace(l.Down)
		if up == "" || down == "" {
			continue
		}
		// Exclude devices marked as excluded (e.g. role_id=client)
		if excluded[strings.ToLower(up)] || excluded[strings.ToLower(down)] {
			continue
		}
		// Requirement: show ONLY devices that exist in trusted_devices.
		// If a MAC appears in topology_links but is not trusted, skip the edge entirely.
		if _, ok := devs[strings.ToLower(up)]; !ok {
			continue
		}
		if _, ok := devs[strings.ToLower(down)]; !ok {
			continue
		}
		key := strings.ToLower(up) + "->" + strings.ToLower(down)
		if existing, ok := edgeSet[key]; ok {
			// Prefer enabled=true if conflict
			if !existing.Enabled && l.Enabled {
				existing.Enabled = true
			}
			if l.Priority > 0 && (existing.Priority == 0 || l.Priority < existing.Priority) {
				// Keep the smaller positive priority as "better".
				existing.Priority = l.Priority
			}
			edgeSet[key] = existing
			continue
		}
		// Edge status is derived later once we have node states.
		edgeSet[key] = dashboardTechEdge{From: up, To: down, Enabled: l.Enabled, Priority: l.Priority, Status: "up", CutEdge: false}
	}

	// Build node set from endpoints appearing in edges.
	for _, e := range edgeSet {
		if _, ok := nodeSet[strings.ToLower(e.From)]; !ok {
			nodeSet[strings.ToLower(e.From)] = buildTechNode(devs, roleByMAC, firmwareByMAC, locationByMAC, devState, statusOf, e.From)
		}
		if _, ok := nodeSet[strings.ToLower(e.To)]; !ok {
			nodeSet[strings.ToLower(e.To)] = buildTechNode(devs, roleByMAC, firmwareByMAC, locationByMAC, devState, statusOf, e.To)
		}
	}

	// Optionally include devices that have roles (excluding client) even if they are isolated (no edges).
	includeIsolated := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("include_isolated")))
	includeIsolatedNodes := includeIsolated == "1" || includeIsolated == "true" || includeIsolated == "yes" || includeIsolated == "on"
	if includeIsolatedNodes {
		for macLower, role := range roleByMAC {
			if excluded[macLower] {
				continue
			}
			if role.RoleID == "" {
				continue
			}
			if _, ok := devs[macLower]; !ok {
				continue
			}
			if _, ok := nodeSet[macLower]; ok {
				continue
			}
			mac := role.MAC
			nodeSet[macLower] = buildTechNode(devs, roleByMAC, firmwareByMAC, locationByMAC, devState, statusOf, mac)
		}
	}

	// 5) Derive "cut" nodes and edge statuses from ping states.
	// A node is considered a cut when it is offline but at least one downstream node is non-offline.
	outAdj := map[string][]string{}
	for _, e := range edgeSet {
		fromL := strings.ToLower(strings.TrimSpace(e.From))
		toL := strings.ToLower(strings.TrimSpace(e.To))
		if fromL == "" || toL == "" {
			continue
		}
		outAdj[fromL] = append(outAdj[fromL], toL)
	}
	for macL, n := range nodeSet {
		if strings.ToLower(n.Status) != "offline" {
			continue
		}
		downs := outAdj[macL]
		cut := false
		for _, dL := range downs {
			dn, ok := nodeSet[dL]
			if !ok {
				continue
			}
			if strings.ToLower(dn.Status) != "offline" {
				cut = true
				break
			}
		}
		if cut {
			n.Cut = true
			nodeSet[macL] = n
		}
	}
	// Update edge statuses and cut flags.
	for k, e := range edgeSet {
		fl := strings.ToLower(strings.TrimSpace(e.From))
		tl := strings.ToLower(strings.TrimSpace(e.To))
		fs := "unknown"
		ts := "unknown"
		if n, ok := nodeSet[fl]; ok {
			fs = n.Status
			e.CutEdge = e.CutEdge || n.Cut
		}
		if n, ok := nodeSet[tl]; ok {
			ts = n.Status
		}
		if strings.ToLower(fs) == "offline" || strings.ToLower(ts) == "offline" {
			e.Status = "down"
		} else {
			e.Status = "up"
		}
		edgeSet[k] = e
	}
	// Convert to slices
	nodes := make([]dashboardTechNode, 0, len(nodeSet))
	for _, n := range nodeSet {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool {
		return strings.ToLower(nodes[i].Name+nodes[i].ID) < strings.ToLower(nodes[j].Name+nodes[j].ID)
	})

	edges := make([]dashboardTechEdge, 0, len(edgeSet))
	for _, e := range edgeSet {
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool {
		if strings.ToLower(edges[i].From) == strings.ToLower(edges[j].From) {
			return strings.ToLower(edges[i].To) < strings.ToLower(edges[j].To)
		}
		return strings.ToLower(edges[i].From) < strings.ToLower(edges[j].From)
	})

	writeJSON(w, http.StatusOK, dashboardTechnologyResponse{
		OK:          true,
		LastUpdated: time.Now().UTC().Format(time.RFC3339),
		Nodes:       nodes,
		Edges:       edges,
	})
}

type basicDevice struct {
	MAC   string
	IPv4  string
	Name  string
	DType string
}

func loadTrustedDevicesBasic(db *sql.DB) (map[string]basicDevice, error) {
	rows, err := db.Query(`SELECT mac, ipv4, name, dtype FROM trusted_devices`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]basicDevice{}
	for rows.Next() {
		var mac, ip, name, dtype sql.NullString
		if err := rows.Scan(&mac, &ip, &name, &dtype); err != nil {
			return nil, err
		}
		m := strings.TrimSpace(mac.String)
		if m == "" {
			continue
		}
		out[strings.ToLower(m)] = basicDevice{MAC: m, IPv4: strings.TrimSpace(ip.String), Name: strings.TrimSpace(name.String), DType: strings.TrimSpace(dtype.String)}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

type roleInfo struct {
	MAC      string
	RoleID   string
	RoleName string
	RolePrio string
}

type locationInfo struct {
	MAC  string
	ID   string
	Name string
}

// loadRoleAndFirmwareByMAC returns:
// - best role per device (highest priority among role groups)
// - firmware name per device (first firmware group encountered)
// - excluded macs map (role_id in exclusion list)
func loadRoleAndFirmwareByMAC(db *sql.DB) (map[string]roleInfo, map[string]string, map[string]bool) {
	excludedRoleIDs := dashboardTechExcludedRoleIDs()
	excludedMACs := map[string]bool{}
	roles := map[string]roleInfo{}
	firmware := map[string]string{}

	rows, err := db.Query(`
		SELECT m.mac, g.group_type, g.name, g.role_id, g.priority
		FROM device_group_memberships m
		JOIN groups g ON g.id = m.group_id
		WHERE g.group_type IN ('role','firmware')
	`)
	if err != nil {
		// Best-effort
		return roles, firmware, excludedMACs
	}
	defer rows.Close()

	rank := map[string]int{groups.PriorityLow: 1, groups.PriorityNormal: 2, groups.PriorityHigh: 3}

	for rows.Next() {
		var mac, gtype, gname, roleID, prio sql.NullString
		if err := rows.Scan(&mac, &gtype, &gname, &roleID, &prio); err != nil {
			continue
		}
		m := strings.TrimSpace(mac.String)
		if m == "" {
			continue
		}
		ml := strings.ToLower(m)
		gt := strings.TrimSpace(gtype.String)
		name := strings.TrimSpace(gname.String)
		if gt == "firmware" {
			if firmware[ml] == "" {
				firmware[ml] = name
			}
			continue
		}
		// role
		rid := strings.TrimSpace(roleID.String)
		if rid != "" {
			if excludedRoleIDs[strings.ToLower(rid)] {
				excludedMACs[ml] = true
				continue
			}
		}
		p := groups.NormalizePriority(prio.String)
		cur, ok := roles[ml]
		if !ok {
			roles[ml] = roleInfo{MAC: m, RoleID: rid, RoleName: name, RolePrio: p}
			continue
		}
		if rank[p] > rank[cur.RolePrio] {
			roles[ml] = roleInfo{MAC: m, RoleID: rid, RoleName: name, RolePrio: p}
		}
	}
	return roles, firmware, excludedMACs
}

func loadLocationByMAC(db *sql.DB) map[string]locationInfo {
	out := map[string]locationInfo{}
	rows, err := db.Query(`
		SELECT m.mac, g.id, g.name
		FROM device_group_memberships m
		JOIN groups g ON g.id=m.group_id
		WHERE lower(g.group_type)='location'
		ORDER BY m.created_at ASC
	`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var mac, id, name string
		if err := rows.Scan(&mac, &id, &name); err != nil {
			continue
		}
		ml := strings.ToLower(strings.TrimSpace(mac))
		if ml == "" {
			continue
		}
		// Same rule as Trusted read-time normalization: the latest membership wins.
		out[ml] = locationInfo{MAC: strings.TrimSpace(mac), ID: strings.TrimSpace(id), Name: strings.TrimSpace(name)}
	}
	return out
}

func buildTechNode(devs map[string]basicDevice, roles map[string]roleInfo, firmware map[string]string, locations map[string]locationInfo, devState map[string]string, statusOf func(string) string, mac string) dashboardTechNode {
	ml := strings.ToLower(strings.TrimSpace(mac))
	d := devs[ml]
	r := roles[ml]
	loc := locations[ml]
	fw := firmware[ml]
	icon := inferTechIcon(d.DType, fw, r.RoleID, r.RoleName)
	raw := strings.TrimSpace(devState[ml])
	st := statusOf(raw)
	return dashboardTechNode{
		ID:           strings.TrimSpace(mac),
		Name:         d.Name,
		IPv4:         d.IPv4,
		DType:        d.DType,
		Firmware:     fw,
		RoleName:     r.RoleName,
		RoleID:       r.RoleID,
		LocationID:   loc.ID,
		LocationName: loc.Name,
		Icon:         icon,
		State:        raw,
		Status:       st,
		Cut:          false,
	}
}

func inferTechIcon(dtype, firmware, roleID, roleName string) string {
	// Strictly best-effort keyword matching; unknown is allowed.
	dt := strings.ToLower(strings.TrimSpace(dtype))
	fw := strings.ToLower(strings.TrimSpace(firmware))
	rid := strings.ToLower(strings.TrimSpace(roleID))
	rn := strings.ToLower(strings.TrimSpace(roleName))

	// Server
	if strings.Contains(dt, "server") || rid == "server" || strings.Contains(rn, "server") {
		return "server"
	}
	// Switch
	if strings.Contains(dt, "switch") || strings.Contains(dt, "sw") {
		return "switch"
	}
	// Wireless AP
	if strings.Contains(dt, "ap") || strings.HasPrefix(rid, "ap_") {
		return "ap"
	}
	// Station / client radio (non-customer)
	if strings.Contains(dt, "station") || strings.HasPrefix(rid, "station_") {
		// Try to refine by firmware keywords
		if strings.Contains(fw, "mikrotik") {
			return "station"
		}
		return "station"
	}
	// NanoBeam / NanoStation hints (best-effort from dtype)
	if strings.Contains(dt, "nanobeam") {
		return "nanobeam"
	}
	if strings.Contains(dt, "nanostation") {
		return "nanostation"
	}
	// Firmware-based hint
	if strings.Contains(fw, "openwrt") || strings.Contains(fw, "dd-wrt") {
		return "router"
	}

	return "unknown"
}

// loadDeviceTopologyLinks merges explicit device graph links with device endpoints attached
// to Location topology links. The explicit device graph remains authoritative where the
// same pair exists, but an empty device_topology_links table no longer makes the dashboard
// map look empty when valid Location links already identify endpoint devices.
func loadDeviceTopologyLinks(db *sql.DB, includeDisabled bool) ([]deviceTopologyLinkRow, error) {
	merged := map[string]deviceTopologyLinkRow{}
	explicit := map[string]bool{}
	add := func(up, down string, priority int, enabled bool, fromDeviceTable bool) {
		up = strings.TrimSpace(up)
		down = strings.TrimSpace(down)
		if up == "" || down == "" || strings.EqualFold(up, down) {
			return
		}
		key := strings.ToLower(up) + "->" + strings.ToLower(down)
		if !fromDeviceTable && explicit[key] {
			return
		}
		if fromDeviceTable {
			explicit[key] = true // even a disabled explicit pair blocks the fallback
		}
		if cur, ok := merged[key]; ok {
			// Resolve duplicates within one source deterministically. An explicit
			// disabled record remains disabled; never resurrect it via a fallback.
			cur.Enabled = cur.Enabled && enabled
			if priority > 0 && (cur.Priority <= 0 || priority < cur.Priority) {
				cur.Priority = priority
			}
			merged[key] = cur
			return
		}
		merged[key] = deviceTopologyLinkRow{Up: up, Down: down, Priority: priority, Enabled: enabled}
	}

	deviceReadOK := false
	rows, deviceErr := db.Query(`
		SELECT upstream_device_mac, downstream_device_mac, priority, enabled
		FROM device_topology_links
		ORDER BY priority, upstream_device_mac, downstream_device_mac
	`)
	if deviceErr == nil {
		deviceReadOK = true
		for rows.Next() {
			var up, down string
			var pr, enInt int
			if err := rows.Scan(&up, &down, &pr, &enInt); err != nil {
				rows.Close()
				return nil, err
			}
			add(up, down, pr, enInt != 0, true)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	links, topologyErr := topology.ListLinks(db)
	if topologyErr == nil {
		for _, l := range links {
			up, down := "", ""
			if l.UpstreamDeviceMAC != nil {
				up = *l.UpstreamDeviceMAC
			}
			if l.DownstreamDeviceMAC != nil {
				down = *l.DownstreamDeviceMAC
			}
			add(up, down, l.Priority, l.Enabled, false)
		}
	}
	if !deviceReadOK && topologyErr != nil {
		return nil, topologyErr
	}

	out := make([]deviceTopologyLinkRow, 0, len(merged))
	for _, row := range merged {
		if includeDisabled || row.Enabled {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if strings.EqualFold(out[i].Up, out[j].Up) {
			return strings.ToLower(out[i].Down) < strings.ToLower(out[j].Down)
		}
		return strings.ToLower(out[i].Up) < strings.ToLower(out[j].Up)
	})
	return out, nil
}
