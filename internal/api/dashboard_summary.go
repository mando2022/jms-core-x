package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"discoverypro/internal/incidents"
	"discoverypro/internal/settings"
	"discoverypro/internal/sniffer"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

type dashboardCount struct {
	Total    int `json:"total"`
	Online   int `json:"online"`
	Offline  int `json:"offline"`
	Unstable int `json:"unstable"`
	Unknown  int `json:"unknown"`
	Problem  int `json:"problem"`
}

type dashboardGroupRow struct {
	GroupID string         `json:"group_id"`
	Name    string         `json:"name"`
	Color   string         `json:"color"`
	Kind    string         `json:"kind"` // group_type
	Counts  dashboardCount `json:"counts"`
	SortKey int            `json:"-"`
}

type dashboardHotspotRow struct {
	GroupID string `json:"group_id"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Problem int    `json:"problem"`
	Total   int    `json:"total"`
}

type dashboardIncidentsSummary struct {
	ActiveCount         int    `json:"active_count"`
	OpenCount           int    `json:"open_count"`
	AckCount            int    `json:"ack_count"`
	TopSeverityRecent   string `json:"top_severity_recent"`
	TopSeverityNotedKey string `json:"top_severity_note"`
}

type dashboardNotificationsSummary struct {
	UnreadCount int `json:"unread_count"`
}

type dashboardTelegramSummary struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	BotToken   string `json:"bot_token_masked"`
	ChatCount  int    `json:"chat_count"`
}

type dashboardTechnologyLink struct {
	FromLocationID      string `json:"from_location_id"`
	ToLocationID        string `json:"to_location_id"`
	UpstreamDeviceMAC   string `json:"upstream_device_mac"`
	DownstreamDeviceMAC string `json:"downstream_device_mac"`
	Enabled             bool   `json:"enabled"`
	Priority            int    `json:"priority"`
}

type dashboardDeviceStatusRow struct {
	MAC           string `json:"mac"`
	IPv4          string `json:"ipv4"`
	Name          string `json:"name"`
	Status        string `json:"status"` // online|offline|unstable|degraded|unknown
	State         string `json:"state"`  // raw state from ping v2 (device_health)
	RoleName      string `json:"role_name"`
	RoleColor     string `json:"role_color"`
	LocationName  string `json:"location_name"`
	LocationColor string `json:"location_color"`
}

// dashboardLoopAlert is live, AP-reported loop evidence coming from the
// announcement-discovery layer (currently UBNT TLV 3). It is deliberately
// separate from the existing Core-X alert/incident engine: the dashboard may
// surface it strongly without mutating monitoring state or creating incidents.
type dashboardLoopAlert struct {
	MAC        string   `json:"mac"`
	IPv4       string   `json:"ipv4"`
	Name       string   `json:"name"`
	Model      string   `json:"model"`
	Platform   string   `json:"platform"`
	LoopDetail string   `json:"loop_detail"`
	Managed    bool     `json:"managed"`
	Sources    []string `json:"sources"`
	LastSeen   string   `json:"last_seen"`
}

type dashboardSummaryResponse struct {
	OK bool `json:"ok"`

	LastUpdated string `json:"last_updated"`
	UptimeSec   int64  `json:"uptime_sec"`

	DiscoveryLastRunAt string `json:"discovery_last_run_at"` // RFC3339 or ""

	Totals dashboardCount `json:"totals"`

	DetectedNotAdded   int                  `json:"detected_not_added"`
	LoopCount          int                  `json:"loop_count"`
	LoopManagedCount   int                  `json:"loop_managed_count"`
	LoopUnmanagedCount int                  `json:"loop_unmanaged_count"`
	LoopAlerts         []dashboardLoopAlert `json:"loop_alerts"`
	MutedCount         int                  `json:"muted_count"`

	ByRole     []dashboardGroupRow `json:"by_role"`
	ByLocation []dashboardGroupRow `json:"by_location"`
	ByFirmware []dashboardGroupRow `json:"by_firmware"`

	HotspotsLocations []dashboardHotspotRow `json:"hotspots_locations"`
	HotspotsRoles     []dashboardHotspotRow `json:"hotspots_roles"`

	TopDevices []dashboardDeviceStatusRow `json:"top_devices"`

	Incidents      dashboardIncidentsSummary     `json:"incidents"`
	Notifications  dashboardNotificationsSummary `json:"notifications"`
	Telegram       dashboardTelegramSummary      `json:"telegram"`
	TechnologyLink []dashboardTechnologyLink     `json:"technology_links"`
}

func (s *Server) handleDashboardSummary(w http.ResponseWriter, r *http.Request) {
	if !dashboardEnabled() {
		http.Error(w, "dashboard disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	// DB handles
	db := trusted.DB()
	if db == nil {
		json.NewEncoder(w).Encode(dashboardSummaryResponse{OK: false, LastUpdated: time.Now().UTC().Format(time.RFC3339)})
		return
	}

	// Trusted inventory
	trustedList, err := trusted.GetAll()
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// Health state map from ping v2 (device_health). Keys are device_id (MAC).
	devState, _ := loadDeviceHealthStates()
	// Flap inference is additive and used elsewhere for topology/readiness.
	_ = inferFlapping(10*time.Minute, 3, devState)

	// Build a set of trusted MACs and names for joining live announcement
	// observations back to Managed/Trusted inventory. MAC is the only join key
	// here; IP reuse must never turn into false device identity.
	trustedMAC := map[string]bool{}
	trustedNameByMAC := map[string]string{}
	trustedIPByMAC := map[string]string{}
	for _, d := range trustedList {
		m := strings.TrimSpace(strings.ToLower(d.MAC))
		if m == "" {
			continue
		}
		trustedMAC[m] = true
		trustedNameByMAC[m] = strings.TrimSpace(d.Name)
		trustedIPByMAC[m] = strings.TrimSpace(d.IPv4)
	}

	// Unified announcement snapshot (UBNT + MNDP + LLDP + CDP + SSDP).
	// This supersedes the old dashboard-only LLDP+UBNT counting path and keeps
	// the dashboard consistent with the V1.1 Detected page.
	announcedSnapshot := sniffer.GetAnnouncementDevicesSnapshot().Devices
	detectedSet := map[string]bool{}
	loopAlerts := make([]dashboardLoopAlert, 0, 4)
	loopManagedCount := 0
	loopUnmanagedCount := 0
	for _, d := range announcedSnapshot {
		m := strings.TrimSpace(strings.ToLower(d.MAC))
		if m != "" {
			detectedSet[m] = true
		}
		if !strings.EqualFold(strings.TrimSpace(d.LoopStatus), "LOOP") {
			continue
		}

		managed := m != "" && trustedMAC[m]
		name := strings.TrimSpace(d.Hostname)
		ip := strings.TrimSpace(d.IPv4)
		if managed {
			if n := strings.TrimSpace(trustedNameByMAC[m]); n != "" {
				name = n
			}
			if tip := strings.TrimSpace(trustedIPByMAC[m]); tip != "" {
				ip = tip
			}
			loopManagedCount++
		} else {
			loopUnmanagedCount++
		}
		if name == "" {
			name = strings.TrimSpace(d.Model)
		}
		if name == "" {
			name = strings.TrimSpace(d.Platform)
		}
		if name == "" {
			name = d.MAC
		}
		loopAlerts = append(loopAlerts, dashboardLoopAlert{
			MAC:        d.MAC,
			IPv4:       ip,
			Name:       name,
			Model:      strings.TrimSpace(d.Model),
			Platform:   strings.TrimSpace(d.Platform),
			LoopDetail: strings.TrimSpace(d.LoopDetail),
			Managed:    managed,
			Sources:    append([]string(nil), d.Protocols...),
			LastSeen:   d.LastSeen,
		})
	}
	sort.SliceStable(loopAlerts, func(i, j int) bool {
		// Managed devices first, then deterministic name/MAC ordering.
		if loopAlerts[i].Managed != loopAlerts[j].Managed {
			return loopAlerts[i].Managed
		}
		ni := strings.ToLower(strings.TrimSpace(loopAlerts[i].Name))
		nj := strings.ToLower(strings.TrimSpace(loopAlerts[j].Name))
		if ni != nj {
			return ni < nj
		}
		return strings.ToLower(loopAlerts[i].MAC) < strings.ToLower(loopAlerts[j].MAC)
	})

	detectedNotAdded := 0
	for m := range detectedSet {
		if !trustedMAC[m] {
			detectedNotAdded++
		}
	}

	// Discovery last run time (best-effort). This key is written on successful scan.
	discoveryLast := ""
	if v, err := settings.Get(db, "discovery_last_run_at"); err == nil {
		discoveryLast = strings.TrimSpace(v)
	}

	// Incident summary (open+ack). We cannot prove a global severity ordering in code,
	// so we provide "top_severity_recent" as the severity of the most recently updated active incident.
	incSum := dashboardIncidentsSummary{TopSeverityNotedKey: "top_severity_recent_is_most_recent_active_incident"}
	{
		openItems, _ := incidents.List(db, "open", 500)
		ackItems, _ := incidents.List(db, "ack", 500)
		incSum.OpenCount = len(openItems)
		incSum.AckCount = len(ackItems)
		incSum.ActiveCount = incSum.OpenCount + incSum.AckCount
		// Most recent among open+ack based on List ordering (updated_at DESC).
		if len(openItems) > 0 {
			incSum.TopSeverityRecent = openItems[0].Severity
		}
		if incSum.TopSeverityRecent == "" && len(ackItems) > 0 {
			incSum.TopSeverityRecent = ackItems[0].Severity
		}
	}

	// Notifications summary (unread)
	notifSum := dashboardNotificationsSummary{}
	if notificationsEnabled() {
		// best-effort: if table exists.
		_ = db.QueryRow(`SELECT COUNT(1) FROM notification_inbox WHERE read_at IS NULL`).Scan(&notifSum.UnreadCount)
	}

	// Telegram summary (config)
	tgSum := dashboardTelegramSummary{Enabled: false, Configured: false}
	if notificationsEnabled() && telegramEnabled() {
		cfg, err := telegramConfigLoad(db)
		if err == nil {
			tgSum.Enabled = cfg.Enabled
			tgSum.ChatCount = len(cfg.ChatIDs)
			if cfg.Enabled && strings.TrimSpace(cfg.BotToken) != "" && tgSum.ChatCount > 0 {
				tgSum.Configured = true
			}
			if strings.TrimSpace(cfg.BotToken) != "" {
				// Expose state only; never expose token fragments in dashboard JSON.
				tgSum.BotToken = "configured"
			}
		}
	}

	// Muted count (device-level) from ping v2 DB.
	mutedCount := 0
	if PingDB != nil && PingDB.SQL != nil {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		_ = PingDB.SQL.QueryRow(`SELECT COUNT(1) FROM alert_mutes WHERE mute_until > ?`, now).Scan(&mutedCount)
	}

	// Technology links (best-effort; safe with empty DB)
	technologyLinks := []dashboardTechnologyLink{}
	{
		links, err := topology.ListLinks(db)
		if err == nil {
			for _, l := range links {
				up := ""
				down := ""
				if l.UpstreamDeviceMAC != nil {
					up = strings.TrimSpace(*l.UpstreamDeviceMAC)
				}
				if l.DownstreamDeviceMAC != nil {
					down = strings.TrimSpace(*l.DownstreamDeviceMAC)
				}
				technologyLinks = append(technologyLinks, dashboardTechnologyLink{
					FromLocationID:      l.FromLocationID,
					ToLocationID:        l.ToLocationID,
					UpstreamDeviceMAC:   up,
					DownstreamDeviceMAC: down,
					Enabled:             l.Enabled,
					Priority:            l.Priority,
				})
			}
		}
	}
	if dashboardDedupLinksEnabled() {
		technologyLinks = dedupTechnologyLinks(technologyLinks)
	}

	// Aggregations
	totals := dashboardCount{}
	roleAgg := map[string]*dashboardGroupRow{}
	locAgg := map[string]*dashboardGroupRow{}
	fwAgg := map[string]*dashboardGroupRow{}

	// Top affected devices (problems + unstable), derived from the same ping v2 state
	// used for totals and group aggregations.
	topDevices := make([]dashboardDeviceStatusRow, 0, 16)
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

	// Firmware/OS distribution is derived from *firmware groups*.
	// Those are stored as device_group_memberships rows that point to groups.group_type='firmware'.
	// (See: internal/api/trusted_upsert_v2.go -> req.Memberships["firmware"], and internal/trusted/upsert_v2.go.)
	firmwareByMAC := map[string]string{} // mac -> group_id (latest)
	firmwareMeta := map[string]struct {
		name  string
		color string
	}{}
	{
		rows, err := db.Query(`
				SELECT lower(m.mac), m.group_id, COALESCE(g.name,''), COALESCE(g.color,'')
				FROM device_group_memberships m
				JOIN groups g ON g.id = m.group_id
				WHERE lower(g.group_type)='firmware'
				ORDER BY m.created_at
			`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var mac, gid, name, color string
				if err := rows.Scan(&mac, &gid, &name, &color); err != nil {
					continue
				}
				mac = strings.TrimSpace(strings.ToLower(mac))
				gid = strings.TrimSpace(gid)
				if mac == "" || gid == "" {
					continue
				}
				firmwareByMAC[mac] = gid // keep latest
				if _, ok := firmwareMeta[gid]; !ok {
					firmwareMeta[gid] = struct {
						name  string
						color string
					}{name: strings.TrimSpace(name), color: strings.TrimSpace(color)}
				}
			}
		}
	}

	for _, d := range trustedList {
		mac := strings.TrimSpace(strings.ToLower(d.MAC))
		if mac == "" {
			totals.Total++
			totals.Unknown++
			continue
		}
		st := strings.ToLower(strings.TrimSpace(devState[mac]))
		isUnstable := st == "flapping"
		isOnline := isDeviceOnlineState(st)
		isOffline := isDeviceOfflineState(st)
		isProblem := isOffline || isDeviceDegradedState(st)

		totals.Total++
		switch {
		case st == "":
			totals.Unknown++
		case isUnstable:
			totals.Unstable++
			totals.Online++ // flapping considered online-ish in existing helper
		case isOnline:
			totals.Online++
		case isOffline:
			totals.Offline++
		default:
			totals.Unknown++
		}
		if isProblem {
			totals.Problem++
		}

		// Capture top affected devices list (problems + unstable). This is dashboard-only output
		// and does not modify any state.
		if isProblem || isUnstable {
			row := dashboardDeviceStatusRow{
				MAC:    d.MAC,
				IPv4:   d.IPv4,
				Name:   d.Name,
				Status: statusOf(st),
				State:  st,
			}
			// Best-effort: pick the first role and location encountered.
			for _, g := range d.Groups {
				kind := strings.ToLower(strings.TrimSpace(g.Kind))
				if kind == "role" && row.RoleName == "" {
					row.RoleName = strings.TrimSpace(g.Name)
					row.RoleColor = strings.TrimSpace(g.Color)
				}
				if kind == "location" && row.LocationName == "" {
					row.LocationName = strings.TrimSpace(g.Name)
					row.LocationColor = strings.TrimSpace(g.Color)
				}
				if row.RoleName != "" && row.LocationName != "" {
					break
				}
			}
			topDevices = append(topDevices, row)
		}

		// role/location groups from enriched trusted.GetAll() groups slice.
		for _, g := range d.Groups {
			gid := strings.TrimSpace(g.ID)
			if gid == "" {
				continue
			}
			kind := strings.ToLower(strings.TrimSpace(g.Kind))
			name := strings.TrimSpace(g.Name)
			color := strings.TrimSpace(g.Color)
			switch kind {
			case "role":
				row := roleAgg[gid]
				if row == nil {
					row = &dashboardGroupRow{GroupID: gid, Name: name, Color: color, Kind: kind}
					roleAgg[gid] = row
				}
				bumpGroupCounts(&row.Counts, st, isProblem)
			case "location":
				row := locAgg[gid]
				if row == nil {
					row = &dashboardGroupRow{GroupID: gid, Name: name, Color: color, Kind: kind}
					locAgg[gid] = row
				}
				bumpGroupCounts(&row.Counts, st, isProblem)
			}
		}

		// Firmware/OS distribution (firmware groups).
		fwID := strings.TrimSpace(firmwareByMAC[mac])
		if fwID == "" {
			fwID = "Unknown"
		}
		row := fwAgg[fwID]
		if row == nil {
			name, color := fwID, ""
			if meta, ok := firmwareMeta[fwID]; ok {
				if strings.TrimSpace(meta.name) != "" {
					name = meta.name
				}
				color = meta.color
			}
			row = &dashboardGroupRow{GroupID: fwID, Name: name, Color: color, Kind: "firmware"}
			fwAgg[fwID] = row
		}
		bumpGroupCounts(&row.Counts, st, isProblem)
	}

	// Sort top devices by severity bucket and cap.
	// Priority order: offline, degraded, unstable, unknown, online.
	sort.SliceStable(topDevices, func(i, j int) bool {
		prio := func(s string) int {
			s = strings.ToLower(strings.TrimSpace(s))
			switch s {
			case "offline":
				return 0
			case "degraded":
				return 1
			case "unstable":
				return 2
			case "unknown":
				return 3
			default:
				return 4
			}
		}
		pi, pj := prio(topDevices[i].Status), prio(topDevices[j].Status)
		if pi != pj {
			return pi < pj
		}
		// Secondary: by location name then role name then name for stable grouping.
		li := strings.ToLower(strings.TrimSpace(topDevices[i].LocationName))
		lj := strings.ToLower(strings.TrimSpace(topDevices[j].LocationName))
		if li != lj {
			return li < lj
		}
		ri := strings.ToLower(strings.TrimSpace(topDevices[i].RoleName))
		rj := strings.ToLower(strings.TrimSpace(topDevices[j].RoleName))
		if ri != rj {
			return ri < rj
		}
		ni := strings.ToLower(strings.TrimSpace(topDevices[i].Name))
		nj := strings.ToLower(strings.TrimSpace(topDevices[j].Name))
		if ni != nj {
			return ni < nj
		}
		return strings.ToLower(strings.TrimSpace(topDevices[i].MAC)) < strings.ToLower(strings.TrimSpace(topDevices[j].MAC))
	})
	if len(topDevices) > 10 {
		topDevices = topDevices[:10]
	}

	// Build and sort rows.
	byRole := toSortedGroupRows(roleAgg)
	byLoc := toSortedGroupRows(locAgg)
	byFw := toSortedGroupRows(fwAgg)

	// Hotspots: Top 5 by problem count.
	spotLoc := topHotspots(byLoc, 5)
	spotRole := topHotspots(byRole, 5)

	resp := dashboardSummaryResponse{
		OK:                 true,
		LastUpdated:        time.Now().UTC().Format(time.RFC3339),
		UptimeSec:          int64(time.Since(s.StartedAt).Seconds()),
		DiscoveryLastRunAt: discoveryLast,
		Totals:             totals,
		DetectedNotAdded:   detectedNotAdded,
		LoopCount:          len(loopAlerts),
		LoopManagedCount:   loopManagedCount,
		LoopUnmanagedCount: loopUnmanagedCount,
		LoopAlerts:         loopAlerts,
		MutedCount:         mutedCount,
		ByRole:             byRole,
		ByLocation:         byLoc,
		ByFirmware:         byFw,
		HotspotsLocations:  spotLoc,
		HotspotsRoles:      spotRole,
		TopDevices:         topDevices,
		Incidents:          incSum,
		Notifications:      notifSum,
		Telegram:           tgSum,
		TechnologyLink:     technologyLinks,
	}
	json.NewEncoder(w).Encode(resp)
}

// dedupTechnologyLinks removes duplicate links using a stable key composed of
// (from_location_id, to_location_id, upstream_mac, downstream_mac).
//
// If duplicates exist, it prefers an enabled=true link over enabled=false.
// All other fields are left as-is from the kept entry.
func dedupTechnologyLinks(in []dashboardTechnologyLink) []dashboardTechnologyLink {
	if len(in) <= 1 {
		return in
	}
	seen := map[string]dashboardTechnologyLink{}
	order := make([]string, 0, len(in))
	keyOf := func(l dashboardTechnologyLink) string {
		// Keep the key deterministic and case-insensitive for MACs.
		up := strings.ToLower(strings.TrimSpace(l.UpstreamDeviceMAC))
		down := strings.ToLower(strings.TrimSpace(l.DownstreamDeviceMAC))
		return strings.TrimSpace(l.FromLocationID) + "|" + strings.TrimSpace(l.ToLocationID) + "|" + up + "|" + down
	}
	for _, l := range in {
		k := keyOf(l)
		cur, ok := seen[k]
		if !ok {
			seen[k] = l
			order = append(order, k)
			continue
		}
		// Prefer enabled link if any.
		if !cur.Enabled && l.Enabled {
			seen[k] = l
		}
	}
	out := make([]dashboardTechnologyLink, 0, len(order))
	for _, k := range order {
		out = append(out, seen[k])
	}
	return out
}

func bumpGroupCounts(c *dashboardCount, st string, isProblem bool) {
	st = strings.ToLower(strings.TrimSpace(st))
	c.Total++
	switch {
	case st == "":
		c.Unknown++
	case st == "flapping":
		c.Unstable++
		c.Online++
	case isDeviceOnlineState(st):
		c.Online++
	case isDeviceOfflineState(st):
		c.Offline++
	default:
		c.Unknown++
	}
	if isProblem {
		c.Problem++
	}
}

func toSortedGroupRows(m map[string]*dashboardGroupRow) []dashboardGroupRow {
	out := make([]dashboardGroupRow, 0, len(m))
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		// primary: problem desc, then offline desc, then total desc
		a := out[i]
		b := out[j]
		if a.Counts.Problem != b.Counts.Problem {
			return a.Counts.Problem > b.Counts.Problem
		}
		if a.Counts.Offline != b.Counts.Offline {
			return a.Counts.Offline > b.Counts.Offline
		}
		if a.Counts.Total != b.Counts.Total {
			return a.Counts.Total > b.Counts.Total
		}
		return a.Name < b.Name
	})
	return out
}

func topHotspots(rows []dashboardGroupRow, n int) []dashboardHotspotRow {
	out := make([]dashboardHotspotRow, 0, n)
	for _, r := range rows {
		if r.Counts.Total == 0 {
			continue
		}
		out = append(out, dashboardHotspotRow{
			GroupID: r.GroupID,
			Name:    r.Name,
			Color:   r.Color,
			Problem: r.Counts.Problem,
			Total:   r.Counts.Total,
		})
		if len(out) >= n {
			break
		}
	}
	return out
}
