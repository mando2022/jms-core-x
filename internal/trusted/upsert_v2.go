package trusted

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// UpsertDeviceWithMembershipsV2 performs an atomic upsert into trusted_devices
// and replaces memberships per kind inside ONE sqlite transaction.
//
// IMPORTANT:
// - This function does NOT change legacy behavior; it's used by the new /api/trusted/upsert_v2 endpoint.
// - Callers should validate mandatory memberships before calling.
func UpsertDeviceWithMembershipsV2(dev DeviceInfo, memberships map[string][]string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if err := ensureTrustedDB(); err != nil {
		return err
	}
	if dev.MAC == "" {
		return errors.New("missing_mac")
	}
	if !IsValidMAC(dev.MAC) {
		return errors.New("invalid_mac")
	}
	if strings.TrimSpace(dev.IPv4) == "" {
		return errors.New("missing_ipv4")
	}
	if !IsValidIPv4(dev.IPv4) {
		return errors.New("invalid_ipv4")
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	first := strings.TrimSpace(dev.FirstSeen)
	if first == "" {
		first = now
	}
	last := strings.TrimSpace(dev.LastSeen)
	if last == "" {
		last = now
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	validatedMemberships, err := validateMembershipsTx(tx, memberships)
	if err != nil {
		return err
	}

	storedMAC, err := upsertDeviceTx(tx, dev, first, last)
	if err != nil {
		return err
	}

	for kind, ids := range validatedMemberships {
		if err := replaceMembershipsForKindTx(tx, storedMAC, kind, ids); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

func validateMembershipsTx(tx *sql.Tx, memberships map[string][]string) (map[string][]string, error) {
	allowed := map[string]bool{"role": true, "firmware": true, "location": true, "tag": true}
	canonical := make(map[string][]string, len(memberships))
	groupOwner := map[string]string{}

	for rawKind, ids := range memberships {
		kind := normalizeMembershipKind(rawKind)
		if kind == "" {
			continue
		}
		if !allowed[kind] {
			return nil, fmt.Errorf("unsupported_membership_kind:%s", kind)
		}
		uniq := uniqueStrings(ids)
		if (kind == "role" || kind == "firmware" || kind == "location") && len(uniq) > 1 {
			return nil, fmt.Errorf("multiple_%s_groups_not_allowed", kind)
		}
		for _, gid := range uniq {
			if prev, ok := groupOwner[gid]; ok && prev != kind {
				return nil, fmt.Errorf("group_id_used_across_kinds:%s:%s:%s", gid, prev, kind)
			}
			groupOwner[gid] = kind

			var groupType string
			if err := tx.QueryRow(`SELECT group_type FROM groups WHERE id=?`, gid).Scan(&groupType); err != nil {
				if err == sql.ErrNoRows {
					return nil, fmt.Errorf("group_not_found:%s", gid)
				}
				return nil, err
			}
			if normalizeMembershipKind(groupType) != kind {
				return nil, fmt.Errorf("group_kind_mismatch:%s:%s:%s", gid, kind, groupType)
			}
		}
		canonical[kind] = uniq
	}
	return canonical, nil
}

// An INSERT ... ON CONFLICT(mac) is not safe here: SQLite runs the BEFORE INSERT
// IPv4 guard before resolving the MAC conflict, so editing a device with its
// unchanged IP fails against its own row. Resolve the identity inside the same
// transaction and UPDATE existing rows; keep the DB guards for true IP conflicts.
// Return the stored spelling of the MAC so membership rows stay on that identity.
func upsertDeviceTx(tx *sql.Tx, dev DeviceInfo, firstSeen, lastSeen string) (string, error) {
	var matches int
	var existingMAC sql.NullString
	if err := tx.QueryRow(`SELECT COUNT(*), MIN(mac) FROM trusted_devices WHERE lower(mac)=lower(?)`, dev.MAC).Scan(&matches, &existingMAC); err != nil {
		return "", err
	}
	if matches > 1 {
		return "", errors.New("ambiguous_managed_mac")
	}
	if matches == 1 {
		_, err := tx.Exec(`UPDATE trusted_devices
			SET ipv4=?, name=?, dtype=?, comment=?, last_seen=?, group_name=?
			WHERE mac=?`, dev.IPv4, dev.Name, dev.DType, dev.Comment, lastSeen, dev.GroupName, existingMAC.String)
		return existingMAC.String, err
	}
	_, err := tx.Exec(`INSERT INTO trusted_devices
		(mac, ipv4, name, dtype, comment, first_seen, last_seen, group_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, dev.MAC, dev.IPv4, dev.Name, dev.DType, dev.Comment, firstSeen, lastSeen, dev.GroupName)
	return dev.MAC, err
}

func normalizeMembershipKind(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "roles":
		return "role"
	case "firmwares":
		return "firmware"
	case "locations", "locationkind", "location_kind":
		return "location"
	default:
		return k
	}
}

func membershipKindVariants(kind string) []string {
	k := normalizeMembershipKind(kind)
	variants := []string{k}
	switch k {
	case "role":
		variants = append(variants, "roles")
	case "firmware":
		variants = append(variants, "firmwares")
	case "location":
		variants = append(variants, "locations", "locationkind", "location_kind")
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(variants))
	for _, v := range variants {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// uniqueStrings returns a de-duplicated list while preserving the original order.
// It also trims whitespace and drops empty entries.
func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func replaceMembershipsForKindTx(tx *sql.Tx, mac, kind string, groupIDs []string) error {
	kind = normalizeMembershipKind(kind)
	if kind == "" {
		return nil
	}

	// Defensive: groupIDs may contain duplicates (especially in bulk updates or
	// when UI selections are merged). device_group_memberships enforces
	// UNIQUE(mac, group_id) (kind is NOT part of the key), so duplicates would
	// fail the transaction.
	groupIDs = uniqueStrings(groupIDs)

	// Delete both the normalized kind and any legacy variants to prevent duplicates.
	variants := membershipKindVariants(kind)
	ph := make([]string, 0, len(variants))
	args := make([]any, 0, 1+len(variants))
	args = append(args, mac)
	for _, v := range variants {
		ph = append(ph, "?")
		args = append(args, v)
	}
	delQ := fmt.Sprintf("DELETE FROM device_group_memberships WHERE mac = ? AND kind IN (%s)", strings.Join(ph, ","))
	if _, err := tx.Exec(delQ, args...); err != nil {
		return err
	}

	// Insert new memberships for the normalized kind only.
	for _, gid := range groupIDs {
		gid = strings.TrimSpace(gid)
		if gid == "" {
			continue
		}
		// Extra defensive step: because UNIQUE(mac, group_id) ignores kind, a stale
		// row for the same mac+group_id (from a previous bug / legacy writer) can
		// still exist under a different kind. Remove it to avoid UNIQUE constraint
		// failures.
		if _, err := tx.Exec(
			"DELETE FROM device_group_memberships WHERE mac = ? AND group_id = ?",
			mac,
			gid,
		); err != nil {
			return err
		}

		// device_group_memberships.created_at is NOT NULL.
		// Keep timestamps consistent with other membership writers (RFC3339).
		if _, err := tx.Exec(
			"INSERT OR IGNORE INTO device_group_memberships(mac, group_id, kind, created_at) VALUES(?, ?, ?, ?)",
			mac,
			gid,
			kind,
			time.Now().Format(time.RFC3339),
		); err != nil {
			return err
		}
	}

	return nil
}
