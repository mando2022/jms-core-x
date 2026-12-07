package audit

import (
	"database/sql"
	"time"
)

// PurgeOlderThan deletes audit records older than the given cutoff timestamp.
// It runs in small batches to avoid long write locks.
// Returns the number of deleted rows.
func PurgeOlderThan(db *sql.DB, cutoff time.Time, batchSize int) (int, error) {
	if db == nil {
		return 0, nil
	}
	if batchSize <= 0 {
		batchSize = 2000
	}
	cut := cutoff.Format(time.RFC3339)

	deletedTotal := 0
	for {
		res, err := db.Exec(`
			DELETE FROM audit_log
			WHERE id IN (
				SELECT id FROM audit_log
				WHERE created_at < ?
				ORDER BY created_at ASC
				LIMIT ?
			);
		`, cut, batchSize)
		if err != nil {
			return deletedTotal, err
		}
		aff, _ := res.RowsAffected()
		if aff <= 0 {
			break
		}
		deletedTotal += int(aff)
		if int(aff) < batchSize {
			break
		}
	}
	return deletedTotal, nil
}

// ClearAll removes all audit records in batches.
func ClearAll(db *sql.DB, batchSize int) (int, error) {
	if db == nil {
		return 0, nil
	}
	if batchSize <= 0 {
		batchSize = 5000
	}
	deletedTotal := 0
	for {
		res, err := db.Exec(`
			DELETE FROM audit_log
			WHERE id IN (
				SELECT id FROM audit_log
				LIMIT ?
			);
		`, batchSize)
		if err != nil {
			return deletedTotal, err
		}
		aff, _ := res.RowsAffected()
		if aff <= 0 {
			break
		}
		deletedTotal += int(aff)
		if int(aff) < batchSize {
			break
		}
	}
	return deletedTotal, nil
}

// CountOlderThan returns the number of audit records older than cutoff.
func CountOlderThan(db *sql.DB, cutoff time.Time) (int, error) {
	if db == nil {
		return 0, nil
	}
	cut := cutoff.Format(time.RFC3339)
	row := db.QueryRow("SELECT COUNT(1) FROM audit_log WHERE created_at < ?", cut)
	var n int
	if err := row.Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}
