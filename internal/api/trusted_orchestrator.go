package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"discoverypro/internal/groups"
	"discoverypro/internal/pingx"
	"discoverypro/internal/trusted"
)

var (
	ErrNoRoleGroupAssigned          = errors.New("no_role_group_assigned")
	ErrMultipleRoleGroupsNotAllowed = errors.New("multiple_role_groups_not_allowed")
	ErrRoleGroupMissingRoleID       = errors.New("role_group_missing_role_id")
	ErrPingDBNotReady               = errors.New("ping_db_not_initialized")
)

func mapPriorityToInt(p string) *int {
	switch strings.ToUpper(strings.TrimSpace(p)) {
	case "HIGH":
		v := 1
		return &v
	case "NORMAL", "MED", "MEDIUM":
		v := 2
		return &v
	case "LOW":
		v := 3
		return &v
	default:
		return nil
	}
}

// ApplyTrustedMembershipOrchestration
// Called BEFORE persisting memberships.
// Enforces exactly ONE role-group, then syncs device_ping_meta.
//
// Source of truth for per-device ping role = device_ping_meta table (pingx).
func ApplyTrustedMembershipOrchestration(mac string, groupIDs []string) error {
	if mac == "" {
		return errors.New("missing_mac")
	}
	if PingDB == nil {
		return ErrPingDBNotReady
	}

	// Load groups from trusted DB
	all, err := groups.List(trusted.DB())
	if err != nil {
		return err
	}

	byID := make(map[string]groups.Group, len(all))
	for _, g := range all {
		byID[g.ID] = g
	}

	// Resolve exactly one role-group (group_type == "role")
	var roleGroup *groups.Group
	for _, gid := range groupIDs {
		g, ok := byID[gid]
		if !ok {
			continue
		}
		if g.GroupType == "role" {
			if roleGroup != nil {
				return ErrMultipleRoleGroupsNotAllowed
			}
			tmp := g
			roleGroup = &tmp
		}
	}

	if roleGroup == nil {
		return ErrNoRoleGroupAssigned
	}
	if roleGroup.RoleID == nil || strings.TrimSpace(*roleGroup.RoleID) == "" {
		return ErrRoleGroupMissingRoleID
	}

	// Resolve policy_id:
	// - prefer explicit groups.policy_id
	// - fallback to role_id (safe, deterministic)
	policyID := ""
	if roleGroup.RoleID != nil {
		policyID = strings.TrimSpace(*roleGroup.RoleID)
	}
	if roleGroup.PolicyID != nil && strings.TrimSpace(*roleGroup.PolicyID) != "" {
		policyID = strings.TrimSpace(*roleGroup.PolicyID)
	}

	// Defaults (must be safe: ICMP enabled, otherwise engine will not probe)
	pol := pingx.ProbePolicy{
		ICMPEnabled: true,
	}
	var prio *int = nil

	// Load ping_policies row (from trusted DB)
	var row *sql.Row
	trusted.DbMu.Lock()
	row = trusted.DB().QueryRow(
		`SELECT probe_json, priority FROM ping_policies WHERE id = ?`,
		policyID,
	)

	var probeJSON string
	var prioTxt sql.NullString
	err = row.Scan(&probeJSON, &prioTxt)
	trusted.DbMu.Unlock()

	if err == nil {
		// priority mapping: HIGH->1, MED->2, LOW->3
		// C: Priority resolution
		// 1) group priority override
		// 2) role default priority (ping_policies)
		// 3) nil

		if roleGroup.Priority != "" {
			prio = mapPriorityToInt(roleGroup.Priority)
		} else if prioTxt.Valid {
			prio = mapPriorityToInt(prioTxt.String)
		}

		// probe_json parsing supports two formats:
		// 1) explicit map: {"icmp":true,"tcp":false,"http":false,"tcpPorts":[80,443]}
		// 2) legacy seed: {"type":"icmp"} or {"type":"icmp+tcp"}
		var m map[string]any
		if json.Unmarshal([]byte(probeJSON), &m) == nil {
			// explicit format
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

			// legacy seed format
			if t, ok := m["type"].(string); ok {
				tt := strings.ToLower(strings.TrimSpace(t))
				if tt == "icmp" {
					pol.ICMPEnabled = true
				}
				if tt == "icmp+tcp" {
					pol.ICMPEnabled = true
					pol.TCPEnabled = true
					// NOTE: tcp ports are only effective if present; keep empty (no guessing ports)
				}
			}
		}
	}

	// Build meta per actual pingx.DevicePingMeta struct (types.go)
	meta := pingx.DevicePingMeta{
		DeviceID: mac,
		Role:     pingx.DeviceRole(*roleGroup.RoleID),
		GroupID:  roleGroup.ID,
		ParentID: nil,
		Policy:   pol,
		Priority: prio,
	}

	// Upsert via existing method in pingx/store.go
	return PingDB.UpsertDeviceMeta(meta)
}
