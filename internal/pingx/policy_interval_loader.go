package pingx

import "database/sql"

// LoadRoleIntervals loads interval_ms per role from ping_policies.
// C1: data-only, no engine wiring.
func LoadRoleIntervals(db *sql.DB) (RoleIntervalMap, error) {
	m := make(RoleIntervalMap)

	rows, err := db.Query(`
		SELECT id, interval_ms
		FROM ping_policies
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		var interval int
		if err := rows.Scan(&id, &interval); err != nil {
			return nil, err
		}
		if id != "" && interval > 0 {
			m[id] = interval
		}
	}
	return m, nil
}
