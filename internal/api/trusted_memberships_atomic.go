package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"discoverypro/internal/trusted"
)

// replaceTrustedMembershipsAtomic performs (1) ping meta orchestration and (2) memberships replace
// in a single sqlite transaction by attaching ping.db to the same connection.
//
// Additive-only / Optional:
// - Enabled ONLY when TRUSTED_V2_ATOMIC=1 (checked at call-site).
// - Keeps legacy behavior intact when flag is off.
func replaceTrustedMembershipsAtomic(ctx context.Context, mac string, replacementGroupIDs []string, kind string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	mac = strings.TrimSpace(mac)
	if mac == "" {
		return errors.New("missing_mac")
	}
	if PingDB == nil {
		return ErrPingDBNotReady
	}

	pingPath := resolvePingDBPath()

	// Keep the same locking model as other trusted writers.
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

	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS ping", pingPath); err != nil {
		return fmt.Errorf("attach_ping_db_failed: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DETACH DATABASE ping") }()

	tx, err := conn.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	current, err := membershipMapInTx(ctx, tx, mac)
	if err != nil {
		return err
	}
	allGroupIDs := mergeMembershipIDsForKind(current, kind, replacementGroupIDs)
	meta, err := buildPingMetaForTrustedV2(ctx, tx, mac, allGroupIDs)
	if err != nil {
		return err
	}

	if err := upsertPingMetaInAttachedDB(tx, meta); err != nil {
		return err
	}
	if err := trusted.ReplaceMembershipsForKindInTx(tx, mac, kind, replacementGroupIDs); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

func membershipMapInTx(ctx context.Context, tx *sql.Tx, mac string) (map[string][]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT lower(kind), group_id
		FROM device_group_memberships
		WHERE lower(mac)=lower(?)
		ORDER BY created_at
	`, mac)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var kind, gid string
		if err := rows.Scan(&kind, &gid); err != nil {
			return nil, err
		}
		kind = normalizeMembershipKindAPI(kind)
		gid = strings.TrimSpace(gid)
		if kind != "" && gid != "" {
			out[kind] = append(out[kind], gid)
		}
	}
	return out, rows.Err()
}

func normalizeMembershipKindAPI(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "roles":
		return "role"
	case "locations", "locationkind", "location_kind":
		return "location"
	case "firmwares":
		return "firmware"
	case "tags":
		return "tag"
	default:
		return strings.ToLower(strings.TrimSpace(kind))
	}
}

func mergeMembershipIDsForKind(current map[string][]string, kind string, replacement []string) []string {
	target := normalizeMembershipKindAPI(kind)
	seen := map[string]bool{}
	out := []string{}
	appendIDs := func(ids []string) {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	for rawKind, ids := range current {
		if normalizeMembershipKindAPI(rawKind) == target {
			continue
		}
		appendIDs(ids)
	}
	appendIDs(replacement)
	return out
}
