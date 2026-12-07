package incidents

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInvalidRequest = errors.New("invalid_request")
	ErrNotFound       = errors.New("not_found")
)

// mutationMu serializes incident writes inside the single Core-X process.
// Besides making state/timeline transactions atomic, this closes the race where
// concurrent retries could both observe the pre-transition state or create two
// active incidents for the same root key before either transaction commits.
var mutationMu sync.Mutex

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// List returns incidents, optionally filtered by status.
func List(db *sql.DB, status string, limit int) ([]Incident, error) {
	if err := EnsureSchema(db); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	status = strings.TrimSpace(strings.ToLower(status))

	var rows *sql.Rows
	var err error
	if status == "" {
		rows, err = db.Query(`
			SELECT id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at
			FROM incidents
			ORDER BY updated_at DESC
			LIMIT ?
		`, limit)
	} else {
		rows, err = db.Query(`
			SELECT id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at
			FROM incidents
			WHERE status = ?
			ORDER BY updated_at DESC
			LIMIT ?
		`, status, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Incident, 0, 64)
	for rows.Next() {
		var it Incident
		var st string
		var resolved sql.NullString
		if err := rows.Scan(&it.ID, &it.RootCauseKey, &it.Title, &it.Severity, &st, &it.CreatedAt, &it.UpdatedAt, &resolved); err != nil {
			return nil, err
		}
		it.Status = IncidentStatus(strings.ToLower(strings.TrimSpace(st)))
		if resolved.Valid {
			v := strings.TrimSpace(resolved.String)
			it.ResolvedAt = &v
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// Get returns an incident with its events and entities.
func Get(db *sql.DB, id string) (Incident, []IncidentEvent, []IncidentEntity, error) {
	if err := EnsureSchema(db); err != nil {
		return Incident{}, nil, nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return Incident{}, nil, nil, ErrInvalidRequest
	}

	var it Incident
	var st string
	var resolved sql.NullString
	err := db.QueryRow(`
		SELECT id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at
		FROM incidents
		WHERE id = ?
	`, id).Scan(&it.ID, &it.RootCauseKey, &it.Title, &it.Severity, &st, &it.CreatedAt, &it.UpdatedAt, &resolved)
	if err == sql.ErrNoRows {
		return Incident{}, nil, nil, ErrNotFound
	}
	if err != nil {
		return Incident{}, nil, nil, err
	}
	it.Status = IncidentStatus(strings.ToLower(strings.TrimSpace(st)))
	if resolved.Valid {
		v := strings.TrimSpace(resolved.String)
		it.ResolvedAt = &v
	}

	// events
	erows, err := db.Query(`
		SELECT id, incident_id, type, message, at
		FROM incident_events
		WHERE incident_id = ?
		ORDER BY at ASC
	`, id)
	if err != nil {
		return Incident{}, nil, nil, err
	}
	defer erows.Close()
	events := make([]IncidentEvent, 0, 32)
	for erows.Next() {
		var ev IncidentEvent
		if err := erows.Scan(&ev.ID, &ev.IncidentID, &ev.Type, &ev.Message, &ev.At); err != nil {
			return Incident{}, nil, nil, err
		}
		events = append(events, ev)
	}
	if err := erows.Err(); err != nil {
		return Incident{}, nil, nil, err
	}

	// entities
	qrows, err := db.Query(`
		SELECT incident_id, entity_type, entity_id, role
		FROM incident_entities
		WHERE incident_id = ?
		ORDER BY entity_type ASC, entity_id ASC
	`, id)
	if err != nil {
		return Incident{}, nil, nil, err
	}
	defer qrows.Close()
	entities := make([]IncidentEntity, 0, 32)
	for qrows.Next() {
		var en IncidentEntity
		if err := qrows.Scan(&en.IncidentID, &en.EntityType, &en.EntityID, &en.Role); err != nil {
			return Incident{}, nil, nil, err
		}
		entities = append(entities, en)
	}
	if err := qrows.Err(); err != nil {
		return Incident{}, nil, nil, err
	}

	return it, events, entities, nil
}

type CreateRequest struct {
	RootCauseKey string           `json:"root_cause_key"`
	Title        string           `json:"title"`
	Severity     string           `json:"severity"`
	Entities     []IncidentEntity `json:"entities"`

	// LifecycleEventType/Message are internal-only annotations that must commit
	// atomically with creation. They are intentionally excluded from JSON so an
	// API caller cannot forge automation lifecycle events.
	LifecycleEventType    string `json:"-"`
	LifecycleEventMessage string `json:"-"`
}

// Create creates or meaningfully updates an incident (dedupe by
// root_cause_key for open/ack). Re-observing the exact same incident is a true
// no-op: it does not write updated_at and does not append a timeline event.
// Returns (incident, createdNew).
func Create(db *sql.DB, req CreateRequest) (Incident, bool, error) {
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if err := EnsureSchema(db); err != nil {
		return Incident{}, false, err
	}
	req.RootCauseKey = strings.TrimSpace(req.RootCauseKey)
	req.Title = strings.TrimSpace(req.Title)
	req.Severity = strings.TrimSpace(req.Severity)
	req.LifecycleEventType = strings.TrimSpace(req.LifecycleEventType)
	req.LifecycleEventMessage = strings.TrimSpace(req.LifecycleEventMessage)
	if req.RootCauseKey == "" || req.Title == "" {
		return Incident{}, false, ErrInvalidRequest
	}
	if req.Severity == "" {
		req.Severity = "MAJOR"
	}

	tx, err := db.Begin()
	if err != nil {
		return Incident{}, false, err
	}
	defer tx.Rollback()

	// Dedupe: existing open/ack. All subsequent state, timeline and entity
	// writes remain in this transaction so callers never observe a partial
	// incident mutation.
	var existingID, existingTitle, existingSeverity string
	err = tx.QueryRow(`
		SELECT id, title, severity FROM incidents
		WHERE root_cause_key = ? AND status IN ('open','ack')
		ORDER BY updated_at DESC
		LIMIT 1
	`, req.RootCauseKey).Scan(&existingID, &existingTitle, &existingSeverity)
	if err != nil && err != sql.ErrNoRows {
		return Incident{}, false, err
	}

	now := nowRFC3339()
	if err == nil && strings.TrimSpace(existingID) != "" {
		detailsChanged := existingTitle != req.Title || existingSeverity != req.Severity
		entitiesChanged, err := reconcileEntitiesTx(tx, existingID, req.Entities)
		if err != nil {
			return Incident{}, false, err
		}
		if detailsChanged || entitiesChanged {
			if _, err := tx.Exec(`UPDATE incidents SET title=?, severity=?, updated_at=? WHERE id=?`, req.Title, req.Severity, now, existingID); err != nil {
				return Incident{}, false, err
			}
			if err := insertEventTx(tx, existingID, "updated", "incident details updated", now); err != nil {
				return Incident{}, false, err
			}
		}
		it, err := getIncidentTx(tx, existingID)
		if err != nil {
			return Incident{}, false, err
		}
		if err := tx.Commit(); err != nil {
			return Incident{}, false, err
		}
		return it, false, nil
	}

	id := uuid.NewString()
	st := string(StatusOpen)
	if _, err = tx.Exec(`
		INSERT INTO incidents(id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, NULL)
	`, id, req.RootCauseKey, req.Title, req.Severity, st, now, now); err != nil {
		return Incident{}, false, err
	}
	if err := insertEventTx(tx, id, "created", "incident created", now); err != nil {
		return Incident{}, false, err
	}
	if _, err := reconcileEntitiesTx(tx, id, req.Entities); err != nil {
		return Incident{}, false, err
	}
	if req.LifecycleEventType != "" {
		if err := insertEventTx(tx, id, req.LifecycleEventType, req.LifecycleEventMessage, now); err != nil {
			return Incident{}, false, err
		}
	}
	it, err := getIncidentTx(tx, id)
	if err != nil {
		return Incident{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Incident{}, false, err
	}
	return it, true, nil
}

// Ack transitions OPEN -> ACK exactly once. A repeated ACK is a true no-op for
// both the incident row and timeline. Returns changed=false when already ACK.
func Ack(db *sql.DB, id string) (Incident, bool, error) {
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if err := EnsureSchema(db); err != nil {
		return Incident{}, false, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return Incident{}, false, ErrInvalidRequest
	}

	tx, err := db.Begin()
	if err != nil {
		return Incident{}, false, err
	}
	defer tx.Rollback()

	it, err := getIncidentTx(tx, id)
	if err != nil {
		return Incident{}, false, err
	}
	if it.Status == StatusResolved {
		return Incident{}, false, ErrInvalidRequest
	}
	if it.Status == StatusAck {
		if err := tx.Commit(); err != nil {
			return Incident{}, false, err
		}
		return it, false, nil
	}
	if it.Status != StatusOpen {
		return Incident{}, false, ErrInvalidRequest
	}

	now := nowRFC3339()
	if _, err := tx.Exec(`UPDATE incidents SET status='ack', updated_at=? WHERE id=? AND status='open'`, now, id); err != nil {
		return Incident{}, false, err
	}
	if err := insertEventTx(tx, id, "ack", "acknowledged", now); err != nil {
		return Incident{}, false, err
	}
	it.Status = StatusAck
	it.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return Incident{}, false, err
	}
	return it, true, nil
}

// Resolve transitions OPEN/ACK -> RESOLVED exactly once. A repeated resolve is
// a true no-op and returns changed=false without a second timeline event.
func Resolve(db *sql.DB, id string) (Incident, bool, error) {
	return resolveWithLifecycleEvent(db, id, "", "")
}

// ResolveWithLifecycleEvent is used by automation when an additional lifecycle
// annotation (for example auto-resolved) must commit atomically with the state
// transition. The extra event is only written when the transition occurs.
func ResolveWithLifecycleEvent(db *sql.DB, id, eventType, eventMessage string) (Incident, bool, error) {
	return resolveWithLifecycleEvent(db, id, eventType, eventMessage)
}

func resolveWithLifecycleEvent(db *sql.DB, id, eventType, eventMessage string) (Incident, bool, error) {
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if err := EnsureSchema(db); err != nil {
		return Incident{}, false, err
	}
	id = strings.TrimSpace(id)
	eventType = strings.TrimSpace(eventType)
	eventMessage = strings.TrimSpace(eventMessage)
	if id == "" {
		return Incident{}, false, ErrInvalidRequest
	}

	tx, err := db.Begin()
	if err != nil {
		return Incident{}, false, err
	}
	defer tx.Rollback()

	it, err := getIncidentTx(tx, id)
	if err != nil {
		return Incident{}, false, err
	}
	if it.Status == StatusResolved {
		if err := tx.Commit(); err != nil {
			return Incident{}, false, err
		}
		return it, false, nil
	}
	if it.Status != StatusOpen && it.Status != StatusAck {
		return Incident{}, false, ErrInvalidRequest
	}

	now := nowRFC3339()
	if _, err := tx.Exec(`UPDATE incidents SET status='resolved', updated_at=?, resolved_at=? WHERE id=? AND status IN ('open','ack')`, now, now, id); err != nil {
		return Incident{}, false, err
	}
	if err := insertEventTx(tx, id, "resolved", "resolved", now); err != nil {
		return Incident{}, false, err
	}
	if eventType != "" {
		if err := insertEventTx(tx, id, eventType, eventMessage, now); err != nil {
			return Incident{}, false, err
		}
	}
	it.Status = StatusResolved
	it.UpdatedAt = now
	it.ResolvedAt = &now
	if err := tx.Commit(); err != nil {
		return Incident{}, false, err
	}
	return it, true, nil
}

// Comment appends a comment event to an incident and bumps updated_at. The row
// update and timeline insert are one transaction so a failed event insert does
// not leave an un-audited state change.
func Comment(db *sql.DB, id string, message string) (Incident, error) {
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if err := EnsureSchema(db); err != nil {
		return Incident{}, err
	}
	id = strings.TrimSpace(id)
	message = strings.TrimSpace(message)
	if id == "" || message == "" {
		return Incident{}, ErrInvalidRequest
	}
	if len(message) > 2000 {
		message = message[:2000]
	}

	tx, err := db.Begin()
	if err != nil {
		return Incident{}, err
	}
	defer tx.Rollback()
	it, err := getIncidentTx(tx, id)
	if err != nil {
		return Incident{}, err
	}

	now := nowRFC3339()
	if _, err := tx.Exec(`UPDATE incidents SET updated_at=? WHERE id=?`, now, id); err != nil {
		return Incident{}, err
	}
	if err := insertEventTx(tx, id, "comment", message, now); err != nil {
		return Incident{}, err
	}
	it.UpdatedAt = now
	if err := tx.Commit(); err != nil {
		return Incident{}, err
	}
	return it, nil
}

// AddEvent appends a custom event to an existing incident. It does not change
// lifecycle state or updated_at, but it rejects orphan timeline events.
func AddEvent(db *sql.DB, incidentID, typ, msg string) error {
	mutationMu.Lock()
	defer mutationMu.Unlock()
	if err := EnsureSchema(db); err != nil {
		return err
	}
	incidentID = strings.TrimSpace(incidentID)
	typ = strings.TrimSpace(typ)
	msg = strings.TrimSpace(msg)
	if incidentID == "" || typ == "" {
		return ErrInvalidRequest
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := getIncidentTx(tx, incidentID); err != nil {
		return err
	}
	if err := insertEventTx(tx, incidentID, typ, msg, nowRFC3339()); err != nil {
		return err
	}
	return tx.Commit()
}

func getIncidentTx(tx *sql.Tx, id string) (Incident, error) {
	var it Incident
	var st string
	var resolved sql.NullString
	err := tx.QueryRow(`
		SELECT id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at
		FROM incidents
		WHERE id = ?
	`, id).Scan(&it.ID, &it.RootCauseKey, &it.Title, &it.Severity, &st, &it.CreatedAt, &it.UpdatedAt, &resolved)
	if err == sql.ErrNoRows {
		return Incident{}, ErrNotFound
	}
	if err != nil {
		return Incident{}, err
	}
	it.Status = IncidentStatus(strings.ToLower(strings.TrimSpace(st)))
	if resolved.Valid {
		v := strings.TrimSpace(resolved.String)
		it.ResolvedAt = &v
	}
	return it, nil
}

func insertEventTx(tx *sql.Tx, incidentID, typ, msg, at string) error {
	_, err := tx.Exec(`
		INSERT INTO incident_events(id, incident_id, type, message, at)
		VALUES(?, ?, ?, ?, ?)
	`, uuid.NewString(), incidentID, strings.TrimSpace(typ), strings.TrimSpace(msg), at)
	return err
}

// reconcileEntitiesTx keeps incident_entities as the current affected scope.
// Historical changes remain in incident_events.
func reconcileEntitiesTx(tx *sql.Tx, incidentID string, entities []IncidentEntity) (bool, error) {
	// nil means the caller did not supply an authoritative entity scope.
	// Preserve the existing scope for backward-compatible API/internal callers.
	// A non-nil empty slice is authoritative and intentionally clears the scope.
	if entities == nil {
		return false, nil
	}
	changed, err := upsertEntitiesTx(tx, incidentID, entities)
	if err != nil {
		return false, err
	}
	keep := map[string]bool{}
	for _, e := range entities {
		t := strings.TrimSpace(strings.ToLower(e.EntityType))
		id := strings.TrimSpace(e.EntityID)
		if t != "" && id != "" {
			keep[t+"\x00"+id] = true
		}
	}
	rows, err := tx.Query(`SELECT entity_type, entity_id FROM incident_entities WHERE incident_id=?`, incidentID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var remove [][2]string
	for rows.Next() {
		var t, id string
		if err := rows.Scan(&t, &id); err != nil {
			return false, err
		}
		if !keep[t+"\x00"+id] {
			remove = append(remove, [2]string{t, id})
		}
	}
	for _, e := range remove {
		if _, err := tx.Exec(`DELETE FROM incident_entities WHERE incident_id=? AND entity_type=? AND entity_id=?`, incidentID, e[0], e[1]); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}
func upsertEntitiesTx(tx *sql.Tx, incidentID string, entities []IncidentEntity) (bool, error) {
	changed := false
	for _, e := range entities {
		t := strings.TrimSpace(strings.ToLower(e.EntityType))
		id := strings.TrimSpace(e.EntityID)
		role := strings.TrimSpace(e.Role)
		if role == "" {
			role = "affected"
		}
		if t == "" || id == "" {
			continue
		}
		res, err := tx.Exec(`
			INSERT INTO incident_entities(incident_id, entity_type, entity_id, role)
			VALUES(?, ?, ?, ?)
			ON CONFLICT(incident_id, entity_type, entity_id) DO UPDATE SET role=excluded.role
			WHERE incident_entities.role <> excluded.role
		`, incidentID, t, id, role)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			changed = true
		}
	}
	return changed, nil
}
