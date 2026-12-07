package api

import (
	"database/sql"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/trusted"
)

func enqueueTrustedReconcile(mac, kind, detail string) error {
	db := trusted.DB()
	if db == nil {
		return sql.ErrConnDone
	}
	now := time.Now().UTC()
	next := now.Add(20 * time.Second)
	_, err := db.Exec(`INSERT INTO device_reconcile_queue(mac,kind,last_error,attempts,next_attempt_at,updated_at)
        VALUES(?,?,?,?,?,?) ON CONFLICT(mac) DO UPDATE SET kind=excluded.kind,last_error=excluded.last_error,attempts=device_reconcile_queue.attempts+1,next_attempt_at=excluded.next_attempt_at,updated_at=excluded.updated_at`, mac, kind, detail, 0, next.Format(time.RFC3339), now.Format(time.RFC3339))
	return err
}

func (s *Server) startTrustedReconcileLoop() {
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			s.controlPlane.withRead(s.runTrustedReconcilePass)
		}
	}()
}

func (s *Server) runTrustedReconcilePass() {
	db := trusted.DB()
	if db == nil {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rows, err := db.Query(`SELECT mac,kind,attempts FROM device_reconcile_queue WHERE next_attempt_at<=? ORDER BY updated_at LIMIT 32`, now)
	if err != nil {
		return
	}
	type row struct {
		mac, kind string
		attempts  int
	}
	var pending []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.mac, &r.kind, &r.attempts) == nil {
			pending = append(pending, r)
		}
	}
	rows.Close()
	for _, r := range pending {
		memberships := []string{}
		_, m, err := trusted.GetByMAC(r.mac)
		if err == nil {
			for _, ids := range m {
				memberships = append(memberships, ids...)
			}
		}
		if err == nil {
			err = ApplyTrustedMembershipOrchestration(r.mac, memberships)
		}
		if err == nil {
			_, _ = db.Exec(`DELETE FROM device_reconcile_queue WHERE mac=?`, r.mac)
			_ = audit.Emit(db, audit.Event{EntityType: "trusted_reconcile", EntityID: r.mac, Action: "recovered", Meta: map[string]any{"kind": r.kind, "attempts": r.attempts + 1}})
			continue
		}
		attempts := r.attempts + 1
		delay := time.Duration(20*(1<<minInt(attempts, 6))) * time.Second
		if delay > 30*time.Minute {
			delay = 30 * time.Minute
		}
		_, _ = db.Exec(`UPDATE device_reconcile_queue SET last_error=?,attempts=?,next_attempt_at=?,updated_at=? WHERE mac=?`, err.Error(), attempts, time.Now().UTC().Add(delay).Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339), r.mac)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
