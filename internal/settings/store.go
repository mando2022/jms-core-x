package settings

import (
	"database/sql"
	"strings"
)

func Get(db *sql.DB, key string) (string, error) {
	row := db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key)
	var v string
	if err := row.Scan(&v); err != nil {
		return "", err
	}
	return v, nil
}

func Set(db *sql.DB, key, value string) error {
	_, err := db.Exec(`
		INSERT INTO settings (key, value)
		VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, key, value)
	return err
}

func GetBool(db *sql.DB, key string, def bool) bool {
	v, err := Get(db, key)
	if err != nil {
		return def
	}
	v = strings.TrimSpace(strings.ToLower(v))
	return v == "true" || v == "1"
}

func SetBool(db *sql.DB, key string, val bool) error {
	if val {
		return Set(db, key, "true")
	}
	return Set(db, key, "false")
}
