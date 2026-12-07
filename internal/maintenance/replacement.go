package maintenance

import (
	"errors"
	"time"
)

// Known inventory/capture conflicts only. This cannot prove network-wide uniqueness.
func CheckReplacementConflicts(q inventoryQuery, operation, value, selectedMAC, selectedIP, ownJob string) error {
	addresses, err := ReplacementAddresses(operation, value)
	if err != nil {
		return err
	}
	for _, address := range addresses {
		var n int
		err = q.QueryRow(`SELECT COUNT(*) FROM trusted_devices WHERE lower(replace(mac,'-',':'))=? AND lower(replace(mac,'-',':'))<>?`, address, selectedMAC).Scan(&n)
		if err != nil {
			return err
		}
		if n > 0 {
			return errors.New("new MAC range conflicts with another Managed record: " + address)
		}
		err = q.QueryRow(`SELECT COUNT(*) FROM maintenance_observations WHERE lower(replace(mac,'-',':'))=? AND ip<>'' AND ip<>? AND last_seen>=?`, address, selectedIP, time.Now().Add(-7*24*time.Hour).UTC().Format(time.RFC3339Nano)).Scan(&n)
		if err != nil {
			return err
		}
		if n > 0 {
			return errors.New("new MAC range was observed at another IP: " + address)
		}
		err = q.QueryRow(`SELECT COUNT(*) FROM device_action_reservations WHERE mac=? AND expires_at>? AND NOT(owner_type='maintenance' AND owner_id=?)`, address, time.Now().UTC().Format(time.RFC3339), ownJob).Scan(&n)
		if err != nil {
			return err
		}
		if n > 0 {
			return errors.New("new MAC range is reserved by another action: " + address)
		}
	}
	return nil
}
