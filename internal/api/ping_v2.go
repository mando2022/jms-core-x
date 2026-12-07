package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/deviceactions"
	"discoverypro/internal/groups"
	"discoverypro/internal/pingx"
	"discoverypro/internal/trusted"
)

type PingV2 struct {
	Engine *pingx.Engine
	DB     *pingx.DB
}

func managedPingIdentitySet(devs []trusted.DeviceInfo) map[string]bool {
	out := make(map[string]bool, len(devs))
	for _, d := range devs {
		id := strings.TrimSpace(d.MAC)
		if id != "" {
			out[strings.ToLower(id)] = true
		}
	}
	return out
}

func cleanupPingDataForRemovedManagedDevices(db *pingx.DB, knownIDs []string, managedIDs map[string]bool) error {
	var firstErr error
	for _, id := range knownIDs {
		id = strings.TrimSpace(id)
		if id == "" || managedIDs[strings.ToLower(id)] {
			continue
		}
		if err := db.DeleteDeviceData(id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// refreshFromTrusted performs authoritative reconciliation from Managed Inventory.
// Trusted inventory + Role membership are the source of truth for monitoring metadata.
// Existing ping-owned rows for deleted devices are removed.
func (p *PingV2) refreshFromTrusted() (int, error) {
	if p == nil || p.DB == nil || p.Engine == nil {
		return 0, nil
	}

	knownPingIDs, err := p.DB.ListKnownDeviceIDs()
	if err != nil {
		return 0, err
	}

	devs, err := trusted.GetAll()
	if err != nil {
		return 0, err
	}

	trustedIDs := managedPingIdentitySet(devs)
	out := make([]pingx.TrackedDevice, 0, len(devs))
	var firstErr error

	for _, d := range devs {
		id := strings.TrimSpace(d.MAC)
		if id == "" {
			continue
		}

		// Managed inventory membership is authoritative for lifecycle retention.
		// A trusted device may temporarily have no IPv4; that makes it ineligible
		// for probing, but it must not be treated as deleted or lose monitoring
		// history/current health merely because address assignment is transient.
		memberships, mErr := trusted.ListMembershipsByMAC(id)
		if mErr != nil {
			if firstErr == nil {
				firstErr = mErr
			}
			continue
		}
		groupIDs := make([]string, 0, len(memberships))
		for _, m := range memberships {
			groupIDs = append(groupIDs, m.GroupID)
		}

		meta, mErr := buildPingMetaForTrustedV2(context.Background(), trusted.DB(), id, groupIDs)
		if mErr != nil {
			if firstErr == nil {
				firstErr = mErr
			}
			continue
		}
		if mErr = p.DB.UpsertDeviceMeta(meta); mErr != nil {
			if firstErr == nil {
				firstErr = mErr
			}
			continue
		}

		// Probe eligibility is separate from inventory existence. Preserve/update
		// metadata for Managed devices without an IPv4, but do not register them
		// with the active engine until a usable address returns.
		ip := strings.TrimSpace(d.IPv4)
		if ip == "" {
			continue
		}
		out = append(out, pingx.TrackedDevice{DeviceID: id, IP: ip, Meta: meta})
	}

	// Remove ping-owned lifecycle state for devices no longer present in Managed
	// Inventory. Reconcile every identity referenced by ping-owned tables, not
	// only device_ping_meta, so orphan health/samples/snapshots cannot survive and
	// later become phantom operational state.
	if err := cleanupPingDataForRemovedManagedDevices(p.DB, knownPingIDs, trustedIDs); err != nil && firstErr == nil {
		firstErr = err
	}

	p.Engine.SyncDevices(out)
	return len(out), firstErr
}

// reconcileRebootRegistration repairs only the requested Managed device. Holding
// the inventory lock through registration prevents a delete/move from being
// overwritten by a stale repair. The caller still probes the approved IP;
// historical health is not proof for a newly repaired registration.
func (p *PingV2) reconcileRebootRegistration(mac, approvedIP string) (pingx.TrackedDevice, error) {
	if p == nil || p.DB == nil || p.Engine == nil {
		return pingx.TrackedDevice{}, errors.New("monitoring engine unavailable")
	}
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	db := trusted.DB()
	if db == nil {
		return pingx.TrackedDevice{}, errors.New("managed inventory unavailable")
	}
	var id, ip string
	if err := db.QueryRow(`SELECT mac,ipv4 FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, deviceactions.CanonicalMAC(mac)).Scan(&id, &ip); err != nil {
		return pingx.TrackedDevice{}, errors.New("managed device unavailable during monitoring reconciliation")
	}
	id, ip = strings.TrimSpace(id), strings.TrimSpace(ip)
	if id == "" || ip == "" || ip != strings.TrimSpace(approvedIP) {
		return pingx.TrackedDevice{}, errors.New("managed IP differs from approved endpoint")
	}
	rows, err := db.Query(`SELECT group_id FROM device_group_memberships WHERE lower(replace(mac,'-',':'))=?`, deviceactions.CanonicalMAC(id))
	if err != nil {
		return pingx.TrackedDevice{}, err
	}
	var groupIDs []string
	for rows.Next() {
		var groupID string
		if err = rows.Scan(&groupID); err != nil {
			rows.Close()
			return pingx.TrackedDevice{}, err
		}
		groupIDs = append(groupIDs, groupID)
	}
	err = rows.Err()
	rows.Close() // release the cursor before metadata queries in a one-connection pool
	if err != nil {
		return pingx.TrackedDevice{}, err
	}
	meta, err := buildPingMetaForTrustedV2(context.Background(), db, id, groupIDs)
	if err != nil {
		return pingx.TrackedDevice{}, err
	}
	if current, ok := p.Engine.LookupDevice(id); ok && current.IP == ip {
		return current, nil
	}
	if err = p.DB.UpsertDeviceMeta(meta); err != nil {
		return pingx.TrackedDevice{}, err
	}
	// Retire the old revision first: wait for guarded old writes and prevent
	// an in-flight probe from recreating old endpoint health after deletion.
	p.Engine.InvalidateDevice(id)
	// Retain samples/snapshots, but retire current health that may describe
	// the missing/old endpoint. A later occurrence must not trust it either.
	if _, err = p.DB.SQL.Exec(`DELETE FROM device_health WHERE device_id=?`, id); err != nil {
		return pingx.TrackedDevice{}, err
	}
	p.Engine.RegisterDevices([]pingx.TrackedDevice{{DeviceID: id, IP: ip, Meta: meta}})
	current, ok := p.Engine.LookupDevice(id)
	if !ok || current.IP != ip {
		return pingx.TrackedDevice{}, errors.New("monitoring registration changed during reconciliation")
	}
	return current, nil
}

func (p *PingV2) requireReady(w http.ResponseWriter) bool {
	if p == nil || p.DB == nil || p.Engine == nil {
		http.Error(w, "ping_db_not_initialized", http.StatusServiceUnavailable)
		return false
	}
	return true
}

// ----------------------
// Status & Control
// ----------------------

func (p *PingV2) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	pingWriteJSON(w, p.Engine.Status())
}

func (p *PingV2) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !p.requireReady(w) {
		return
	}
	p.Engine.Start()
	registered, _ := p.refreshFromTrusted()
	pingWriteJSON(w, map[string]any{"ok": true, "registered": registered})
}

func (p *PingV2) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !p.requireReady(w) {
		return
	}
	p.Engine.Stop()
	pingWriteJSON(w, map[string]any{"ok": true})
}

// POST /api/ping/devices/refresh_from_trusted
// Registers (or re-registers) all trusted devices (with IPv4) into the ping engine.
func (p *PingV2) handleRefreshFromTrusted(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !p.requireReady(w) {
		return
	}
	registered, err := p.refreshFromTrusted()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	pingWriteJSON(w, map[string]any{"ok": true, "registered": registered})
}

// ----------------------
// Settings (profile)
// ----------------------

func (p *PingV2) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	row := p.DB.SQL.QueryRow(`SELECT mode, profile_json, updated_at FROM ping_profiles WHERE id='default'`)
	var mode, js, updatedAt string
	if err := row.Scan(&mode, &js, &updatedAt); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// profile_json may be {} or real JSON
	startupMode := "manual"
	if p != nil && p.DB != nil {
		// default to autostart if not set
		startupMode = strings.TrimSpace(strings.ToLower(mustGetSettingWithDefault(p.DB, "engine_startup_mode", "autostart")))
	}

	pingWriteJSON(w, map[string]any{
		"mode":                mode,
		"profile":             json.RawMessage(js),
		"updatedAt":           updatedAt,
		"use_role_intervals":  p.DB.GetBoolSetting("use_role_intervals", false),
		"engine_startup_mode": startupMode,
	})
}

func (p *PingV2) handleSettingsPost(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	// Toggle use_role_intervals (persist + runtime)
	if v, ok := body["use_role_intervals"].(bool); ok {
		if err := p.DB.SetBoolSetting("use_role_intervals", v); err != nil {
			http.Error(w, "could not save role interval setting", http.StatusInternalServerError)
			return
		}
		if p.Engine != nil {
			p.Engine.LoadProfileFromDB()
		}
	}
	// Engine startup policy (persist only; actual start/stop is controlled via /api/ping/start|stop)
	if v, ok := body["engine_startup_mode"].(string); ok {
		vv := strings.TrimSpace(strings.ToLower(v))
		switch vv {
		case "autostart", "manual", "disabled":
			_ = p.DB.SetSetting("engine_startup_mode", vv)
		default:
			http.Error(w, "invalid engine_startup_mode", 400)
			return
		}
	}
	// Apply smart defaults
	if v, ok := body["applySmart"].(bool); ok && v {
		prof := pingx.DefaultSmartProfile()
		if err := p.Engine.SaveProfileToDB(pingx.PingModeSmart, prof); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		p.Engine.LoadProfileFromDB()
		pingWriteJSON(w, map[string]any{"ok": true, "mode": "smart"})
		return
	}

	modeS, _ := body["mode"].(string)
	profile := body["profile"]
	// Allow settings-only update (e.g., use_role_intervals) without forcing mode/profile
	if modeS == "" || profile == nil {
		pingWriteJSON(w, map[string]any{"ok": true})
		return
	}

	if err := p.Engine.SaveProfileToDB(pingx.PingMode(modeS), profile); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	p.Engine.LoadProfileFromDB()
	pingWriteJSON(w, map[string]any{"ok": true})
}

// ----------------------
// Devices Meta (SQLite direct)
// ----------------------

func (p *PingV2) handleMetaList(w http.ResponseWriter, r *http.Request) {
	rows, err := p.DB.SQL.Query(`SELECT device_id, role, group_id, parent_id, policy_json, priority FROM device_ping_meta`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		var deviceID, role, groupID, policyJSON string
		var parentID sql.NullString
		var priority sql.NullInt64

		if err := rows.Scan(&deviceID, &role, &groupID, &parentID, &policyJSON, &priority); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		deviceID = strings.TrimSpace(deviceID)
		if deviceID == "" {
			continue
		}

		var parent any = nil
		if parentID.Valid {
			parent = parentID.String
		}

		var pr any = nil
		if priority.Valid {
			pr = int(priority.Int64)
		}

		out = append(out, map[string]any{
			"deviceId": deviceID,
			"role":     role,
			"groupId":  groupID,
			"parentId": parent,
			"policy":   json.RawMessage(policyJSON),
			"priority": pr,
		})
	}
	pingWriteJSON(w, out)
}

func (p *PingV2) handleMetaUpsert(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()

	// We accept the same JSON shape used by frontend:
	// {deviceId, role, groupId, parentId?, policy:{...}, priority?}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", 400)
		return
	}

	deviceID, _ := body["deviceId"].(string)
	role, _ := body["role"].(string)
	groupID, _ := body["groupId"].(string)
	deviceID = strings.TrimSpace(deviceID)
	role = strings.TrimSpace(role)
	groupID = strings.TrimSpace(groupID)

	if deviceID == "" || role == "" || groupID == "" {
		http.Error(w, "missing deviceId/role/groupId", 400)
		return
	}

	var parent any = nil
	if v, ok := body["parentId"]; ok {
		parent = v
	}

	// policy is arbitrary JSON object
	policy := body["policy"]
	if policy == nil {
		// default: ICMP enabled
		policy = map[string]any{"icmp": true, "tcp": false, "http": false}
	}
	policyBytes, _ := json.Marshal(policy)

	// priority optional
	var priority any = nil
	if v, ok := body["priority"]; ok {
		priority = v
	}

	_, err := p.DB.SQL.Exec(`
		INSERT INTO device_ping_meta(device_id, role, group_id, parent_id, policy_json, priority, updated_at)
		VALUES(?,?,?,?,?,?, datetime('now'))
		ON CONFLICT(device_id) DO UPDATE SET
		  role=excluded.role,
		  group_id=excluded.group_id,
		  parent_id=excluded.parent_id,
		  policy_json=excluded.policy_json,
		  priority=excluded.priority,
		  updated_at=datetime('now')
	`, deviceID, role, groupID, parent, string(policyBytes), priority)

	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	pingWriteJSON(w, map[string]any{"ok": true})
}

// ----------------------
// Health Summary (SQLite direct)
// ----------------------

func (p *PingV2) handleHealthSummary(w http.ResponseWriter, r *http.Request) {
	rows, err := p.DB.SQL.Query(`
		SELECT
			dh.device_id,
			dh.state,
			dh.confidence,
			dh.since,
			dh.last_change,
			dh.avg_latency_ms,
			dh.loss_rate,
			dh.updated_at,
			COALESCE(m.role, '') AS role,
			COALESCE(m.group_id, '') AS group_id,
			COALESCE((
				SELECT CAST(ps.latency_ms AS REAL)
				FROM ping_samples ps
				WHERE ps.device_id = dh.device_id AND ps.success = 1
				ORDER BY ps.at DESC
				LIMIT 1
			), 0) AS last_latency_ms,
				COALESCE((
					SELECT ps.at
					FROM ping_samples ps
					WHERE ps.device_id = dh.device_id AND ps.success = 1
					ORDER BY ps.at DESC
					LIMIT 1
				), '') AS last_success_at,
			COALESCE((
				SELECT ps.at
				FROM ping_samples ps
				WHERE ps.device_id = dh.device_id
				ORDER BY ps.at DESC
				LIMIT 1
			), '') AS last_sample_at
		FROM device_health dh
		LEFT JOIN device_ping_meta m ON m.device_id = dh.device_id
		WHERE trim(dh.device_id, char(9)||char(10)||char(11)||char(12)||char(13)||' ') <> ''
		ORDER BY dh.updated_at DESC
	`)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		var deviceID, state, sinceS, lastChangeS, updatedS string
		var role, groupID, lastSuccessAt, lastSampleAt string
		var confidence int
		var avgLatency, lossRate, lastLatency float64

		if err := rows.Scan(&deviceID, &state, &confidence, &sinceS, &lastChangeS, &avgLatency, &lossRate, &updatedS, &role, &groupID, &lastLatency, &lastSuccessAt, &lastSampleAt); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}

		out = append(out, map[string]any{
			"deviceId":      deviceID,
			"state":         state,
			"confidence":    confidence,
			"avgLatency":    avgLatency,
			"lastLatency":   lastLatency,
			"lossRate":      lossRate,
			"role":          role,
			"groupId":       groupID,
			"since":         sinceS,
			"lastChange":    lastChangeS,
			"updatedAt":     updatedS,
			"lastSuccessAt": lastSuccessAt,
			"lastSampleAt":  lastSampleAt,
		})
	}

	pingWriteJSON(w, out)
}

// ----------------------
// Samples (last 24h by default)
// GET /api/ping/samples?deviceId=...&from=RFC3339(optional)
// ----------------------

func (p *PingV2) handleSamples(w http.ResponseWriter, r *http.Request) {
	deviceID := strings.TrimSpace(r.URL.Query().Get("deviceId"))
	if deviceID == "" {
		http.Error(w, "deviceId required", 400)
		return
	}

	from := time.Now().Add(-24 * time.Hour)
	if fromS := r.URL.Query().Get("from"); fromS != "" {
		if t, err := time.Parse(time.RFC3339, fromS); err == nil {
			from = t
		}
	}

	rows, err := p.DB.SQL.Query(`
		SELECT probe_type, success, latency_ms, error, at
		FROM ping_samples
		WHERE device_id = ? AND at >= ?
		ORDER BY at ASC
	`, deviceID, from.UTC().Format(time.RFC3339Nano))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		var probeType, errStr, atStr string
		var successInt int
		var lat int

		if err := rows.Scan(&probeType, &successInt, &lat, &errStr, &atStr); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}

		out = append(out, map[string]any{
			"at":        atStr,
			"probe":     probeType,
			"success":   successInt == 1,
			"latencyMs": lat,
			"error":     errStr,
		})
	}

	pingWriteJSON(w, out)
}

// ----------------------
// Live Ping (on-demand)
// POST /api/ping/live/once { deviceId, ip(optional) }
// Returns a single probe result without mutating device_health.
// ----------------------
func (p *PingV2) handleLiveOnce(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !p.requireReady(w) {
		return
	}
	defer r.Body.Close()

	var body struct {
		DeviceID string `json:"deviceId"`
		IP       string `json:"ip"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	if deviceID == "" {
		http.Error(w, "deviceId required", http.StatusBadRequest)
		return
	}

	// Try lookup in engine registry. If missing, refresh from trusted and retry.
	d, ok := p.Engine.LookupDevice(deviceID)
	if !ok {
		_, _ = p.refreshFromTrusted()
		d, ok = p.Engine.LookupDevice(deviceID)
	}
	if !ok {
		// Live Ping is a Managed-device action, not a discovery/scan path.
		// Never trust a caller-supplied IP when the device is not registered.
		http.Error(w, "device not registered", http.StatusNotFound)
		return
	}

	probeType, success, lat, errStr := p.Engine.ExecuteManagedProbe(r.Context(), d)

	pingWriteJSON(w, map[string]any{
		"deviceId":  deviceID,
		"probe":     string(probeType),
		"success":   success,
		"latencyMs": lat,
		"error":     errStr,
		"at":        time.Now().UTC().Format(time.RFC3339Nano),
	})
}

// ----------------------
// Monitor Timeline (last 24h)
// GET /api/ping/monitor/timeline?deviceId=...
// ----------------------

func (p *PingV2) handleTimeline(w http.ResponseWriter, r *http.Request) {
	deviceID := strings.TrimSpace(r.URL.Query().Get("deviceId"))
	if deviceID == "" {
		http.Error(w, "deviceId required", 400)
		return
	}

	from := time.Now().Add(-24 * time.Hour)
	rows, err := p.DB.SQL.Query(`
		SELECT confidence, state, avg_latency_ms, loss_rate, at
		FROM health_snapshots
		WHERE device_id = ? AND at >= ?
		ORDER BY at ASC
	`, deviceID, from.UTC().Format(time.RFC3339Nano))
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	out := []map[string]any{}
	for rows.Next() {
		var conf int
		var state, at string
		var avg, loss float64
		if err := rows.Scan(&conf, &state, &avg, &loss, &at); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		out = append(out, map[string]any{
			"at":         at,
			"confidence": conf,
			"state":      state,
			"avgLatency": avg,
			"lossRate":   loss,
		})
	}

	pingWriteJSON(w, out)
}

// ----------------------
// Register devices (no trusted dependency)
// POST /api/ping/devices/register
// Body: [{deviceId, ip, role, groupId, parentId?, policy?, priority?}, ...]
// ----------------------

type pingRegisterReq struct {
	DeviceID string         `json:"deviceId"`
	IP       string         `json:"ip"`
	Role     string         `json:"role"`
	GroupID  string         `json:"groupId"`
	ParentID *string        `json:"parentId,omitempty"`
	Policy   map[string]any `json:"policy,omitempty"`
	Priority *int           `json:"priority,omitempty"`
}

func (p *PingV2) handleRegisterDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	var req []pingRegisterReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", 400)
		return
	}

	devs := make([]pingx.TrackedDevice, 0, len(req))
	for _, x := range req {
		x.DeviceID = strings.TrimSpace(x.DeviceID)
		x.IP = strings.TrimSpace(x.IP)
		if x.DeviceID == "" || x.IP == "" {
			continue
		}
		role := strings.TrimSpace(x.Role)
		if role == "" {
			role = string(pingx.RoleClient)
		}
		groupID := strings.TrimSpace(x.GroupID)
		if groupID == "" {
			groupID = "default"
		}
		policy := x.Policy
		if policy == nil {
			policy = map[string]any{"icmp": true, "tcp": false, "http": false}
		}
		policyBytes, _ := json.Marshal(policy)

		// upsert meta into sqlite
		if _, err := p.DB.SQL.Exec(`
			INSERT INTO device_ping_meta(device_id, role, group_id, parent_id, policy_json, priority, updated_at)
			VALUES(?,?,?,?,?,?, datetime('now'))
			ON CONFLICT(device_id) DO UPDATE SET
			  role=excluded.role,
			  group_id=excluded.group_id,
			  parent_id=excluded.parent_id,
			  policy_json=excluded.policy_json,
			  priority=excluded.priority,
			  updated_at=datetime('now')
		`, x.DeviceID, role, groupID, x.ParentID, string(policyBytes), x.Priority); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		// convert policy map -> pingx.ProbePolicy
		var pol pingx.ProbePolicy
		if b, ok := policy["icmp"].(bool); ok {
			pol.ICMPEnabled = b
		}
		if b, ok := policy["tcp"].(bool); ok {
			pol.TCPEnabled = b
		}
		if b, ok := policy["http"].(bool); ok {
			pol.HTTPEnabled = b
		}
		if v, ok := policy["tcpPorts"].([]any); ok {
			for _, it := range v {
				if n, ok := it.(float64); ok {
					pol.TCPPorts = append(pol.TCPPorts, int(n))
				}
			}
		}
		if v, ok := policy["httpUrl"].(string); ok {
			pol.HTTPURL = v
		}
		if n, ok := policy["httpTimeoutMs"].(float64); ok {
			pol.HTTPTimeoutMs = int(n)
		}

		meta := pingx.DevicePingMeta{
			DeviceID: x.DeviceID,
			Role:     pingx.DeviceRole(role),
			GroupID:  groupID,
			ParentID: x.ParentID,
			Policy:   pol,
			Priority: x.Priority,
		}

		devs = append(devs, pingx.TrackedDevice{
			DeviceID: x.DeviceID,
			IP:       x.IP,
			Meta:     meta,
		})
	}

	p.Engine.RegisterDevices(devs)
	pingWriteJSON(w, map[string]any{"ok": true, "registered": len(devs)})
}

// ----------------------
// Local JSON writer (avoid name conflict with existing helpers)
// ----------------------

func pingWriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// ----------------------
// Debug Scheduler (read-only)
// GET /api/ping/debug/scheduler
// ----------------------

func (p *PingV2) handleDebugScheduler(w http.ResponseWriter, r *http.Request) {
	info := p.Engine.DebugScheduler()
	pingWriteJSON(w, info)
}

// ----------------------
// ----------------------
// Role Profile Patch (safe contract)
// ----------------------

type rolePatchReq struct {
	Role  string         `json:"role"`
	Patch map[string]any `json:"patch"`
}

type roleResetReq struct {
	Role string `json:"role"`
}

type roleAddReq struct {
	Role     string `json:"role"`
	CopyFrom string `json:"copyFrom,omitempty"`
}

type roleDeleteReq struct {
	Role string `json:"role"`
}

// PATCH /api/ping/profile/role
// Applies a WHITELISTED patch to ping_profiles.default.profile_json.ByRole[role].
// Never overwrites whole profile from UI.
func (p *PingV2) handleRolePatch(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	if r.Method != http.MethodPatch {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	var req rolePatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid_json", http.StatusBadRequest)
		return
	}
	role := req.Role
	if role == "" {
		http.Error(w, "missing_role", http.StatusBadRequest)
		return
	}
	if req.Patch == nil || len(req.Patch) == 0 {
		http.Error(w, "missing_patch", http.StatusBadRequest)
		return
	}

	// Load current profile JSON from DB (source of truth)
	row := p.DB.SQL.QueryRow(`SELECT mode, profile_json FROM ping_profiles WHERE id='default'`)
	var mode string
	var js string
	if err := row.Scan(&mode, &js); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var prof pingx.SmartPingProfile
	if err := json.Unmarshal([]byte(js), &prof); err != nil {
		http.Error(w, "invalid_profile_json", http.StatusInternalServerError)
		return
	}
	if prof.ByRole == nil {
		prof.ByRole = make(map[pingx.DeviceRole]pingx.RolePingSettings)
	}

	key := pingx.DeviceRole(role)
	cur, ok := prof.ByRole[key]
	if !ok {
		http.Error(w, "role_not_found", http.StatusNotFound)
		return
	}

	// Whitelist patch keys only
	for k, v := range req.Patch {
		switch k {
		case "IntervalSeconds":
			if n, ok := v.(float64); ok && int(n) > 0 {
				cur.IntervalSeconds = int(n)
			}
		case "OfflineAfter":
			if n, ok := v.(float64); ok && int(n) > 0 {
				cur.OfflineAfter = int(n)
			}
		case "RecoverAfter":
			if n, ok := v.(float64); ok && int(n) >= 0 {
				cur.RecoverAfter = int(n)
			}
		case "BurstOnFail":
			if b, ok := v.(bool); ok {
				cur.BurstOnFail = b
			}
		case "BurstCount":
			if n, ok := v.(float64); ok && int(n) >= 0 && int(n) <= 20 {
				cur.BurstCount = int(n)
			}
		case "ProbesPerCycle":
			if n, ok := v.(float64); ok && int(n) > 0 && int(n) <= 10 {
				cur.ProbesPerCycle = int(n)
			}
		case "LatencyGoodMaxMs":
			if n, ok := v.(float64); ok && int(n) > 0 {
				cur.LatencyGoodMaxMs = int(n)
			}
		case "LatencyWarnMaxMs":
			if n, ok := v.(float64); ok && int(n) > 0 {
				cur.LatencyWarnMaxMs = int(n)
			}
		case "LatencyDangerMaxMs":
			if n, ok := v.(float64); ok && int(n) > 0 {
				cur.LatencyDangerMaxMs = int(n)
			}
		case "LossGoodMaxPct":
			if n, ok := v.(float64); ok && int(n) >= 0 && int(n) <= 100 {
				cur.LossGoodMaxPct = int(n)
			}
		case "LossWarnMaxPct":
			if n, ok := v.(float64); ok && int(n) >= 0 && int(n) <= 100 {
				cur.LossWarnMaxPct = int(n)
			}
		case "LossDangerMaxPct":
			if n, ok := v.(float64); ok && int(n) >= 0 && int(n) <= 100 {
				cur.LossDangerMaxPct = int(n)
			}
		default:
			// ignore unknown keys
		}
	}

	prof.ByRole[key] = cur
	prof.Mode = pingx.PingMode(mode)

	if err := p.Engine.SaveProfileToDB(pingx.PingMode(mode), prof); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p.Engine.LoadProfileFromDB()
	pingWriteJSON(w, map[string]any{"ok": true})
}

// POST /api/ping/profile/role/reset
// Resets role settings back to DefaultSmartProfile().ByRole[role] if present.
func (p *PingV2) handleRoleReset(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	var req roleResetReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid_json", http.StatusBadRequest)
		return
	}
	role := req.Role
	if role == "" {
		http.Error(w, "missing_role", http.StatusBadRequest)
		return
	}

	// Load current profile JSON from DB
	row := p.DB.SQL.QueryRow(`SELECT mode, profile_json FROM ping_profiles WHERE id='default'`)
	var mode string
	var js string
	if err := row.Scan(&mode, &js); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var prof pingx.SmartPingProfile
	if err := json.Unmarshal([]byte(js), &prof); err != nil {
		http.Error(w, "invalid_profile_json", http.StatusInternalServerError)
		return
	}
	if prof.ByRole == nil {
		prof.ByRole = make(map[pingx.DeviceRole]pingx.RolePingSettings)
	}

	rk := pingx.DeviceRole(strings.TrimSpace(role))

	// A2: Default roles -> restore canonical defaults (never delete)
	if pingx.IsDefaultRole(rk) {
		def := pingx.DefaultRolesProfile()
		prof.ByRole[rk] = def[rk]
	} else {
		// A2: User roles -> block reset if role is referenced by any ROLE group
		allGroups, gerr := groups.List(trusted.DB())
		if gerr != nil {
			http.Error(w, gerr.Error(), http.StatusInternalServerError)
			return
		}
		for _, g := range allGroups {
			if strings.TrimSpace(g.GroupType) != "role" {
				continue
			}
			if g.RoleID != nil && strings.TrimSpace(*g.RoleID) == string(rk) {
				http.Error(w, "role_in_use", http.StatusConflict)
				return
			}
		}

		// Safe reset (user role not in use)
		def := pingx.DefaultSmartProfile()
		defSet, ok := def.ByRole[rk]
		if !ok {
			http.Error(w, "unknown_role", http.StatusNotFound)
			return
		}
		prof.ByRole[rk] = defSet
	}

	prof.Mode = pingx.PingMode(mode)

	if err := p.Engine.SaveProfileToDB(pingx.PingMode(mode), prof); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p.Engine.LoadProfileFromDB()
	pingWriteJSON(w, map[string]any{"ok": true})
}

// POST /api/ping/profile/role/add
// Creates a NEW user role in ping_profiles.default.profile_json.ByRole.
// Rules:
// - cannot create default roles
// - cannot overwrite existing
// - can optionally clone from another role
func (p *PingV2) handleRoleAdd(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	var req roleAddReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid_json", http.StatusBadRequest)
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		http.Error(w, "missing_role", http.StatusBadRequest)
		return
	}
	role = strings.ToLower(role)

	key := pingx.DeviceRole(role)
	if pingx.IsDefaultRole(key) {
		http.Error(w, "default_role_protected", http.StatusConflict)
		return
	}

	// Load current profile JSON from DB
	row := p.DB.SQL.QueryRow(`SELECT mode, profile_json FROM ping_profiles WHERE id='default'`)
	var mode string
	var js string
	if err := row.Scan(&mode, &js); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var prof pingx.SmartPingProfile
	if err := json.Unmarshal([]byte(js), &prof); err != nil {
		http.Error(w, "invalid_profile_json", http.StatusInternalServerError)
		return
	}
	if prof.ByRole == nil {
		prof.ByRole = make(map[pingx.DeviceRole]pingx.RolePingSettings)
	}
	if _, exists := prof.ByRole[key]; exists {
		http.Error(w, "role_exists", http.StatusConflict)
		return
	}

	// Seed settings
	seed := func() pingx.RolePingSettings {
		// default seed = client role settings (safe & conservative)
		defs := pingx.DefaultRolesProfile()
		if v, ok := defs[pingx.DeviceRole("client")]; ok {
			return v
		}
		// fallback: empty (should not happen)
		return pingx.RolePingSettings{}
	}()

	// Optional clone
	copyFrom := strings.TrimSpace(req.CopyFrom)
	if copyFrom != "" {
		copyKey := pingx.DeviceRole(strings.ToLower(copyFrom))
		if v, ok := prof.ByRole[copyKey]; ok {
			seed = v
		}
	}

	prof.ByRole[key] = seed
	prof.Mode = pingx.PingMode(mode)

	if err := p.Engine.SaveProfileToDB(pingx.PingMode(mode), prof); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p.Engine.LoadProfileFromDB()
	pingWriteJSON(w, map[string]any{"ok": true})
}

// POST /api/ping/profile/role/delete
// Deletes a USER role from profile, if not referenced by any role-group and not used in device_ping_meta.
func (p *PingV2) handleRoleDelete(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	defer r.Body.Close()

	var req roleDeleteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid_json", http.StatusBadRequest)
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		http.Error(w, "missing_role", http.StatusBadRequest)
		return
	}
	role = strings.ToLower(role)

	key := pingx.DeviceRole(role)
	if pingx.IsDefaultRole(key) {
		http.Error(w, "default_role_protected", http.StatusConflict)
		return
	}

	// Block delete if any ROLE group references this role_id
	allGroups, gerr := groups.List(trusted.DB())
	if gerr != nil {
		http.Error(w, gerr.Error(), http.StatusInternalServerError)
		return
	}
	for _, g := range allGroups {
		if strings.TrimSpace(g.GroupType) != "role" {
			continue
		}
		if g.RoleID != nil && strings.ToLower(strings.TrimSpace(*g.RoleID)) == role {
			http.Error(w, "role_in_use", http.StatusConflict)
			return
		}
	}

	// Block delete if any device_ping_meta row uses this role
	var one int
	q := p.DB.SQL.QueryRow(`SELECT 1 FROM device_ping_meta WHERE role = ? LIMIT 1`, role)
	if err := q.Scan(&one); err == nil {
		http.Error(w, "role_in_use", http.StatusConflict)
		return
	}

	// Load current profile JSON from DB
	row := p.DB.SQL.QueryRow(`SELECT mode, profile_json FROM ping_profiles WHERE id='default'`)
	var mode string
	var js string
	if err := row.Scan(&mode, &js); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var prof pingx.SmartPingProfile
	if err := json.Unmarshal([]byte(js), &prof); err != nil {
		http.Error(w, "invalid_profile_json", http.StatusInternalServerError)
		return
	}
	if prof.ByRole == nil {
		prof.ByRole = make(map[pingx.DeviceRole]pingx.RolePingSettings)
	}

	if _, exists := prof.ByRole[key]; !exists {
		http.Error(w, "role_not_found", http.StatusNotFound)
		return
	}

	delete(prof.ByRole, key)
	prof.Mode = pingx.PingMode(mode)

	if err := p.Engine.SaveProfileToDB(pingx.PingMode(mode), prof); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p.Engine.LoadProfileFromDB()
	pingWriteJSON(w, map[string]any{"ok": true})
}

// GET /api/ping/profile
// ----------------------
func (p *PingV2) handleProfile(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	profile := p.Engine.Profile()

	resp := map[string]any{
		"mode":      profile.Mode,
		"global":    profile.Global,
		"byRole":    profile.ByRole,
		"groups":    profile.Groups,
		"updatedAt": profile.UpdatedAt,
		"managedBy": "smart-engine",
	}

	pingWriteJSON(w, resp)
}
