package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"discoverypro/internal/trusted"
)

type notificationSetting struct {
	ID           string `json:"id"`
	Enabled      bool   `json:"enabled"`
	Channel      string `json:"channel"`        // "inapp" (v1)
	EventType    string `json:"event_type"`     // e.g., "incident_created"
	ScopeType    string `json:"scope_type"`     // "all" | "location" | "role" (v1 foundation)
	ScopeGroupID string `json:"scope_group_id"` // optional
	CreatedAt    string `json:"created_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
}

type notificationInboxItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Severity  string `json:"severity"`
	CreatedAt string `json:"created_at"`
	ReadAt    string `json:"read_at,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleNotificationsSettings(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}

	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodGet:
		rows, err := db.Query(`
			SELECT id, enabled, channel, event_type, scope_type, COALESCE(scope_group_id,''),
			       COALESCE(created_at,''), COALESCE(updated_at,'')
			FROM notification_settings
			ORDER BY channel, event_type, scope_type
		`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()

		out := []notificationSetting{}
		for rows.Next() {
			var it notificationSetting
			var enabledInt int
			if err := rows.Scan(&it.ID, &enabledInt, &it.Channel, &it.EventType, &it.ScopeType, &it.ScopeGroupID, &it.CreatedAt, &it.UpdatedAt); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			it.Enabled = enabledInt != 0
			out = append(out, it)
		}
		if err := rows.Err(); err != nil {
			http.Error(w, "notification settings unavailable", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": out})
		return

	case http.MethodPut:
		body, _ := ioReadAllLimit(r, 1<<20)
		var req struct {
			Items []notificationSetting `json:"items"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}

		// Replace-all semantics (simple foundation).
		trusted.DbMu.Lock()
		defer trusted.DbMu.Unlock()

		tx, err := db.Begin()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer func() { _ = tx.Rollback() }()

		if _, err := tx.Exec(`DELETE FROM notification_settings`); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		now := time.Now().UTC().Format(time.RFC3339)
		stmt, err := tx.Prepare(`
			INSERT INTO notification_settings (id, enabled, channel, event_type, scope_type, scope_group_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer stmt.Close()

		for _, it := range req.Items {
			ch := strings.TrimSpace(strings.ToLower(it.Channel))
			if ch == "" {
				ch = "inapp"
			}
			if ch != "inapp" && ch != "telegram" {
				http.Error(w, "unsupported channel: "+ch, http.StatusBadRequest)
				return
			}
			if ch == "telegram" && !telegramEnabled() {
				http.Error(w, "telegram disabled", http.StatusBadRequest)
				return
			}
			et := strings.TrimSpace(strings.ToLower(it.EventType))
			if et == "" {
				http.Error(w, "event_type required", http.StatusBadRequest)
				return
			}
			sc := strings.TrimSpace(strings.ToLower(it.ScopeType))
			if sc == "" {
				sc = "all"
			}
			if sc != "all" && sc != "location" && sc != "role" {
				http.Error(w, "invalid scope_type: "+sc, http.StatusBadRequest)
				return
			}
			groupID := strings.TrimSpace(it.ScopeGroupID)
			if sc != "all" {
				var id string
				if err := tx.QueryRow(`SELECT id FROM groups WHERE id=? AND group_type=?`, groupID, sc).Scan(&id); err != nil {
					if err == sql.ErrNoRows {
						http.Error(w, "scope_group_id must identify an existing "+sc+" group", http.StatusBadRequest)
					} else {
						http.Error(w, "could not validate notification scope", http.StatusInternalServerError)
					}
					return
				}
			} else {
				groupID = ""
			}
			id := it.ID
			if strings.TrimSpace(id) == "" {
				id = "ns_" + uuid.New().String()
			}
			en := 0
			if it.Enabled {
				en = 1
			}
			if _, err := stmt.Exec(id, en, ch, et, sc, nullIfEmpty(groupID), now, now); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}

		if err := tx.Commit(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved": len(req.Items)})
		return

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
}

func (s *Server) handleNotificationsInbox(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	unreadOnly := strings.TrimSpace(r.URL.Query().Get("unread"))
	// Pagination params (foundation: server-side paging for large inboxes).
	// Defaults are conservative and safe for UI polling.
	limit := 50
	offset := 0
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := parseIntBounded(v, 1, 500); err == nil {
			limit = n
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("offset")); v != "" {
		if n, err := parseIntBounded(v, 0, 1_000_000_000); err == nil {
			offset = n
		}
	}

	where := ""
	args := []any{}
	if unreadOnly == "1" || strings.ToLower(unreadOnly) == "true" {
		where = "WHERE read_at IS NULL"
	}

	// Total count (for paging UI). Best-effort; if it fails, we still return items.
	total := -1
	if err := db.QueryRow(`SELECT COUNT(1) FROM notification_inbox `+where, args...).Scan(&total); err != nil {
		total = -1
	}

	rows, err := db.Query(`
		SELECT id, title, body, severity, COALESCE(created_at,''), COALESCE(read_at,'')
		FROM notification_inbox
		`+where+`
		ORDER BY datetime(created_at) DESC
		LIMIT ? OFFSET ?
	`, append(args, limit, offset)...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	out := []notificationInboxItem{}
	for rows.Next() {
		var it notificationInboxItem
		var readAt string
		if err := rows.Scan(&it.ID, &it.Title, &it.Body, &it.Severity, &it.CreatedAt, &readAt); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if strings.TrimSpace(readAt) != "" {
			it.ReadAt = readAt
		}
		out = append(out, it)
	}
	resp := map[string]any{"items": out}
	// Include pagination metadata (backward compatible: clients can ignore these fields).
	if total >= 0 {
		resp["total"] = total
		resp["limit"] = limit
		resp["offset"] = offset
		resp["has_more"] = (offset + len(out)) < total
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleNotificationsInboxCount returns a lightweight count of inbox items.
// Query params:
//
//	unread=1 -> count only unread items (read_at IS NULL)
func (s *Server) handleNotificationsInboxCount(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	unreadOnly := strings.TrimSpace(r.URL.Query().Get("unread"))
	where := ""
	if unreadOnly == "1" || strings.ToLower(unreadOnly) == "true" {
		where = "WHERE read_at IS NULL"
	}

	var c int
	err := db.QueryRow(`SELECT COUNT(1) FROM notification_inbox ` + where).Scan(&c)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": c})
}

func (s *Server) handleNotificationsInboxRead(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	body, _ := ioReadAllLimit(r, 1<<20)
	var req struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &req)
	if strings.TrimSpace(req.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	_, err := db.Exec(`UPDATE notification_inbox SET read_at = CURRENT_TIMESTAMP WHERE id = ?`, req.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleNotificationsInboxUnread marks a notification as unread by clearing read_at.
// JSON body: {"id": "..."}
func (s *Server) handleNotificationsInboxUnread(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	body, _ := ioReadAllLimit(r, 1<<20)
	var req struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &req)
	if strings.TrimSpace(req.ID) == "" {
		http.Error(w, "id required", http.StatusBadRequest)
		return
	}

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	_, err := db.Exec(`UPDATE notification_inbox SET read_at = NULL WHERE id = ?`, req.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleNotificationsInboxReadAll marks all unread notifications as read (best-effort).
// Optional JSON body:
//
//	{"before": "RFC3339 timestamp"} -> marks unread items created at/before this timestamp
func (s *Server) handleNotificationsInboxReadAll(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	var before string
	if b, _ := ioReadAllLimit(r, 1<<20); len(b) > 0 {
		var req struct {
			Before string `json:"before"`
		}
		_ = json.Unmarshal(b, &req)
		before = strings.TrimSpace(req.Before)
	}

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	var res sql.Result
	var err error
	if before != "" {
		// Use ISO strings; also allow SQLite datetime parsing.
		res, err = db.Exec(`UPDATE notification_inbox SET read_at = CURRENT_TIMESTAMP WHERE read_at IS NULL AND datetime(created_at) <= datetime(?)`, before)
	} else {
		res, err = db.Exec(`UPDATE notification_inbox SET read_at = CURRENT_TIMESTAMP WHERE read_at IS NULL`)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	aff, _ := res.RowsAffected()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": aff})
}

func (s *Server) handleDevNotificationsTest(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	body, _ := ioReadAllLimit(r, 1<<20)
	var req struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Severity string `json:"severity"`
	}
	_ = json.Unmarshal(body, &req)
	if strings.TrimSpace(req.Title) == "" {
		req.Title = "Test notification"
	}
	if strings.TrimSpace(req.Body) == "" {
		req.Body = "This is an in-app notification generated by /api/dev/notifications/test"
	}
	sev := notificationsNormalizeSeverity(req.Severity)

	id := "ni_" + uuid.New().String()

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	_, err := db.Exec(`
		INSERT INTO notification_inbox (id, title, body, severity)
		VALUES (?, ?, ?, ?)
	`, id, req.Title, req.Body, sev)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return sql.NullString{}
	}
	return s
}

// ioReadAllLimit reads request body up to limit bytes.
func ioReadAllLimit(r *http.Request, limit int64) ([]byte, error) {
	defer r.Body.Close()
	return io.ReadAll(io.LimitReader(r.Body, limit))
}

// parseIntBounded parses an integer and clamps it to [min,max].
// Returns an error if parsing fails.
func parseIntBounded(s string, min int, max int) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	if n < min {
		return min, nil
	}
	if n > max {
		return max, nil
	}
	return n, nil
}

// handleNotificationsDeliveryStatus exposes operational state for the durable
// P0-D outbox without exposing message payloads or bot secrets. Detailed chat IDs are
// available only from the admin-only queue operations endpoint.
func (s *Server) handleNotificationsDeliveryStatus(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}
	var pending, sending, sent, retrying, failed int
	var oldest, lastErr string
	if err := db.QueryRow(`SELECT
		COUNT(CASE WHEN status='pending' AND attempts=0 THEN 1 END),
		COUNT(CASE WHEN status='sending' THEN 1 END),
		COUNT(CASE WHEN status='sent' THEN 1 END),
		COUNT(CASE WHEN status='pending' AND attempts>0 THEN 1 END),
		COUNT(CASE WHEN status='failed' THEN 1 END),
		COALESCE(MIN(CASE WHEN status IN ('pending','sending') THEN created_at END),'')
		FROM notification_deliveries`).Scan(&pending, &sending, &sent, &retrying, &failed, &oldest); err != nil {
		http.Error(w, "queue unavailable", http.StatusInternalServerError)
		return
	}
	if err := db.QueryRow(`
		SELECT COALESCE(last_error,'') FROM notification_deliveries
		WHERE last_error<>'' ORDER BY datetime(updated_at) DESC LIMIT 1
	`).Scan(&lastErr); err != nil && err != sql.ErrNoRows {
		http.Error(w, "queue unavailable", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending": pending, "sending": sending, "sent": sent, "retrying": retrying, "failed": failed,
		"oldest_pending_at": oldest, "last_error": notificationOpsSafeError(lastErr),
	})
}
