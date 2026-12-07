package trusted

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// UpsertDeviceWithMembershipsV2InTx performs the same work as UpsertDeviceWithMembershipsV2,
// but reuses an existing sqlite transaction.
//
// Additive-only:
// - Does NOT change any existing callers.
// - Intended for optional atomic cross-DB flows (trusted.db + ping.db attach).
func UpsertDeviceWithMembershipsV2InTx(tx *sql.Tx, dev DeviceInfo, memberships map[string][]string) error {
	if tx == nil {
		return errors.New("missing_tx")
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

	storedMAC, err := upsertDeviceTx(tx, dev, first, last)
	if err != nil {
		return err
	}
	for kind, ids := range memberships {
		kind = strings.ToLower(strings.TrimSpace(kind))
		if kind == "" {
			continue
		}
		if err := replaceMembershipsForKindTx(tx, storedMAC, kind, ids); err != nil {
			return err
		}
	}
	return nil
}
