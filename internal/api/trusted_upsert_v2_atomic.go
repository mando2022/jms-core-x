package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"discoverypro/internal/pingx"
	"discoverypro/internal/trusted"
)

// upsertTrustedV2Atomic performs (1) ping meta orchestration and (2) trusted upsert
// in a single sqlite transaction by attaching ping.db to the same connection.
//
// Additive-only / Optional:
// - Enabled ONLY when TRUSTED_V2_ATOMIC=1.
// - Falls back to legacy behavior at call-site.
func upsertTrustedV2Atomic(ctx context.Context, mac string, allGroupIDs []string, dev trusted.DeviceInfo, memberships map[string][]string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(mac) == "" {
		return errors.New("missing_mac")
	}
	if PingDB == nil {
		return ErrPingDBNotReady
	}

	// Build ping meta deterministically from the provided group IDs.
	meta, err := buildPingMetaForTrustedV2(ctx, trusted.DB(), mac, allGroupIDs)
	if err != nil {
		return err
	}

	// Resolve ping.db path (stable and supports env override).
	pingPath := resolvePingDBPath()

	// One-connection approach to avoid leaking ATTACH into the pool:
	// - Acquire a dedicated connection
	// - ATTACH ping.db
	// - BEGIN tx
	// - Write ping + trusted
	// - COMMIT
	// - DETACH
	// - Close connection
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	if trusted.DB() == nil {
		return errors.New("trusted_db_not_initialized")
	}

	conn, err := trusted.DB().Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Attach before BEGIN to avoid implicit commits.
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS ping", pingPath); err != nil {
		return fmt.Errorf("attach_ping_db_failed: %w", err)
	}
	// Ensure we detach even on failure.
	defer func() { _, _ = conn.ExecContext(ctx, "DETACH DATABASE ping") }()

	tx, err := conn.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertPingMetaInAttachedDB(tx, meta); err != nil {
		return err
	}
	if err := trusted.UpsertDeviceWithMembershipsV2InTx(tx, dev, memberships); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

func upsertPingMetaInAttachedDB(tx *sql.Tx, m pingx.DevicePingMeta) error {
	if tx == nil {
		return errors.New("missing_tx")
	}
	policyJSON, _ := json.Marshal(m.Policy)
	_, err := tx.Exec(`
        INSERT INTO ping.device_ping_meta (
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

// buildPingMetaForTrustedV2 is a lock-free, query-minimal equivalent of ApplyTrustedMembershipOrchestration.
// It avoids calling groups.List (which takes global locks) to prevent deadlocks inside atomic flows.
type pingMetaQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func buildPingMetaForTrustedV2(ctx context.Context, db pingMetaQueryer, mac string, groupIDs []string) (pingx.DevicePingMeta, error) {
	if strings.TrimSpace(mac) == "" {
		return pingx.DevicePingMeta{}, errors.New("missing_mac")
	}
	// Unique, non-empty group IDs (preserve order not required here).
	seen := map[string]bool{}
	uniq := make([]string, 0, len(groupIDs))
	for _, id := range groupIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}

	// Load only the referenced groups.
	// We need: id, group_type, role_id, policy_id, priority.
	if len(uniq) == 0 {
		return pingx.DevicePingMeta{}, ErrNoRoleGroupAssigned
	}
	ph := make([]string, 0, len(uniq))
	args := make([]any, 0, len(uniq))
	for _, id := range uniq {
		ph = append(ph, "?")
		args = append(args, id)
	}
	q := fmt.Sprintf(`
        SELECT id, group_type, role_id, policy_id, priority
        FROM groups
        WHERE id IN (%s)
    `, strings.Join(ph, ","))

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return pingx.DevicePingMeta{}, err
	}
	defer rows.Close()

	type grp struct {
		id       string
		gtype    string
		roleID   sql.NullString
		policyID sql.NullString
		prio     sql.NullString
	}
	byID := map[string]grp{}
	for rows.Next() {
		var g grp
		if err := rows.Scan(&g.id, &g.gtype, &g.roleID, &g.policyID, &g.prio); err != nil {
			return pingx.DevicePingMeta{}, err
		}
		g.gtype = strings.ToLower(strings.TrimSpace(g.gtype))
		byID[g.id] = g
	}
	if err := rows.Err(); err != nil {
		return pingx.DevicePingMeta{}, err
	}

	// Resolve exactly one role group.
	var roleGroup *grp
	for _, id := range uniq {
		g, ok := byID[id]
		if !ok {
			continue
		}
		if g.gtype == "role" {
			if roleGroup != nil {
				return pingx.DevicePingMeta{}, ErrMultipleRoleGroupsNotAllowed
			}
			tmp := g
			roleGroup = &tmp
		}
	}
	if roleGroup == nil {
		return pingx.DevicePingMeta{}, ErrNoRoleGroupAssigned
	}
	if !roleGroup.roleID.Valid || strings.TrimSpace(roleGroup.roleID.String) == "" {
		return pingx.DevicePingMeta{}, ErrRoleGroupMissingRoleID
	}

	// Resolve policy id: prefer policy_id, fallback to role_id.
	polID := strings.TrimSpace(roleGroup.roleID.String)
	if roleGroup.policyID.Valid && strings.TrimSpace(roleGroup.policyID.String) != "" {
		polID = strings.TrimSpace(roleGroup.policyID.String)
	}

	// Defaults (safe): ICMP enabled.
	pol := pingx.ProbePolicy{ICMPEnabled: true}
	var prio *int

	var probeJSON string
	var prioTxt sql.NullString
	err = db.QueryRowContext(ctx, `SELECT probe_json, priority FROM ping_policies WHERE id = ?`, polID).Scan(&probeJSON, &prioTxt)
	if err == nil {
		// priority resolution: group override > policy priority > nil
		if roleGroup.prio.Valid && strings.TrimSpace(roleGroup.prio.String) != "" {
			prio = mapPriorityToInt(roleGroup.prio.String)
		} else if prioTxt.Valid {
			prio = mapPriorityToInt(prioTxt.String)
		}
		// parse probe_json same as legacy path
		var m map[string]any
		if json.Unmarshal([]byte(probeJSON), &m) == nil {
			if b, ok := m["icmp"].(bool); ok {
				pol.ICMPEnabled = b
			}
			if b, ok := m["tcp"].(bool); ok {
				pol.TCPEnabled = b
			}
			if b, ok := m["http"].(bool); ok {
				pol.HTTPEnabled = b
			}
			if v, ok := m["tcpPorts"].([]any); ok {
				for _, it := range v {
					if n, ok := it.(float64); ok {
						pol.TCPPorts = append(pol.TCPPorts, int(n))
					}
				}
			}
			if s, ok := m["httpUrl"].(string); ok {
				pol.HTTPURL = s
			}
			if n, ok := m["httpTimeoutMs"].(float64); ok {
				pol.HTTPTimeoutMs = int(n)
			}
			if t, ok := m["type"].(string); ok {
				tt := strings.ToLower(strings.TrimSpace(t))
				if tt == "icmp" {
					pol.ICMPEnabled = true
				}
				if tt == "icmp+tcp" {
					pol.ICMPEnabled = true
					pol.TCPEnabled = true
				}
			}
		}
	}

	meta := pingx.DevicePingMeta{
		DeviceID: mac,
		Role:     pingx.DeviceRole(strings.TrimSpace(roleGroup.roleID.String)),
		GroupID:  roleGroup.id,
		ParentID: nil,
		Policy:   pol,
		Priority: prio,
	}
	return meta, nil
}
