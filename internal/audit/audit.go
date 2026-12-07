package audit

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Event is a single immutable audit record.
// This is the foundation for Change History / Audit trails.
//
// Design rules:
// - Additive only (never blocks core flows)
// - Best-effort writes (caller should ignore errors)
// - JSON snapshots for before/after to avoid tight coupling
type Event struct {
	EntityType string
	EntityID   string
	Action     string
	Before     any
	After      any
	Meta       any
}

type Row struct {
	ID         string `json:"id"`
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id"`
	Action     string `json:"action"`
	BeforeJSON string `json:"before_json"`
	AfterJSON  string `json:"after_json"`
	MetaJSON   string `json:"meta_json"`
	CreatedAt  string `json:"created_at"`
}

func normalize(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// Emit writes an audit record.
// Caller should treat errors as non-fatal (best-effort).
func Emit(db *sql.DB, ev Event) error {
	if !CachedEffectiveEnabled(db) {
		return nil
	}
	if db == nil {
		return nil
	}
	ev.EntityType = normalize(ev.EntityType)
	ev.Action = normalize(ev.Action)
	ev.EntityID = strings.TrimSpace(ev.EntityID)
	if ev.EntityType == "" || ev.Action == "" || ev.EntityID == "" {
		return nil
	}

	toJSON := func(v any) string {
		if v == nil {
			return ""
		}
		b, err := json.Marshal(v)
		if err != nil {
			return ""
		}
		return string(b)
	}

	id := uuid.NewString()
	before := toJSON(ev.Before)
	after := toJSON(ev.After)
	meta := toJSON(ev.Meta)

	// Use explicit created_at for deterministic ordering even if system clock format changes.
	createdAt := time.Now().Format(time.RFC3339)
	_, err := db.Exec(`
		INSERT INTO audit_log (id, entity_type, entity_id, action, before_json, after_json, meta_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, id, ev.EntityType, ev.EntityID, ev.Action, before, after, meta, createdAt)
	return err
}

type Query struct {
	EntityType string
	EntityID   string
	Limit      int
	Offset     int
}

type QueryResult struct {
	Items   []Row `json:"items"`
	Total   int   `json:"total"`
	Limit   int   `json:"limit"`
	Offset  int   `json:"offset"`
	HasMore bool  `json:"has_more"`
}

func clamp(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// List returns audit rows with simple pagination.
func List(db *sql.DB, q Query) (QueryResult, error) {
	res := QueryResult{Items: []Row{}}
	if db == nil {
		return res, nil
	}
	q.EntityType = normalize(q.EntityType)
	q.EntityID = strings.TrimSpace(q.EntityID)
	q.Limit = clamp(q.Limit, 1, 500)
	if q.Offset < 0 {
		q.Offset = 0
	}
	res.Limit, res.Offset = q.Limit, q.Offset

	where := "WHERE 1=1"
	args := []any{}
	if q.EntityType != "" {
		where += " AND entity_type = ?"
		args = append(args, q.EntityType)
	}
	if q.EntityID != "" {
		where += " AND entity_id = ?"
		args = append(args, q.EntityID)
	}

	// total
	row := db.QueryRow("SELECT COUNT(1) FROM audit_log "+where, args...)
	_ = row.Scan(&res.Total)

	// items
	args2 := append([]any{}, args...)
	args2 = append(args2, q.Limit, q.Offset)
	rows, err := db.Query(
		"SELECT id, entity_type, entity_id, action, COALESCE(before_json,''), COALESCE(after_json,''), COALESCE(meta_json,''), COALESCE(created_at,'') FROM audit_log "+where+" ORDER BY created_at DESC LIMIT ? OFFSET ?",
		args2...,
	)
	if err != nil {
		return res, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.ID, &r.EntityType, &r.EntityID, &r.Action, &r.BeforeJSON, &r.AfterJSON, &r.MetaJSON, &r.CreatedAt); err != nil {
			return res, err
		}
		res.Items = append(res.Items, r)
	}
	if err := rows.Err(); err != nil {
		return res, err
	}
	res.HasMore = (q.Offset + len(res.Items)) < res.Total
	return res, nil
}
