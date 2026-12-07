package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"discoverypro/internal/trusted"
)

// removeTrustedDeviceCascade deletes one explicitly Managed device and all
// operational state that has no meaning once that device is removed. Historical
// incidents/audit entries are intentionally preserved.
func removeTrustedDeviceCascade(ctx context.Context, mac string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	mac = strings.TrimSpace(mac)
	if mac == "" {
		return errors.New("missing_mac")
	}
	if trusted.DB() == nil {
		return errors.New("trusted_db_not_initialized")
	}

	// When ping.db is unavailable, the trusted DB trigger still performs the
	// same-database cleanup and removal remains possible.
	if PingDB == nil || PingDB.SQL == nil {
		return trusted.Remove(mac)
	}

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	conn, err := trusted.DB().Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS ping", resolvePingDBPath()); err != nil {
		return fmt.Errorf("attach_ping_db_failed: %w", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, "DETACH DATABASE ping") }()

	tx, err := conn.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Explicitly remove same-DB references as well as relying on the trigger so
	// the operation is self-documenting and safe on older DB files.
	type cleanupQuery struct {
		sql  string
		args []any
	}
	queries := []cleanupQuery{
		{`DELETE FROM device_action_credential_overrides WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM device_action_ssh_host_keys WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM device_action_https_cert_keys WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM device_reconcile_queue WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM traffic_alert_state WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM traffic_samples WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM traffic_interface_configs WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM traffic_device_profiles WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM device_group_memberships WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM topology_device_geo WHERE lower(mac)=lower(?)`, []any{mac}},
		{`DELETE FROM device_topology_links WHERE lower(upstream_device_mac)=lower(?) OR lower(downstream_device_mac)=lower(?)`, []any{mac, mac}},
		{`UPDATE topology_links SET upstream_device_mac=NULL WHERE lower(COALESCE(upstream_device_mac,''))=lower(?)`, []any{mac}},
		{`UPDATE topology_links SET downstream_device_mac=NULL WHERE lower(COALESCE(downstream_device_mac,''))=lower(?)`, []any{mac}},
		{`DELETE FROM ping.ping_samples WHERE lower(device_id)=lower(?)`, []any{mac}},
		{`DELETE FROM ping.health_snapshots WHERE lower(device_id)=lower(?)`, []any{mac}},
		{`DELETE FROM ping.device_health WHERE lower(device_id)=lower(?)`, []any{mac}},
		{`DELETE FROM ping.device_ping_meta WHERE lower(device_id)=lower(?)`, []any{mac}},
		{`DELETE FROM ping.alert_mutes WHERE lower(mac)=lower(?)`, []any{mac}},
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.Exec(`DELETE FROM device_action_reservations WHERE lower(mac)=lower(?) AND expires_at<=?`, mac, now); err != nil {
		return err
	}
	var activeReservations int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM device_action_reservations WHERE lower(mac)=lower(?) AND expires_at>?`, mac, now).Scan(&activeReservations); err != nil {
		return err
	}
	if activeReservations != 0 {
		return trusted.ErrDeviceActionInProgress
	}
	for _, q := range queries {
		if _, execErr := tx.Exec(q.sql, q.args...); execErr != nil {
			return execErr
		}
	}

	if _, err := tx.Exec(`DELETE FROM trusted_devices WHERE lower(mac)=lower(?)`, mac); err != nil {
		return err
	}
	return tx.Commit()
}
