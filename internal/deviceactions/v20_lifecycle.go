package deviceactions

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	BatchCompletedWithErrors = "completed_with_errors"
	BatchBlocked             = "blocked"
	BatchCancelRequested     = "cancel_requested"
)

type Reservation struct {
	MAC        string `json:"mac"`
	Action     string `json:"action"`
	OwnerType  string `json:"owner_type"`
	OwnerID    string `json:"owner_id"`
	ReservedAt string `json:"reserved_at"`
	ExpiresAt  string `json:"expires_at"`
}

func cleanupExpiredReservationsTx(tx *sql.Tx, now string) error {
	_, err := tx.Exec(`DELETE FROM device_action_reservations WHERE expires_at <= ? AND NOT (owner_type='batch' AND EXISTS(SELECT 1 FROM device_action_batches b WHERE b.id=owner_id AND b.state IN ('pending','running','cancel_requested')))`, now)
	return err
}

// ReservePlan atomically reserves the entire set. Either every device is reserved
// for the owner or none are. This is the cross-path overlap guard used by manual,
// auto and single actions.
func ReservePlan(db *sql.DB, ownerType, ownerID, action string, macs []string, ttl time.Duration) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	if strings.TrimSpace(ownerID) == "" {
		return errors.New("reservation owner required")
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	nowT := time.Now().UTC()
	now := nowT.Format(time.RFC3339)
	exp := nowT.Add(ttl).Format(time.RFC3339)
	uniq := map[string]bool{}
	normalized := make([]string, 0, len(macs))
	for _, raw := range macs {
		m := CanonicalMAC(raw)
		if m != "" && !uniq[m] {
			uniq[m] = true
			normalized = append(normalized, m)
		}
	}
	if len(normalized) == 0 {
		return errors.New("no devices to reserve")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = cleanupExpiredReservationsTx(tx, now); err != nil {
		return err
	}
	var supportTable int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='maintenance_jobs'`).Scan(&supportTable); err != nil {
		return err
	}
	for _, m := range normalized {
		if supportTable > 0 {
			var active int
			if err = tx.QueryRow(`SELECT COUNT(*) FROM maintenance_jobs WHERE mac=? AND state IN ('queued','running','writing') AND id<>?`, m, ownerID).Scan(&active); err != nil {
				return err
			}
			if active > 0 {
				return fmt.Errorf("device %s has an active maintenance job", m)
			}
		}
		var ot, oid string
		e := tx.QueryRow(`SELECT owner_type,owner_id FROM device_action_reservations WHERE mac=?`, m).Scan(&ot, &oid)
		if e == nil && (oid != ownerID || ot != ownerType) {
			return fmt.Errorf("device %s already reserved by %s:%s", m, ot, oid)
		}
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
	}
	for _, m := range normalized {
		if _, err = tx.Exec(`INSERT INTO device_action_reservations(mac,action,owner_type,owner_id,reserved_at,expires_at)
            VALUES(?,?,?,?,?,?) ON CONFLICT(mac) DO UPDATE SET action=excluded.action,owner_type=excluded.owner_type,owner_id=excluded.owner_id,reserved_at=excluded.reserved_at,expires_at=excluded.expires_at`, m, normalizeAction(action), ownerType, ownerID, now, exp); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ReservationForMAC(db *sql.DB, mac string) (Reservation, error) {
	var r Reservation
	if db == nil {
		return r, errors.New("trusted DB not initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = db.Exec(`DELETE FROM device_action_reservations WHERE expires_at <= ? AND NOT (owner_type='batch' AND EXISTS(SELECT 1 FROM device_action_batches b WHERE b.id=owner_id AND b.state IN ('pending','running','cancel_requested')))`, now)
	err := db.QueryRow(`SELECT mac,action,owner_type,owner_id,reserved_at,expires_at FROM device_action_reservations WHERE mac=?`, CanonicalMAC(mac)).Scan(&r.MAC, &r.Action, &r.OwnerType, &r.OwnerID, &r.ReservedAt, &r.ExpiresAt)
	return r, err
}

func ReleaseReservations(db *sql.DB, ownerID string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`DELETE FROM device_action_reservations WHERE owner_id=?`, strings.TrimSpace(ownerID))
	return err
}

func RequestBatchCancel(db *sql.DB, id string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	res, err := db.Exec(`UPDATE device_action_batches SET cancel_requested=1,state=CASE WHEN state IN ('pending','running') THEN ? ELSE state END,detail=CASE WHEN detail='' THEN 'Cancel requested; current device will finish safely' ELSE detail END WHERE id=? AND state IN ('pending','running',?)`, BatchCancelRequested, id, BatchCancelRequested)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("batch is not cancellable")
	}
	return nil
}

func BatchCancelIsRequested(db *sql.DB, id string) (bool, error) {
	var v int
	err := db.QueryRow(`SELECT cancel_requested FROM device_action_batches WHERE id=?`, id).Scan(&v)
	return v != 0, err
}

func ReconcileInterruptedSingles(db *sql.DB) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`UPDATE device_action_history SET status='interrupted',verification='backend_restart',completed_at=?,detail=CASE WHEN COALESCE(detail,'')='' THEN 'Core-X restarted while single action was active' ELSE detail || '; Core-X restarted while action was active' END WHERE COALESCE(batch_id,'')='' AND status IN ('sending','waiting_down','waiting_up','running')`, now)
	if err != nil {
		return err
	}
	_, _ = db.Exec(`DELETE FROM device_action_reservations WHERE owner_type='single'`)
	return nil
}

func MarkRunningBatchesInterruptedV20(db *sql.DB) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE device_action_batch_items SET state='interrupted',completed_at=?,detail=CASE WHEN detail='' THEN 'Core-X restarted while this item was active' ELSE detail END WHERE state IN ('running','sending','waiting_down','waiting_up')`, now); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE device_action_batch_items SET state='skipped',completed_at=?,detail=CASE WHEN detail='' THEN 'Not executed because Core-X restarted during the batch' ELSE detail END WHERE state='pending' AND batch_id IN (SELECT id FROM device_action_batches WHERE state IN ('pending','running','cancel_requested'))`, now); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE device_action_batches SET state='interrupted',finished_at=?,detail=CASE WHEN detail='' THEN 'Core-X restarted while batch was active' ELSE detail END WHERE state IN ('pending','running','cancel_requested')`, now); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM device_action_reservations WHERE owner_type='batch'`); err != nil {
		return err
	}
	return tx.Commit()
}

func AggregateBatchState(db *sql.DB, id string) (string, int, int, int, error) {
	if db == nil {
		return "", 0, 0, 0, errors.New("trusted DB not initialized")
	}
	rows, err := db.Query(`SELECT state,COUNT(*) FROM device_action_batch_items WHERE batch_id=? GROUP BY state`, id)
	if err != nil {
		return "", 0, 0, 0, err
	}
	defer rows.Close()
	success, errs, blocked := 0, 0, 0
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return "", 0, 0, 0, err
		}
		switch st {
		case string(JobVerified), string(JobAlreadyRebooted):
			success += n
		case "blocked_by_parent", "blocked_by_ancestor", "configuration_changed", "not_ready", "scope_changed", "skipped_offline", "skipped_probe_unavailable", "skipped", string(JobAcceptedUnverified):
			blocked += n
		case string(JobFailed), string(JobNoRecovery), "interrupted":
			errs += n
		}
	}
	if err := rows.Err(); err != nil {
		return "", 0, 0, 0, err
	}
	state := BatchDone
	if blocked > 0 && success == 0 && errs == 0 {
		state = BatchBlocked
	} else if errs > 0 || blocked > 0 {
		state = BatchCompletedWithErrors
	}
	return state, success, errs, blocked, nil
}

func RecentNonTerminalSingle(db *sql.DB, mac string, within time.Duration) (bool, error) {
	if db == nil {
		return false, errors.New("trusted DB not initialized")
	}
	if within <= 0 {
		within = 5 * time.Minute
	}
	cutoff := time.Now().UTC().Add(-within).Format(time.RFC3339)
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM device_action_history WHERE lower(replace(mac,'-',':'))=? AND COALESCE(batch_id,'')='' AND requested_at>=? AND status IN ('sending','waiting_down','waiting_up','interrupted')`, CanonicalMAC(mac), cutoff).Scan(&n)
	return n > 0, err
}

func RenewBatchReservations(db *sql.DB, owner string) error {
	res, err := db.Exec(`UPDATE device_action_reservations SET expires_at=? WHERE owner_type='batch' AND owner_id=?`, time.Now().UTC().Add(12*time.Hour).Format(time.RFC3339), owner)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("batch reservation missing")
	}
	return nil
}
