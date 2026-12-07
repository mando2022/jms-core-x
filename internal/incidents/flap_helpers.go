package incidents

import (
	"database/sql"
	"strings"
	"time"
)

// LastResolvedByRootCauseKey returns the most recently resolved incident id and its resolved_at time
// for a given root_cause_key. If none exists, ok=false.
//
// This is used by Phase 4.3 flap protection to implement a cooldown window after resolve
// without introducing new schema.
func LastResolvedByRootCauseKey(db *sql.DB, rootCauseKey string) (incidentID string, resolvedAt time.Time, ok bool, err error) {
	if err := EnsureSchema(db); err != nil {
		return "", time.Time{}, false, err
	}
	rootCauseKey = strings.TrimSpace(rootCauseKey)
	if rootCauseKey == "" {
		return "", time.Time{}, false, ErrInvalidRequest
	}
	var id string
	var resolved sql.NullString
	err = db.QueryRow(`
		SELECT id, resolved_at
		FROM incidents
		WHERE root_cause_key = ? AND status = 'resolved'
		ORDER BY resolved_at DESC
		LIMIT 1
	`, rootCauseKey).Scan(&id, &resolved)
	if err == sql.ErrNoRows {
		return "", time.Time{}, false, nil
	}
	if err != nil {
		return "", time.Time{}, false, err
	}
	if !resolved.Valid {
		return strings.TrimSpace(id), time.Time{}, false, nil
	}
	ts := strings.TrimSpace(resolved.String)
	t, terr := time.Parse(time.RFC3339, ts)
	if terr != nil {
		return strings.TrimSpace(id), time.Time{}, false, nil
	}
	return strings.TrimSpace(id), t, true, nil
}
