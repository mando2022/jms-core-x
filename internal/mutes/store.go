package mutes

import (
	"database/sql"
	"strings"
	"time"
)

func NormalizeMAC(mac string) string {
	m := strings.TrimSpace(strings.ToLower(mac))
	m = strings.ReplaceAll(m, "-", ":")
	m = strings.ReplaceAll(m, ".", ":")
	// collapse multiple ':' if any accidental
	for strings.Contains(m, "::") {
		m = strings.ReplaceAll(m, "::", ":")
	}
	return m
}

// IsMuted returns true if mac has a mute_until in the future.
func IsMuted(db *sql.DB, mac string, now time.Time) (bool, time.Time, error) {
	m := NormalizeMAC(mac)
	row := db.QueryRow(`SELECT mute_until FROM alert_mutes WHERE mac = ?`, m)
	var untilStr string
	if err := row.Scan(&untilStr); err != nil {
		if err == sql.ErrNoRows {
			return false, time.Time{}, nil
		}
		return false, time.Time{}, err
	}
	until, err := time.Parse(time.RFC3339, strings.TrimSpace(untilStr))
	if err != nil {
		// best-effort: treat invalid stored value as not muted
		return false, time.Time{}, nil
	}
	if now.Before(until) {
		return true, until, nil
	}
	return false, time.Time{}, nil
}

func Mute(db *sql.DB, mac string, minutes int, now time.Time) (time.Time, error) {
	if minutes <= 0 {
		minutes = 15
	}
	m := NormalizeMAC(mac)
	until := now.Add(time.Duration(minutes) * time.Minute).UTC()
	_, err := db.Exec(`
		INSERT INTO alert_mutes(mac, mute_until, created_at)
		VALUES(?, ?, datetime('now'))
		ON CONFLICT(mac) DO UPDATE SET mute_until=excluded.mute_until
	`, m, until.Format(time.RFC3339))
	return until, err
}

func Unmute(db *sql.DB, mac string) error {
	m := NormalizeMAC(mac)
	_, err := db.Exec(`DELETE FROM alert_mutes WHERE mac = ?`, m)
	return err
}

// ActiveMuteMap returns all mutes where mute_until is in the future.
// It is read-only, including expired rows, so opening the map never upgrades
// a read cursor to a writer or races a concurrent mute update.
func ActiveMuteMap(db *sql.DB, now time.Time) (map[string]time.Time, error) {
	res := map[string]time.Time{}
	rows, err := db.Query(`SELECT mac, mute_until FROM alert_mutes WHERE mute_until>?`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return res, err
	}
	defer rows.Close()
	for rows.Next() {
		var mac string
		var untilStr string
		if err := rows.Scan(&mac, &untilStr); err != nil {
			return nil, err
		}
		m := NormalizeMAC(mac)
		until, err := time.Parse(time.RFC3339, strings.TrimSpace(untilStr))
		if err != nil {
			continue
		}
		if now.Before(until) {
			res[m] = until
			continue
		}
	}
	return res, rows.Err()
}
