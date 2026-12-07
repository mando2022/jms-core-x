package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

// TopologyLocationTimelinePoint represents aggregated health for a location.
// It is computed from the last snapshot per device per time bucket.
type TopologyLocationTimelinePoint struct {
	At        string `json:"at"`
	BucketSec int    `json:"bucket_sec"`

	Total         int     `json:"total"`
	Online        int     `json:"online"`
	OnlineWarning int     `json:"online_warning"`
	Degraded      int     `json:"degraded"`
	LikelyOffline int     `json:"likely_offline"`
	Offline       int     `json:"offline"`
	Seen          int     `json:"seen"`
	CoveragePct   float64 `json:"coverage_pct"`
	AvgLatencyMs  float64 `json:"avg_latency_ms"`
	AvgLossRate   float64 `json:"avg_loss_rate"`
	ComputedState string  `json:"state"`

	// Sprint: uplink overlay (additive)
	LocalState         string `json:"local_state,omitempty"`
	UplinkState        string `json:"uplink_state,omitempty"`
	EffectiveState     string `json:"effective_state,omitempty"`
	Cause              string `json:"cause,omitempty"`
	CauseDeviceID      string `json:"cause_device_id,omitempty"`
	UpstreamLocationID string `json:"upstream_location_id,omitempty"`
	UpstreamDeviceMAC  string `json:"upstream_device_mac,omitempty"`
	ImpactSource       string `json:"impact_source,omitempty"`
}

// GET /api/topology/locations/timeline?location_id=...&hours=24&bucket_sec=300
func (s *Server) handleTopologyLocationTimeline(w http.ResponseWriter, r *http.Request) {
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

	hours := 24
	if hs := strings.TrimSpace(r.URL.Query().Get("hours")); hs != "" {
		if v, err := strconv.Atoi(hs); err == nil && v > 0 {
			if v > 168 {
				v = 168
			}
			hours = v
		}
	}

	bucketSec := 300
	if bs := strings.TrimSpace(r.URL.Query().Get("bucket_sec")); bs != "" {
		if v, err := strconv.Atoi(bs); err == nil && v > 0 {
			if v < 60 {
				v = 60
			}
			if v > 3600 {
				v = 3600
			}
			bucketSec = v
		}
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "timeline": []TopologyLocationTimelinePoint{}})
		return
	}

	rows, err := db.Query(`
		SELECT d.mac
		FROM trusted_devices d
		JOIN device_group_memberships m ON m.mac = d.mac
		WHERE m.group_id = ?
		ORDER BY d.mac
	`, locationID)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer rows.Close()

	macs := make([]string, 0)
	for rows.Next() {
		var mac string
		if err := rows.Scan(&mac); err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		mac = strings.TrimSpace(mac)
		if mac != "" {
			macs = append(macs, mac)
		}
	}
	if err := rows.Err(); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	if len(macs) == 0 {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "timeline": []TopologyLocationTimelinePoint{}})
		return
	}

	if PingDB == nil || PingDB.SQL == nil {
		json.NewEncoder(w).Encode(map[string]any{
			"ok":       true,
			"timeline": []TopologyLocationTimelinePoint{},
			"note":     "ping_not_available",
		})
		return
	}

	placeholders := make([]string, 0, len(macs))
	args := make([]any, 0, len(macs)+2)
	for _, id := range macs {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}

	from := time.Now().Add(-time.Duration(hours) * time.Hour).UTC().Format(time.RFC3339Nano)
	args = append(args, from)
	args = append(args, bucketSec)

	// The query picks the last snapshot per device per bucket, then aggregates per bucket.
	q := `
		WITH snaps AS (
			SELECT device_id, state, confidence, avg_latency_ms, loss_rate, at,
				CAST(strftime('%s', at) AS INTEGER) / ? AS b
			FROM health_snapshots
			WHERE device_id IN (` + strings.Join(placeholders, ",") + `)
				AND at >= ?
		), latest AS (
			SELECT device_id, b, MAX(at) AS max_at
			FROM snaps
			GROUP BY device_id, b
		), picked AS (
			SELECT s.device_id, s.b, s.state, s.confidence, s.avg_latency_ms, s.loss_rate, s.at
			FROM snaps s
			JOIN latest l ON s.device_id = l.device_id AND s.b = l.b AND s.at = l.max_at
		)
		SELECT
			b,
			COUNT(*) AS total,
			SUM(CASE WHEN state = 'online' THEN 1 ELSE 0 END) AS online,
			SUM(CASE WHEN state = 'online_warning' THEN 1 ELSE 0 END) AS online_warning,
			SUM(CASE WHEN state = 'degraded' THEN 1 ELSE 0 END) AS degraded,
			SUM(CASE WHEN state = 'likely_offline' THEN 1 ELSE 0 END) AS likely_offline,
			SUM(CASE WHEN state = 'offline' THEN 1 ELSE 0 END) AS offline,
			AVG(avg_latency_ms) AS avg_latency,
			AVG(loss_rate) AS avg_loss
		FROM picked
		GROUP BY b
		ORDER BY b ASC
	`

	// Note: bucketSec is first parameter in CTE (strftime bucket), and from is second.
	// We appended args as [macs..., from, bucketSec] but query expects [bucketSec, macs..., from].
	// Build ordered args explicitly.
	ordered := make([]any, 0, len(macs)+2)
	ordered = append(ordered, bucketSec)
	ordered = append(ordered, args[:len(macs)]...)
	ordered = append(ordered, from)

	rows2, err := PingDB.SQL.Query(q, ordered...)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	defer rows2.Close()

	out := make([]TopologyLocationTimelinePoint, 0)
	for rows2.Next() {
		var b int64
		var total, online, warn, degraded, likely, offline int
		var avgLat, avgLoss float64
		if err := rows2.Scan(&b, &total, &online, &warn, &degraded, &likely, &offline, &avgLat, &avgLoss); err != nil {
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}

		bucketStart := time.Unix(b*int64(bucketSec), 0).UTC().Format(time.RFC3339)
		state := computeLocationState(total, online, warn, degraded, likely, offline)
		out = append(out, TopologyLocationTimelinePoint{
			At:            bucketStart,
			BucketSec:     bucketSec,
			Total:         total,
			Online:        online,
			OnlineWarning: warn,
			Degraded:      degraded,
			LikelyOffline: likely,
			Offline:       offline,
			Seen:          (online + warn + degraded + likely + offline),
			CoveragePct: func() float64 {
				if total <= 0 {
					return 0
				}
				return (float64(online+warn+degraded+likely+offline) / float64(total)) * 100
			}(),
			AvgLatencyMs:  avgLat,
			AvgLossRate:   avgLoss,
			ComputedState: state,
		})
	}
	if err := rows2.Err(); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	// Sprint: uplink overlay — enrich each point with local/uplink/effective states
	// Best-effort: if links or upstream info are missing, fields remain empty.
	if len(out) > 0 {
		trusted.DbMu.Lock()
		db2 := trusted.DB()
		trusted.DbMu.Unlock()
		if db2 != nil {
			links, err := topology.ListLinks(db2)
			if err == nil {
				bestParent := selectBestParentLink(links)
				// Build ancestor chain for this location (up to depth 4).
				chain := buildAncestorChain(locationID, bestParent, 4)
				// Precompute local states per bucket for each location in chain.
				localByLoc := map[string]map[int64]string{}
				for _, loc := range chain {
					st, _ := loadLocationLocalStates(db2, loc, hours, bucketSec)
					localByLoc[loc] = st
				}
				// Precompute upstream device states per bucket for each link in chain (if any).
				upDevByMAC := map[string]map[int64]string{}
				if PingDB != nil && PingDB.SQL != nil {
					for _, loc := range chain {
						if lk, ok := bestParent[loc]; ok {
							if lk.UpstreamDeviceMAC != nil {
								mac := strings.TrimSpace(*lk.UpstreamDeviceMAC)
								if mac != "" && upDevByMAC[mac] == nil {
									upDevByMAC[mac] = loadDeviceStatesByBucket(PingDB.SQL, mac, hours, bucketSec)
								}
							}
						}
					}
				}
				// Memoize effective computations per location+bucket
				memo := map[string]map[int64]effInfo{}
				for idx := range out {
					b := bucketKey(out[idx].At, bucketSec)
					info := computeEffectiveForBucket(locationID, b, bestParent, localByLoc, upDevByMAC, memo)
					out[idx].LocalState = info.local
					out[idx].UplinkState = info.uplink
					out[idx].EffectiveState = info.effective
					out[idx].Cause = info.cause
					out[idx].CauseDeviceID = info.causeDevice
					out[idx].UpstreamLocationID = info.parentLoc
					out[idx].UpstreamDeviceMAC = info.upstreamMAC
					out[idx].ImpactSource = info.impact
					// Preserve legacy field as effective state when available
					if info.effective != "" {
						out[idx].ComputedState = info.effective
					}
				}
			}
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "timeline": out})
}

func computeLocationState(total, online, warn, degraded, likely, offline int) string {
	if total <= 0 {
		return "UNKNOWN"
	}
	if offline == total {
		return "OFFLINE"
	}
	if offline > 0 || likely > 0 {
		return "LIKELY_OFFLINE"
	}
	if degraded > 0 {
		return "DEGRADED"
	}
	if warn > 0 {
		return "ONLINE_WARNING"
	}
	if online > 0 {
		return "ONLINE"
	}
	return "UNKNOWN"
}

// --- Sprint: uplink overlay helpers ---

type parentLink struct {
	FromLocationID    string
	ToLocationID      string
	Priority          int
	Enabled           bool
	UpstreamDeviceMAC *string
}

type effInfo struct {
	local       string
	uplink      string
	effective   string
	cause       string
	causeDevice string
	parentLoc   string
	upstreamMAC string
	impact      string
}

func selectBestParentLink(links []topology.TopologyLink) map[string]topology.TopologyLink {
	// For each child (to_location_id), pick the enabled inbound link with the smallest priority.
	best := map[string]topology.TopologyLink{}
	for _, l := range links {
		if !l.Enabled {
			continue
		}
		child := strings.TrimSpace(l.ToLocationID)
		if child == "" {
			continue
		}
		if cur, ok := best[child]; !ok {
			best[child] = l
		} else {
			// Smaller priority wins; deterministic tie-break: from_location_id then id.
			if l.Priority < cur.Priority || (l.Priority == cur.Priority && (l.FromLocationID < cur.FromLocationID || (l.FromLocationID == cur.FromLocationID && l.ID < cur.ID))) {
				best[child] = l
			}
		}
	}
	return best
}

func buildAncestorChain(locationID string, best map[string]topology.TopologyLink, maxDepth int) []string {
	out := []string{locationID}
	cur := locationID
	for i := 0; i < maxDepth; i++ {
		lk, ok := best[cur]
		if !ok {
			break
		}
		p := strings.TrimSpace(lk.FromLocationID)
		if p == "" {
			break
		}
		out = append(out, p)
		cur = p
	}
	return out
}

func bucketKey(at string, bucketSec int) int64 {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		// best-effort: no overlay
		return 0
	}
	return t.UTC().Unix() / int64(bucketSec)
}

func loadDeviceStatesByBucket(pingDB any, mac string, hours int, bucketSec int) map[int64]string {
	// pingDB is expected to be *sql.DB; we keep signature loose to avoid extra imports here.
	db, ok := pingDB.(interface {
		Query(string, ...any) (Rows, error)
	})
	if !ok {
		return map[int64]string{}
	}

	from := time.Now().Add(-time.Duration(hours) * time.Hour).UTC().Format(time.RFC3339Nano)
	q := `
		WITH snaps AS (
			SELECT state, at, CAST(strftime('%s', at) AS INTEGER) / ? AS b
			FROM health_snapshots
			WHERE device_id = ? AND at >= ?
		), latest AS (
			SELECT b, MAX(at) AS max_at
			FROM snaps
			GROUP BY b
		)
		SELECT s.b, s.state
		FROM snaps s
		JOIN latest l ON s.b = l.b AND s.at = l.max_at
		ORDER BY s.b ASC
	`
	rows, err := db.Query(q, bucketSec, mac, from)
	if err != nil {
		return map[int64]string{}
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var b int64
		var st string
		if err := rows.Scan(&b, &st); err != nil {
			return out
		}
		out[b] = strings.TrimSpace(st)
	}
	return out
}

// loadLocationLocalStates returns a per-bucket local computed state for a location.
// This uses the same aggregation logic as the main location timeline endpoint, but returns only the computed state.
func loadLocationLocalStates(trustedDB any, locationID string, hours int, bucketSec int) (map[int64]string, error) {
	db, ok := trustedDB.(interface {
		Query(string, ...any) (Rows, error)
	})
	if !ok {
		return map[int64]string{}, nil
	}

	// Read MACs from trusted DB
	rows, err := db.Query(`
		SELECT d.mac
		FROM trusted_devices d
		JOIN device_group_memberships m ON m.mac = d.mac
		WHERE m.group_id = ?
		ORDER BY d.mac
	`, locationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	macs := make([]string, 0)
	for rows.Next() {
		var mac string
		if err := rows.Scan(&mac); err != nil {
			return nil, err
		}
		mac = strings.TrimSpace(mac)
		if mac != "" {
			macs = append(macs, mac)
		}
	}
	if len(macs) == 0 || PingDB == nil || PingDB.SQL == nil {
		return map[int64]string{}, nil
	}

	placeholders := make([]string, 0, len(macs))
	ordered := make([]any, 0, len(macs)+2)
	ordered = append(ordered, bucketSec)
	for _, m := range macs {
		placeholders = append(placeholders, "?")
		ordered = append(ordered, m)
	}
	from := time.Now().Add(-time.Duration(hours) * time.Hour).UTC().Format(time.RFC3339Nano)
	ordered = append(ordered, from)

	q := `
		WITH snaps AS (
			SELECT device_id, state, avg_latency_ms, loss_rate, at,
				CAST(strftime('%s', at) AS INTEGER) / ? AS b
			FROM health_snapshots
			WHERE device_id IN (` + strings.Join(placeholders, ",") + `)
				AND at >= ?
		), latest AS (
			SELECT device_id, b, MAX(at) AS max_at
			FROM snaps
			GROUP BY device_id, b
		), picked AS (
			SELECT s.device_id, s.b, s.state
			FROM snaps s
			JOIN latest l ON s.device_id = l.device_id AND s.b = l.b AND s.at = l.max_at
		)
		SELECT
			b,
			COUNT(*) AS total,
			SUM(CASE WHEN state = 'online' THEN 1 ELSE 0 END) AS online,
			SUM(CASE WHEN state = 'online_warning' THEN 1 ELSE 0 END) AS online_warning,
			SUM(CASE WHEN state = 'degraded' THEN 1 ELSE 0 END) AS degraded,
			SUM(CASE WHEN state = 'likely_offline' THEN 1 ELSE 0 END) AS likely_offline,
			SUM(CASE WHEN state = 'offline' THEN 1 ELSE 0 END) AS offline
		FROM picked
		GROUP BY b
		ORDER BY b ASC
	`

	rows2, err := PingDB.SQL.Query(q, ordered...)
	if err != nil {
		return nil, err
	}
	defer rows2.Close()

	out := map[int64]string{}
	for rows2.Next() {
		var b int64
		var total, online, warn, degraded, likely, offline int
		if err := rows2.Scan(&b, &total, &online, &warn, &degraded, &likely, &offline); err != nil {
			return nil, err
		}
		out[b] = computeLocationState(total, online, warn, degraded, likely, offline)
	}
	return out, nil
}

func computeEffectiveForBucket(
	locationID string,
	bucket int64,
	bestParent map[string]topology.TopologyLink,
	localByLoc map[string]map[int64]string,
	upDevByMAC map[string]map[int64]string,
	memo map[string]map[int64]effInfo,
) effInfo {
	if memo[locationID] != nil {
		if v, ok := memo[locationID][bucket]; ok {
			return v
		}
	}

	localState := "UNKNOWN"
	if m := localByLoc[locationID]; m != nil {
		if st, ok := m[bucket]; ok && st != "" {
			localState = st
		}
	}

	// Default: no uplink
	info := effInfo{local: localState, uplink: "UNKNOWN", effective: localState, cause: "NONE", impact: "NONE"}

	lk, hasParent := bestParent[locationID]
	if !hasParent {
		// Root
		info.effective = localState
		info.impact = impactFromStates(info)
		storeEff(memo, locationID, bucket, info)
		return info
	}
	parent := strings.TrimSpace(lk.FromLocationID)
	info.parentLoc = parent
	if lk.UpstreamDeviceMAC != nil {
		info.upstreamMAC = strings.TrimSpace(*lk.UpstreamDeviceMAC)
	}

	// Parent effective state
	pEff := computeEffectiveForBucket(parent, bucket, bestParent, localByLoc, upDevByMAC, memo)
	parentDown := isDownForUpstream(pEff.effective)
	if parentDown {
		info.uplink = "OFFLINE"
		info.effective = "UNREACHABLE_UPSTREAM"
		info.cause = "ANCESTOR_DOWN"
		info.impact = "UPSTREAM"
		storeEff(memo, locationID, bucket, info)
		return info
	}

	// Edge upstream device check (if configured)
	upState := ""
	if info.upstreamMAC != "" {
		if m := upDevByMAC[info.upstreamMAC]; m != nil {
			upState = m[bucket]
		}
	}

	// Derive uplink state
	if upState != "" {
		// Normalize ping states to location-level states
		switch upState {
		case "offline", "likely_offline":
			info.uplink = "OFFLINE"
			info.effective = "UNREACHABLE_UPSTREAM"
			info.cause = "UPSTREAM_DEVICE_DOWN"
			info.causeDevice = info.upstreamMAC
			info.impact = "UPSTREAM"
			storeEff(memo, locationID, bucket, info)
			return info
		case "degraded", "online_warning":
			info.uplink = "DEGRADED"
		default:
			info.uplink = "ONLINE"
		}
	} else {
		// No upstream device data; inherit from parent quality if any
		if pEff.effective == "DEGRADED" || pEff.effective == "ONLINE_WARNING" {
			info.uplink = "DEGRADED"
		} else {
			info.uplink = "ONLINE"
		}
	}

	// Combine into effective state
	if localState == "OFFLINE" || localState == "LIKELY_OFFLINE" {
		info.effective = localState
		info.cause = "LOCAL_DOWN"
		info.impact = "LOCAL"
		storeEff(memo, locationID, bucket, info)
		return info
	}
	if localState == "DEGRADED" || localState == "ONLINE_WARNING" {
		info.effective = localState
		info.cause = "LOCAL_QUALITY"
		info.impact = "LOCAL"
		storeEff(memo, locationID, bucket, info)
		return info
	}
	if info.uplink == "DEGRADED" && (localState == "ONLINE" || localState == "UNKNOWN") {
		info.effective = "AT_RISK"
		info.cause = "LINK_DEGRADED"
		if info.upstreamMAC != "" {
			info.causeDevice = info.upstreamMAC
		}
		info.impact = "UPSTREAM"
		storeEff(memo, locationID, bucket, info)
		return info
	}

	info.effective = localState
	info.cause = "NONE"
	info.impact = impactFromStates(info)
	storeEff(memo, locationID, bucket, info)
	return info
}

func storeEff(memo map[string]map[int64]effInfo, loc string, b int64, v effInfo) {
	m := memo[loc]
	if m == nil {
		m = map[int64]effInfo{}
		memo[loc] = m
	}
	m[b] = v
}

func isDownForUpstream(state string) bool {
	switch state {
	case "OFFLINE", "LIKELY_OFFLINE", "UNREACHABLE_UPSTREAM":
		return true
	default:
		return false
	}
}

func impactFromStates(info effInfo) string {
	if info.effective == "UNREACHABLE_UPSTREAM" || info.effective == "AT_RISK" {
		return "UPSTREAM"
	}
	if info.cause == "LOCAL_DOWN" || info.cause == "LOCAL_QUALITY" {
		return "LOCAL"
	}
	if info.effective == "ONLINE" {
		return "NONE"
	}
	return info.impact
}

// Rows is a minimal interface for sql.Rows to keep helper signatures flexible.
// This avoids importing database/sql into this file.
type Rows interface {
	Close() error
	Next() bool
	Scan(dest ...any) error
}
