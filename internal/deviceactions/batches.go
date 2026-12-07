package deviceactions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const (
	BatchPending     = "pending"
	BatchRunning     = "running"
	BatchDone        = "done"
	BatchInterrupted = "interrupted"
	BatchCancelled   = "cancelled"
)

type ActionBatch struct {
	ID              string            `json:"id"`
	Action          string            `json:"action"`
	Source          string            `json:"source"`
	RequestedBy     string            `json:"requested_by"`
	RequestedAt     string            `json:"requested_at"`
	StartedAt       string            `json:"started_at,omitempty"`
	FinishedAt      string            `json:"finished_at,omitempty"`
	State           string            `json:"state"`
	OrderMode       string            `json:"order_mode"`
	TotalItems      int               `json:"total_items"`
	CurrentIndex    int               `json:"current_index"`
	Options         map[string]any    `json:"options,omitempty"`
	Detail          string            `json:"detail,omitempty"`
	CancelRequested bool              `json:"cancel_requested,omitempty"`
	SuccessCount    int               `json:"success_count,omitempty"`
	ErrorCount      int               `json:"error_count,omitempty"`
	BlockedCount    int               `json:"blocked_count,omitempty"`
	PlanHash        string            `json:"plan_hash,omitempty"`
	Items           []ActionBatchItem `json:"items,omitempty"`
}

type ActionBatchItem struct {
	ID          string         `json:"id"`
	BatchID     string         `json:"batch_id"`
	Position    int            `json:"position"`
	MAC         string         `json:"mac"`
	State       string         `json:"state"`
	Ready       bool           `json:"ready"`
	Preflight   map[string]any `json:"preflight,omitempty"`
	JobID       string         `json:"job_id,omitempty"`
	StartedAt   string         `json:"started_at,omitempty"`
	CompletedAt string         `json:"completed_at,omitempty"`
	Detail      string         `json:"detail,omitempty"`
}

func createBatchTx(tx *sql.Tx, b ActionBatch, items []ActionBatchItem) error {
	if strings.TrimSpace(b.ID) == "" {
		return errors.New("batch id required")
	}
	if b.Action == "" {
		b.Action = ActionReboot
	}
	if b.Source == "" {
		b.Source = "manual"
	}
	if b.State == "" {
		b.State = BatchPending
	}
	if b.RequestedAt == "" {
		b.RequestedAt = time.Now().UTC().Format(time.RFC3339)
	}
	b.TotalItems = len(items)
	rawOpts, _ := json.Marshal(b.Options)
	_, err := tx.Exec(`INSERT INTO device_action_batches(id,action,source,requested_by,requested_at,started_at,finished_at,state,order_mode,total_items,current_index,options_json,detail,plan_hash,cancel_requested,success_count,error_count,blocked_count)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, b.ID, b.Action, b.Source, b.RequestedBy, b.RequestedAt, b.StartedAt, b.FinishedAt, b.State, b.OrderMode, b.TotalItems, b.CurrentIndex, string(rawOpts), b.Detail, b.PlanHash, boolInt(b.CancelRequested), b.SuccessCount, b.ErrorCount, b.BlockedCount)
	if err != nil {
		return err
	}
	for i := range items {
		it := items[i]
		if it.ID == "" {
			it.ID = NewExternalJobID()
		}
		if it.BatchID == "" {
			it.BatchID = b.ID
		}
		if it.Position == 0 {
			it.Position = i + 1
		}
		rawPre, _ := json.Marshal(it.Preflight)
		_, err = tx.Exec(`INSERT INTO device_action_batch_items(id,batch_id,position,mac,state,ready,preflight_json,job_id,started_at,completed_at,detail)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, it.ID, it.BatchID, it.Position, CanonicalMAC(it.MAC), it.State, boolInt(it.Ready), string(rawPre), it.JobID, it.StartedAt, it.CompletedAt, it.Detail)
		if err != nil {
			return err
		}
	}
	return nil
}

func CreateBatch(db *sql.DB, b ActionBatch, items []ActionBatchItem) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := createBatchTx(tx, b, items); err != nil {
		return err
	}
	return tx.Commit()
}

var ErrAutoOccurrenceClaimed = errors.New("auto occurrence already claimed")

// ClaimAutoOccurrence durably claims a scheduler occurrence before any target
// resolution, preflight, or reservation work begins. The (schedule_key,
// scheduled_for) primary key is the idempotency boundary, so blocked/failed
// attempts are still one-shot for that scheduled minute.
func ClaimAutoOccurrence(db *sql.DB, scheduleKey, scheduledFor string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	scheduleKey = strings.TrimSpace(scheduleKey)
	scheduledFor = strings.TrimSpace(scheduledFor)
	if scheduleKey == "" || scheduledFor == "" {
		return errors.New("auto occurrence key required")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := db.Exec(`INSERT OR IGNORE INTO auto_action_occurrences(schedule_key,scheduled_for,state,batch_id,last_error,created_at,updated_at) VALUES(?,?,?,'','',?,?)`,
		scheduleKey, scheduledFor, "claimed", now, now)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrAutoOccurrenceClaimed
	}
	return nil
}

func AutoOccurrenceExists(db *sql.DB, scheduleKey, scheduledFor string) (bool, error) {
	if db == nil {
		return false, errors.New("trusted DB not initialized")
	}
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM auto_action_occurrences WHERE schedule_key=? AND scheduled_for=?`, strings.TrimSpace(scheduleKey), strings.TrimSpace(scheduledFor)).Scan(&n)
	return n > 0, err
}

// CreateAutoBatchForClaimedOccurrence persists a batch/items for an occurrence
// that was already durably claimed by ClaimAutoOccurrence. This separation is
// what makes empty-scope/preflight/overlap failures idempotent too.
func CreateAutoBatchForClaimedOccurrence(db *sql.DB, scheduleKey, scheduledFor string, b ActionBatch, items []ActionBatchItem) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	scheduleKey = strings.TrimSpace(scheduleKey)
	scheduledFor = strings.TrimSpace(scheduledFor)
	if scheduleKey == "" || scheduledFor == "" {
		return errors.New("auto occurrence key required")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var state, batchID string
	if err := tx.QueryRow(`SELECT state,batch_id FROM auto_action_occurrences WHERE schedule_key=? AND scheduled_for=?`, scheduleKey, scheduledFor).Scan(&state, &batchID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("auto occurrence not claimed")
		}
		return err
	}
	if state != "claimed" || strings.TrimSpace(batchID) != "" {
		return ErrAutoOccurrenceClaimed
	}
	if err := createBatchTx(tx, b, items); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := tx.Exec(`UPDATE auto_action_occurrences SET state='batch_created',batch_id=?,last_error='',updated_at=? WHERE schedule_key=? AND scheduled_for=? AND state='claimed' AND batch_id=''`,
		b.ID, now, scheduleKey, scheduledFor)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrAutoOccurrenceClaimed
	}
	return tx.Commit()
}

// CreateAutoBatchForOccurrence keeps the pre-R6.2 API for compatibility while
// using the new durable early-claim contract internally.
func CreateAutoBatchForOccurrence(db *sql.DB, scheduleKey, scheduledFor string, b ActionBatch, items []ActionBatchItem) error {
	if err := ClaimAutoOccurrence(db, scheduleKey, scheduledFor); err != nil {
		return err
	}
	return CreateAutoBatchForClaimedOccurrence(db, scheduleKey, scheduledFor, b, items)
}

func FinishAutoOccurrence(db *sql.DB, scheduleKey, scheduledFor, state, lastError string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`UPDATE auto_action_occurrences SET state=?,last_error=?,updated_at=? WHERE schedule_key=? AND scheduled_for=?`,
		state, lastError, time.Now().UTC().Format(time.RFC3339), strings.TrimSpace(scheduleKey), strings.TrimSpace(scheduledFor))
	return err
}

func UpdateBatchState(db *sql.DB, id, state string, current int, detail string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	started, finished := "", ""
	if state == BatchRunning {
		started = now
	}
	if state == BatchDone || state == BatchCompletedWithErrors || state == BatchBlocked || state == BatchInterrupted || state == BatchCancelled {
		finished = now
	}
	result, err := db.Exec(`UPDATE device_action_batches SET state=?,current_index=?,detail=?,started_at=CASE WHEN ?<>'' AND started_at='' THEN ? ELSE started_at END,finished_at=CASE WHEN ?<>'' THEN ? ELSE finished_at END WHERE id=?`, state, current, detail, started, started, finished, finished, id)
	if err != nil {
		return err
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func UpdateBatchItem(db *sql.DB, batchID string, position int, state, jobID, detail string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	terminal := strings.HasPrefix(state, "skipped_") || state == "scope_changed" || state == string(JobVerified) || state == string(JobAcceptedUnverified) || state == string(JobNoRecovery) || state == string(JobFailed) || state == string(JobAlreadyRebooted) || state == "skipped" || state == "blocked_by_parent" || state == "blocked_by_ancestor" || state == "configuration_changed" || state == "cancelled" || state == "interrupted"
	started := ""
	if state == "running" || state == string(JobSending) {
		started = now
	}
	completed := ""
	if terminal {
		completed = now
	}
	result, err := db.Exec(`UPDATE device_action_batch_items SET state=?,job_id=?,detail=?,started_at=CASE WHEN ?<>'' AND started_at='' THEN ? ELSE started_at END,completed_at=CASE WHEN ?<>'' THEN ? ELSE completed_at END WHERE batch_id=? AND position=?`, state, jobID, detail, started, started, completed, completed, batchID, position)
	if err != nil {
		return err
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func GetBatch(db *sql.DB, id string) (ActionBatch, error) {
	if db == nil {
		return ActionBatch{}, errors.New("trusted DB not initialized")
	}
	var b ActionBatch
	var opts string
	var cancelRequested int
	err := db.QueryRow(`SELECT id,action,source,requested_by,requested_at,started_at,finished_at,state,order_mode,total_items,current_index,options_json,detail,COALESCE(cancel_requested,0),COALESCE(success_count,0),COALESCE(error_count,0),COALESCE(blocked_count,0),COALESCE(plan_hash,'') FROM device_action_batches WHERE id=?`, id).
		Scan(&b.ID, &b.Action, &b.Source, &b.RequestedBy, &b.RequestedAt, &b.StartedAt, &b.FinishedAt, &b.State, &b.OrderMode, &b.TotalItems, &b.CurrentIndex, &opts, &b.Detail, &cancelRequested, &b.SuccessCount, &b.ErrorCount, &b.BlockedCount, &b.PlanHash)
	b.CancelRequested = cancelRequested != 0
	if err != nil {
		return b, err
	}
	_ = json.Unmarshal([]byte(opts), &b.Options)
	rows, err := db.Query(`SELECT id,batch_id,position,mac,state,ready,preflight_json,job_id,started_at,completed_at,detail FROM device_action_batch_items WHERE batch_id=? ORDER BY position`, id)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var it ActionBatchItem
		var ready int
		var pre string
		if err := rows.Scan(&it.ID, &it.BatchID, &it.Position, &it.MAC, &it.State, &ready, &pre, &it.JobID, &it.StartedAt, &it.CompletedAt, &it.Detail); err != nil {
			return b, err
		}
		it.Ready = ready != 0
		_ = json.Unmarshal([]byte(pre), &it.Preflight)
		b.Items = append(b.Items, it)
	}
	return b, rows.Err()
}

func MarkRunningBatchesInterrupted(db *sql.DB) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE device_action_batch_items
		SET state='interrupted',completed_at=?,detail=CASE WHEN detail='' THEN 'Core-X restarted while this item was active' ELSE detail END
		WHERE state IN ('running','sending','waiting_down','waiting_up')`, now); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE device_action_batches SET state=?,finished_at=?,detail=CASE WHEN detail='' THEN 'Core-X restarted while batch was active' ELSE detail END WHERE state IN (?,?)`, BatchInterrupted, now, BatchPending, BatchRunning); err != nil {
		return err
	}
	return tx.Commit()
}

// ListBatches returns durable action batches newest-first. It intentionally
// returns batch headers only; callers can use GetBatch for the selected batch's
// item detail. This is used after a Core-X restart to surface interrupted work.
func ListBatches(db *sql.DB, limit int) ([]ActionBatch, error) {
	if db == nil {
		return nil, errors.New("trusted DB not initialized")
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	rows, err := db.Query(`SELECT id,action,source,COALESCE(requested_by,''),requested_at,COALESCE(started_at,''),COALESCE(finished_at,''),state,order_mode,total_items,current_index,COALESCE(options_json,'{}'),COALESCE(detail,''),COALESCE(cancel_requested,0),COALESCE(success_count,0),COALESCE(error_count,0),COALESCE(blocked_count,0),COALESCE(plan_hash,'') FROM device_action_batches ORDER BY requested_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ActionBatch, 0, limit)
	for rows.Next() {
		var b ActionBatch
		var opts string
		var cancelRequested int
		if err := rows.Scan(&b.ID, &b.Action, &b.Source, &b.RequestedBy, &b.RequestedAt, &b.StartedAt, &b.FinishedAt, &b.State, &b.OrderMode, &b.TotalItems, &b.CurrentIndex, &opts, &b.Detail, &cancelRequested, &b.SuccessCount, &b.ErrorCount, &b.BlockedCount, &b.PlanHash); err != nil {
			return nil, err
		}
		b.CancelRequested = cancelRequested != 0
		_ = json.Unmarshal([]byte(opts), &b.Options)
		out = append(out, b)
	}
	return out, rows.Err()
}
