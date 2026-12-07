package incidents

import (
	"database/sql"
)

// EnsureSchema creates (or migrates) the minimal incidents tables.
// This is intentionally small and safe (CREATE IF NOT EXISTS).
func EnsureSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS incidents (
			id              TEXT PRIMARY KEY,
			root_cause_key  TEXT NOT NULL,
			title           TEXT NOT NULL,
			severity        TEXT NOT NULL DEFAULT 'MAJOR',
			status          TEXT NOT NULL,
			created_at      TEXT NOT NULL,
			updated_at      TEXT NOT NULL,
			resolved_at     TEXT
		);
		CREATE INDEX IF NOT EXISTS idx_incidents_status_updated ON incidents(status, updated_at);
		CREATE INDEX IF NOT EXISTS idx_incidents_root_status ON incidents(root_cause_key, status);

		CREATE TABLE IF NOT EXISTS incident_events (
			id          TEXT PRIMARY KEY,
			incident_id TEXT NOT NULL,
			type        TEXT NOT NULL,
			message     TEXT NOT NULL DEFAULT '',
			at          TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_incident_events_incident_at ON incident_events(incident_id, at);

		CREATE TABLE IF NOT EXISTS incident_entities (
			incident_id TEXT NOT NULL,
			entity_type TEXT NOT NULL,
			entity_id   TEXT NOT NULL,
			role        TEXT NOT NULL DEFAULT 'affected',
			PRIMARY KEY (incident_id, entity_type, entity_id)
		);
		CREATE INDEX IF NOT EXISTS idx_incident_entities_incident ON incident_entities(incident_id);
	`)
	return err
}
