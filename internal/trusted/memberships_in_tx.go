package trusted

import (
	"database/sql"
	"errors"
	"strings"
)

// ReplaceMembershipsForKindInTx replaces memberships for a single kind within an existing transaction.
//
// Additive-only:
// - Does NOT alter legacy behavior.
// - Used by atomic flows that need to update ping.db and trusted.db together.
func ReplaceMembershipsForKindInTx(tx *sql.Tx, mac, kind string, groupIDs []string) error {
	if tx == nil {
		return errors.New("missing_tx")
	}
	mac = strings.TrimSpace(mac)
	if mac == "" {
		return errors.New("missing_mac")
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return errors.New("missing_kind")
	}
	return replaceMembershipsForKindTx(tx, mac, kind, groupIDs)
}
