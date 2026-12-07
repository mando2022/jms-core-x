package alerts

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const defaultPolicyID = "default"

func ensurePolicyTable(db *sql.DB) error {
	if db == nil {
		return errors.New("db is nil")
	}
	_, err := db.Exec(`
        CREATE TABLE IF NOT EXISTS alert_policies (
            id TEXT PRIMARY KEY,
            json TEXT NOT NULL,
            updated_at TEXT NOT NULL
        );
    `)
	return err
}

// LoadPolicies loads the stored policies from the provided DB.
// If no policies exist yet, it seeds and returns DefaultPolicies().
func LoadPolicies(db *sql.DB) (AlertPolicies, error) {
	if err := ensurePolicyTable(db); err != nil {
		return AlertPolicies{}, err
	}
	var raw string
	err := db.QueryRow(`SELECT json FROM alert_policies WHERE id = ?`, defaultPolicyID).Scan(&raw)
	if err == sql.ErrNoRows {
		p := DefaultPolicies()
		if err := SavePolicies(db, p); err != nil {
			return AlertPolicies{}, err
		}
		return p, nil
	}
	if err != nil {
		return AlertPolicies{}, err
	}
	var p AlertPolicies
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		// If corrupted, fall back to defaults but keep the raw value untouched for audit.
		return DefaultPolicies(), nil
	}
	return p.Normalize(), nil
}

// SavePolicies stores the given policies (as JSON) into the provided DB.
func SavePolicies(db *sql.DB, p AlertPolicies) error {
	if err := ensurePolicyTable(db); err != nil {
		return err
	}
	b, err := p.MarshalJSONBytes()
	if err != nil {
		return err
	}
	_, err = db.Exec(
		`INSERT INTO alert_policies (id, json, updated_at) VALUES (?, ?, ?)
         ON CONFLICT(id) DO UPDATE SET json=excluded.json, updated_at=excluded.updated_at`,
		defaultPolicyID, string(b), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}
