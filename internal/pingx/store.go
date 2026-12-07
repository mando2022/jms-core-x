package pingx

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

/*
ملاحظات مهمة:
- هذا الملف مسؤول فقط عن التخزين (Persistence)
- لا يوجد منطق Ping أو Confidence هنا
- كل الدوال Atomic وبسيطة
*/

// ---------------------------
// Ping Samples
// ---------------------------

func (d *DB) InsertSample(s PingSample) error {
	deviceID, err := normalizeRequiredDeviceID(s.DeviceID)
	if err != nil {
		return err
	}
	s.DeviceID = deviceID
	_, err = d.SQL.Exec(`
		INSERT INTO ping_samples (
			device_id, probe_type, success, latency_ms, error, at
		) VALUES (?, ?, ?, ?, ?, ?)
	`,
		s.DeviceID,
		string(s.ProbeType),
		boolToInt(s.Success),
		s.LatencyMs,
		s.Error,
		s.At.UTC().Format(time.RFC3339Nano),
	)
	return err
}

// ---------------------------
// Device Health (current state)
// ---------------------------

func (d *DB) UpsertHealth(h DeviceHealth) error {
	deviceID, err := normalizeRequiredDeviceID(h.DeviceID)
	if err != nil {
		return err
	}
	h.DeviceID = deviceID
	_, err = d.SQL.Exec(`
		INSERT INTO device_health (
			device_id, state, confidence,
			since, last_change,
			avg_latency_ms, loss_rate,
			updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET
			state          = excluded.state,
			confidence     = excluded.confidence,
			since          = excluded.since,
			last_change    = excluded.last_change,
			avg_latency_ms = excluded.avg_latency_ms,
			loss_rate      = excluded.loss_rate,
			updated_at     = excluded.updated_at
	`,
		h.DeviceID,
		string(h.State),
		h.Confidence,
		h.Since.UTC().Format(time.RFC3339Nano),
		h.LastChange.UTC().Format(time.RFC3339Nano),
		h.AvgLatencyMs,
		h.LossRate,
		h.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

// ---------------------------
// Health Snapshots (Monitor)
// ---------------------------

func (d *DB) InsertSnapshot(
	deviceID string,
	confidence int,
	state HealthState,
	avgLatency float64,
	lossRate float64,
	at time.Time,
) error {
	deviceID, err := normalizeRequiredDeviceID(deviceID)
	if err != nil {
		return err
	}
	_, err = d.SQL.Exec(`
		INSERT INTO health_snapshots (
			device_id, confidence, state,
			avg_latency_ms, loss_rate, at
		) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(device_id, at) DO UPDATE SET
			confidence     = excluded.confidence,
			state          = excluded.state,
			avg_latency_ms = excluded.avg_latency_ms,
			loss_rate      = excluded.loss_rate
	`,
		deviceID,
		confidence,
		string(state),
		avgLatency,
		lossRate,
		at.UTC().Format(time.RFC3339Nano),
	)
	return err
}

// ---------------------------
// Queries for API
// ---------------------------

func (d *DB) GetHealthSummary() ([]DeviceHealth, error) {
	rows, err := d.SQL.Query(`
		SELECT
			device_id,
			state,
			confidence,
			since,
			last_change,
			avg_latency_ms,
			loss_rate,
			updated_at
		FROM device_health
		ORDER BY updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceHealth

	for rows.Next() {
		var h DeviceHealth
		var state string
		var sinceS, lastChangeS, updatedS string

		if err := rows.Scan(
			&h.DeviceID,
			&state,
			&h.Confidence,
			&sinceS,
			&lastChangeS,
			&h.AvgLatencyMs,
			&h.LossRate,
			&updatedS,
		); err != nil {
			return nil, err
		}

		h.DeviceID = strings.TrimSpace(h.DeviceID)
		if h.DeviceID == "" {
			continue
		}
		h.State = HealthState(state)
		h.Since, _ = time.Parse(time.RFC3339Nano, sinceS)
		h.LastChange, _ = time.Parse(time.RFC3339Nano, lastChangeS)
		h.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedS)

		out = append(out, h)
	}

	return out, rows.Err()
}

func (d *DB) GetSamples(deviceID string, from time.Time) ([]PingSample, error) {
	deviceID, err := normalizeRequiredDeviceID(deviceID)
	if err != nil {
		return nil, err
	}
	rows, err := d.SQL.Query(`
		SELECT
			probe_type, success, latency_ms, error, at
		FROM ping_samples
		WHERE device_id = ? AND at >= ?
		ORDER BY at ASC
	`,
		deviceID,
		from.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PingSample

	for rows.Next() {
		var s PingSample
		var probe string
		var successInt int
		var atS string

		if err := rows.Scan(
			&probe,
			&successInt,
			&s.LatencyMs,
			&s.Error,
			&atS,
		); err != nil {
			return nil, err
		}

		s.DeviceID = deviceID
		s.ProbeType = ProbeType(probe)
		s.Success = successInt == 1
		s.At, _ = time.Parse(time.RFC3339Nano, atS)

		out = append(out, s)
	}

	return out, nil
}

func (d *DB) GetTimeline(deviceID string, from time.Time) ([]HealthSnapshot, error) {
	deviceID, err := normalizeRequiredDeviceID(deviceID)
	if err != nil {
		return nil, err
	}
	rows, err := d.SQL.Query(`
		SELECT
			confidence, state, avg_latency_ms, loss_rate, at
		FROM health_snapshots
		WHERE device_id = ? AND at >= ?
		ORDER BY at ASC
	`,
		deviceID,
		from.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []HealthSnapshot

	for rows.Next() {
		var s HealthSnapshot
		var state string
		var atS string

		if err := rows.Scan(
			&s.Confidence,
			&state,
			&s.AvgLatency,
			&s.LossRate,
			&atS,
		); err != nil {
			return nil, err
		}

		s.DeviceID = deviceID
		s.State = HealthState(state)
		s.At, _ = time.Parse(time.RFC3339Nano, atS)

		out = append(out, s)
	}

	return out, nil
}

// ---------------------------
// Device Meta
// ---------------------------

func (d *DB) ListDeviceMeta() ([]DevicePingMeta, error) {
	rows, err := d.SQL.Query(`
		SELECT device_id, role, group_id, parent_id, policy_json, priority
		FROM device_ping_meta
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DevicePingMeta

	for rows.Next() {
		var m DevicePingMeta
		var role string
		var parent sql.NullString
		var priority sql.NullInt64
		var policyJSON string

		if err := rows.Scan(
			&m.DeviceID,
			&role,
			&m.GroupID,
			&parent,
			&policyJSON,
			&priority,
		); err != nil {
			return nil, err
		}

		m.DeviceID = strings.TrimSpace(m.DeviceID)
		if m.DeviceID == "" {
			continue
		}
		m.Role = DeviceRole(role)
		if parent.Valid {
			m.ParentID = &parent.String
		}
		if priority.Valid {
			p := int(priority.Int64)
			m.Priority = &p
		}

		_ = json.Unmarshal([]byte(policyJSON), &m.Policy)
		out = append(out, m)
	}

	return out, nil
}

func (d *DB) UpsertDeviceMeta(m DevicePingMeta) error {
	deviceID, err := normalizeRequiredDeviceID(m.DeviceID)
	if err != nil {
		return err
	}
	m.DeviceID = deviceID
	policyJSON, _ := json.Marshal(m.Policy)

	_, err = d.SQL.Exec(`
		INSERT INTO device_ping_meta (
			device_id, role, group_id, parent_id, policy_json, priority, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, datetime('now'))
		ON CONFLICT(device_id) DO UPDATE SET
			role=excluded.role,
			group_id=excluded.group_id,
			parent_id=excluded.parent_id,
			policy_json=excluded.policy_json,
			priority=excluded.priority,
			updated_at=datetime('now')
	`,
		m.DeviceID,
		string(m.Role),
		m.GroupID,
		m.ParentID,
		string(policyJSON),
		m.Priority,
	)
	return err
}

// ListKnownDeviceIDs returns the canonical identities referenced by any
// ping-owned monitoring table. It is used by authoritative inventory
// reconciliation so stale health/history cannot survive merely because the
// device_ping_meta row is already missing.
func (d *DB) ListKnownDeviceIDs() ([]string, error) {
	rows, err := d.SQL.Query(`
		SELECT device_id FROM device_ping_meta
		UNION ALL SELECT device_id FROM device_health
		UNION ALL SELECT device_id FROM ping_samples
		UNION ALL SELECT device_id FROM health_snapshots
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	set := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		id = strings.ToLower(strings.TrimSpace(id))
		if id != "" {
			set[id] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// ---------------------------
// Managed-device lifecycle cleanup
// ---------------------------

// DeleteDeviceData removes all ping-owned state/history for a device that was
// explicitly removed from Managed/Trusted inventory. It is intentionally not
// used for temporary discovery disappearance.
func (d *DB) DeleteDeviceData(deviceID string) error {
	tx, err := d.SQL.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	deviceExpr := sqliteTrimDeviceIDExpr("device_id")
	argExpr := sqliteTrimDeviceIDExpr("?")
	for _, q := range []string{
		fmt.Sprintf("DELETE FROM ping_samples WHERE lower(%s) = lower(%s)", deviceExpr, argExpr),
		fmt.Sprintf("DELETE FROM health_snapshots WHERE lower(%s) = lower(%s)", deviceExpr, argExpr),
		fmt.Sprintf("DELETE FROM device_health WHERE lower(%s) = lower(%s)", deviceExpr, argExpr),
		fmt.Sprintf("DELETE FROM device_ping_meta WHERE lower(%s) = lower(%s)", deviceExpr, argExpr),
		// alert_mutes is keyed by MAC but uses the same canonical whitespace policy.
		fmt.Sprintf("DELETE FROM alert_mutes WHERE lower(%s) = lower(%s)", strings.Replace(deviceExpr, "device_id", "mac", 1), argExpr),
	} {
		if _, err := tx.Exec(q, deviceID); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// ---------------------------
// TTL Cleanup (24h)
// ---------------------------

func (d *DB) TTL24hCleanup() error {
	_, err := d.SQL.Exec(`
		DELETE FROM ping_samples
		WHERE at < datetime('now', '-24 hours')
	`)
	if err != nil {
		return err
	}

	_, err = d.SQL.Exec(`
		DELETE FROM health_snapshots
		WHERE at < datetime('now', '-24 hours')
	`)
	return err
}

// ---------------------------
// Helpers
// ---------------------------

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------------------------
// Settings (KV)
// ---------------------------

func (d *DB) GetSetting(key string) (string, error) {
	row := d.SQL.QueryRow(`SELECT value FROM ping_settings WHERE key = ?`, key)
	var v string
	if err := row.Scan(&v); err != nil {
		return "", err
	}
	return v, nil
}

func (d *DB) SetSetting(key, value string) error {
	_, err := d.SQL.Exec(`
		INSERT INTO ping_settings (key, value)
		VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, key, value)
	return err
}

func (d *DB) GetBoolSetting(key string, def bool) bool {
	v, err := d.GetSetting(key)
	if err != nil {
		return def
	}
	v = strings.TrimSpace(strings.ToLower(v))
	return v == "true" || v == "1" || v == "yes"
}

func (d *DB) SetBoolSetting(key string, val bool) error {
	if val {
		return d.SetSetting(key, "true")
	}
	return d.SetSetting(key, "false")
}
