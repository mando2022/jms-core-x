package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"discoverypro/internal/trusted"
)

var notificationOpsBotTokenPattern = regexp.MustCompile(`(?i)bot[0-9]{5,}:[A-Za-z0-9_-]{20,}`)

type notificationQueueDestination struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type notificationQueueRow struct {
	ID            string                         `json:"id"`
	EventID       string                         `json:"-"`
	EventType     string                         `json:"event_type"`
	Channel       string                         `json:"channel"`
	Status        string                         `json:"status"`
	Attempts      int                            `json:"attempts"`
	CreatedAt     string                         `json:"created_at"`
	NextAttemptAt string                         `json:"next_attempt_at"`
	DeliveredAt   string                         `json:"delivered_at"`
	LastError     string                         `json:"last_error"`
	Retryable     bool                           `json:"retryable"`
	CanDeadLetter bool                           `json:"can_dead_letter"`
	Destinations  []notificationQueueDestination `json:"destinations"`
}

func notificationOpsSafeError(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = notificationOpsBotTokenPattern.ReplaceAllString(raw, "bot[REDACTED]")
	return truncateValidUTF8(raw, 1000)
}

func notificationLogicalStatus(dbStatus string, attempts int) string {
	status := strings.ToLower(strings.TrimSpace(dbStatus))
	if status == "pending" && attempts > 0 {
		return "retrying"
	}
	return status
}

func uniqueNotificationChats(chats []string) []string {
	out := make([]string, 0, len(chats))
	seen := map[string]bool{}
	for _, rawID := range chats {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func notificationTelegramDeliveredChats(db *sql.DB, eventID string) ([]string, error) {
	prefix := "tg:" + strings.TrimSpace(eventID) + ":"
	// The primary-key range finds only receipts for this event. A substr()
	// predicate forced a scan of all historical receipts for every queue row.
	end := strings.TrimSuffix(prefix, ":") + ";"
	rows, err := db.Query(`SELECT delivery_key FROM notification_delivery_log
		WHERE delivery_key>=? AND delivery_key<? AND channel='telegram' ORDER BY created_at, delivery_key`, prefix, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		id := strings.TrimSpace(strings.TrimPrefix(key, prefix))
		if id != "" {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func notificationTelegramDestinationStatuses(db *sql.DB, eventID, dbStatus string, attempts int, configured []string) ([]notificationQueueDestination, error) {
	deliveredList, err := notificationTelegramDeliveredChats(db, eventID)
	if err != nil {
		return nil, err
	}
	delivered := map[string]bool{}
	for _, id := range deliveredList {
		delivered[id] = true
	}

	ids := make([]string, 0, len(configured)+len(deliveredList))
	seen := map[string]bool{}
	for _, id := range configured {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	extra := []string{}
	for _, id := range deliveredList {
		if !seen[id] {
			seen[id] = true
			extra = append(extra, id)
		}
	}
	sort.Strings(extra)
	ids = append(ids, extra...)

	logical := notificationLogicalStatus(dbStatus, attempts)
	out := make([]notificationQueueDestination, 0, len(ids))
	for _, id := range ids {
		state := logical
		if delivered[id] {
			state = "sent"
		} else if logical == "sent" {
			// A Telegram delivery marked sent has no remaining work. A configured
			// chat without a receipt was not part of the successful receipt set
			// (for example it may have been added after delivery completed).
			state = "no_receipt"
		}
		out = append(out, notificationQueueDestination{ID: id, Status: state})
	}
	return out, nil
}

func notificationQueuePage(db *sql.DB, channel, status string, limit, offset int) ([]notificationQueueRow, int, error) {
	where := " WHERE 1=1"
	args := []any{}
	if channel != "" {
		where += " AND d.channel=?"
		args = append(args, channel)
	}
	switch status {
	case "retrying":
		where += " AND d.status='pending' AND d.attempts>0"
	case "pending":
		where += " AND d.status='pending' AND d.attempts=0"
	case "", "sending", "sent", "failed":
		if status != "" {
			where += " AND d.status=?"
			args = append(args, status)
		}
	default:
		return nil, 0, sql.ErrNoRows
	}

	var total int
	if err := db.QueryRow(`SELECT COUNT(1) FROM notification_deliveries d`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.Query(`SELECT d.id, d.event_id, e.event_type, d.channel, d.status, d.attempts, d.created_at,
		d.next_attempt_at, COALESCE(d.delivered_at,''), COALESCE(d.last_error,''),
		CASE WHEN d.channel='telegram' THEN e.payload_json ELSE '' END,
		CASE WHEN (d.status='failed') OR (d.status='pending' AND d.attempts>0 AND datetime(d.next_attempt_at)>datetime('now')) THEN 1 ELSE 0 END,
		CASE WHEN d.status='pending' AND d.attempts>0 THEN 1 ELSE 0 END
		FROM notification_deliveries d JOIN notification_events e ON e.id=d.event_id`+where+
		` ORDER BY datetime(d.created_at) DESC, d.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]notificationQueueRow, 0)
	plans := make(map[string][]string)
	for rows.Next() {
		var item notificationQueueRow
		var retryable, canDeadLetter int
		var dbStatus, rawPlan string
		if err := rows.Scan(&item.ID, &item.EventID, &item.EventType, &item.Channel, &dbStatus, &item.Attempts,
			&item.CreatedAt, &item.NextAttemptAt, &item.DeliveredAt, &item.LastError, &rawPlan, &retryable, &canDeadLetter); err != nil {
			return nil, 0, err
		}
		item.Status = notificationLogicalStatus(dbStatus, item.Attempts)
		item.LastError = notificationOpsSafeError(item.LastError)
		item.Retryable = retryable != 0
		item.CanDeadLetter = canDeadLetter != 0
		item.Destinations = []notificationQueueDestination{}
		if rawPlan != "" {
			var payload notificationQueuedPayload
			if json.Unmarshal([]byte(rawPlan), &payload) == nil && payload.Telegram != nil {
				plans[item.EventID] = payload.Telegram.Chats
			}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// Close the outer cursor before querying destination receipts. A single
	// connection pool (as used by our SQLite tests) otherwise blocks forever.
	if err := rows.Close(); err != nil {
		return nil, 0, err
	}
	for i := range items {
		if items[i].Channel != "telegram" {
			continue
		}
		dbStatus := items[i].Status
		if dbStatus == "retrying" {
			dbStatus = "pending"
		}
		dests, err := notificationTelegramDestinationStatuses(db, items[i].EventID, dbStatus, items[i].Attempts, plans[items[i].EventID])
		if err != nil {
			return nil, 0, err
		}
		items[i].Destinations = dests
	}
	return items, total, nil
}

func (s *Server) handleNotificationsDeliveryQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	channel, status := r.URL.Query().Get("channel"), r.URL.Query().Get("status")
	if channel != "" && channel != "inapp" && channel != "telegram" ||
		status != "" && status != "pending" && status != "sending" && status != "sent" && status != "retrying" && status != "failed" {
		http.Error(w, "invalid filter", http.StatusBadRequest)
		return
	}
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if r.URL.Query().Get("limit") == "" {
		limit = 25
		err = nil
	}
	if err != nil || limit < 1 || limit > 100 {
		http.Error(w, "invalid limit", http.StatusBadRequest)
		return
	}
	offset, err := strconv.Atoi(r.URL.Query().Get("offset"))
	if r.URL.Query().Get("offset") == "" {
		offset = 0
		err = nil
	}
	if err != nil || offset < 0 || offset > 1000000 {
		http.Error(w, "invalid offset", http.StatusBadRequest)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}
	items, total, err := notificationQueuePage(db, channel, status, limit, offset)
	if err != nil {
		http.Error(w, "queue unavailable", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total, "limit": limit, "offset": offset, "has_more": offset+len(items) < total})
}

func notificationRefreshEventOperationalStatusTx(tx *sql.Tx, eventID, stamp string) error {
	var active, failed int
	if err := tx.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN status IN ('pending','sending') THEN 1 ELSE 0 END),0),
			COALESCE(SUM(CASE WHEN status='failed' THEN 1 ELSE 0 END),0)
		FROM notification_deliveries WHERE event_id=?
	`, eventID).Scan(&active, &failed); err != nil {
		return err
	}
	status := "sent"
	if active > 0 {
		status = "pending"
	} else if failed > 0 {
		status = "failed"
	}
	_, err := tx.Exec(`UPDATE notification_events SET status=?, updated_at=? WHERE id=?`, status, stamp, eventID)
	return err
}

// Retry accelerates a scheduled retry or requeues an explicitly dead-lettered
// delivery. Sent and in-flight rows are never reset, preventing accidental
// duplicate sends to destinations that already completed.
func notificationRetryDelivery(db *sql.DB, id string, now time.Time) (bool, error) {
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	stamp := now.UTC().Format(time.RFC3339)
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var eventID string
	var eligible int
	if err := tx.QueryRow(`
		SELECT event_id, CASE
			WHEN status='failed' THEN 1
			WHEN status='pending' AND attempts>0 AND datetime(next_attempt_at)>datetime(?) THEN 1
			ELSE 0 END
		FROM notification_deliveries WHERE id=?
	`, stamp, id).Scan(&eventID, &eligible); err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	if eligible != 1 {
		return false, nil
	}
	res, err := tx.Exec(`UPDATE notification_deliveries SET status='pending', next_attempt_at=?, updated_at=? WHERE id=? AND status IN ('pending','failed')`, stamp, stamp, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	if err := notificationRefreshEventOperationalStatusTx(tx, eventID, stamp); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// Dead-lettering is an explicit operator action rather than an arbitrary
// automatic max-attempt policy. It stops an already-failed/retrying pending
// delivery from being claimed by the worker while preserving attempts/error
// history. The row can later be requeued with Retry now.
func notificationDeadLetterDelivery(db *sql.DB, id string, now time.Time) (bool, error) {
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	stamp := now.UTC().Format(time.RFC3339)
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var eventID string
	res, err := tx.Exec(`UPDATE notification_deliveries SET status='failed', updated_at=? WHERE id=? AND status='pending' AND attempts>0`, stamp, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	if err := tx.QueryRow(`SELECT event_id FROM notification_deliveries WHERE id=?`, id).Scan(&eventID); err != nil {
		return false, err
	}
	if err := notificationRefreshEventOperationalStatusTx(tx, eventID, stamp); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func decodeNotificationDeliveryID(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var req struct {
		ID string `json:"id"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || len(strings.TrimSpace(req.ID)) == 0 || len(req.ID) > 100 {
		http.Error(w, "invalid delivery id", http.StatusBadRequest)
		return "", false
	}
	if dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return "", false
	}
	return strings.TrimSpace(req.ID), true
}

func (s *Server) handleNotificationsDeliveryRetry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, ok := decodeNotificationDeliveryID(w, r)
	if !ok {
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}
	queued, err := notificationRetryDelivery(db, id, time.Now())
	if err != nil {
		http.Error(w, "queue unavailable", http.StatusInternalServerError)
		return
	}
	if !queued {
		http.Error(w, "delivery is not eligible for manual retry", http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": true})
}

func (s *Server) handleNotificationsDeliveryDeadLetter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, ok := decodeNotificationDeliveryID(w, r)
	if !ok {
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}
	moved, err := notificationDeadLetterDelivery(db, id, time.Now())
	if err != nil {
		http.Error(w, "queue unavailable", http.StatusInternalServerError)
		return
	}
	if !moved {
		http.Error(w, "delivery is not eligible for dead-letter", http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"failed": true})
}
