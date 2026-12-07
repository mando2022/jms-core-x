package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/pingx"
	"discoverypro/internal/trusted"
)

// IntegrityReport is a read-only diagnostic snapshot to detect data inconsistencies
// that can lead to confusing behavior or crashes.
// It intentionally does not mutate anything.
type IntegrityReport struct {
	GeneratedAt string           `json:"generated_at"`
	OK          bool             `json:"ok"`
	Summary     map[string]int   `json:"summary"`
	Checks      []IntegrityCheck `json:"checks"`
}

type IntegrityCheck struct {
	Name    string                   `json:"name"`
	OK      bool                     `json:"ok"`
	Count   int                      `json:"count"`
	Message string                   `json:"message,omitempty"`
	Samples []map[string]interface{} `json:"samples,omitempty"`
}

func (s *Server) handleHealthIntegrity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	db := trusted.DB()
	if db == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "trusted db not initialized"})
		return
	}

	rep, err := buildIntegrityReport(db, PingDB)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rep)
}

func buildIntegrityReport(db *sql.DB, pingDB *pingx.DB) (*IntegrityReport, error) {
	checks := make([]IntegrityCheck, 0, 20)
	summary := map[string]int{}

	add := func(c IntegrityCheck) {
		checks = append(checks, c)
		if !c.OK {
			summary["issues"] += c.Count
		}
	}

	// 1) Orphan memberships: membership refers to a group_id that does not exist.
	add(mkCheckQuery(db,
		"memberships_orphan_group",
		`SELECT dgm.mac AS mac, dgm.group_id AS group_id, dgm.kind AS kind
		   FROM device_group_memberships dgm
		   LEFT JOIN groups g ON g.id = dgm.group_id
		  WHERE g.id IS NULL`,
		50,
		"device_group_memberships has group_id not found in groups"))

	// 2) Membership points to a device that no longer exists.
	add(mkCheckQuery(db,
		"memberships_orphan_device",
		`SELECT dgm.mac AS mac, dgm.group_id AS group_id, dgm.kind AS kind
		   FROM device_group_memberships dgm
		   LEFT JOIN trusted_devices td ON lower(td.mac) = lower(dgm.mac)
		  WHERE td.mac IS NULL`,
		50,
		"device_group_memberships contains MACs not found in trusted_devices"))

	// 3) Current IPv4 must have one owner. Existing legacy conflicts are reported
	// rather than guessed/reassigned; DB triggers block new conflicts.
	add(mkCheckQuery(db,
		"trusted_duplicate_ipv4",
		`SELECT ipv4 AS ipv4, COUNT(*) AS owners
		   FROM trusted_devices
		  WHERE ipv4 IS NOT NULL AND TRIM(ipv4) <> ''
		  GROUP BY ipv4 HAVING COUNT(*) > 1`,
		50,
		"multiple trusted devices currently own the same IPv4"))

	// 4) Device-level topology links must reference Managed devices.
	add(mkCheckQuery(db,
		"device_topology_orphan_reference",
		`SELECT dtl.id AS id, dtl.upstream_device_mac AS upstream, dtl.downstream_device_mac AS downstream
		   FROM device_topology_links dtl
		  WHERE NOT EXISTS (SELECT 1 FROM trusted_devices td WHERE lower(td.mac)=lower(dtl.upstream_device_mac))
		     OR NOT EXISTS (SELECT 1 FROM trusted_devices td WHERE lower(td.mac)=lower(dtl.downstream_device_mac))`,
		50,
		"device_topology_links references a device not found in trusted_devices"))

	// 5) Location links may remain after device deletion, but their optional
	// device selectors must not point to a removed device.
	add(mkCheckQuery(db,
		"topology_selector_orphan_device",
		`SELECT tl.id AS id, tl.upstream_device_mac AS upstream, tl.downstream_device_mac AS downstream
		   FROM topology_links tl
		  WHERE (TRIM(COALESCE(tl.upstream_device_mac,'')) <> ''
		         AND NOT EXISTS (SELECT 1 FROM trusted_devices td WHERE lower(td.mac)=lower(tl.upstream_device_mac)))
		     OR (TRIM(COALESCE(tl.downstream_device_mac,'')) <> ''
		         AND NOT EXISTS (SELECT 1 FROM trusted_devices td WHERE lower(td.mac)=lower(tl.downstream_device_mac)))`,
		50,
		"topology_links contains device selectors for removed devices"))

	// 6) Kind mismatch: membership.kind differs from groups.group_type.
	add(mkCheckQuery(db,
		"memberships_kind_mismatch",
		`SELECT dgm.mac AS mac, dgm.group_id AS group_id, dgm.kind AS membership_kind, g.group_type AS group_type
		   FROM device_group_memberships dgm
		   JOIN groups g ON g.id = dgm.group_id
		  WHERE COALESCE(g.group_type,'') <> COALESCE(dgm.kind,'')`,
		50,
		"device_group_memberships.kind differs from groups.group_type"))

	// 3) created_at empty in memberships.
	add(mkCheckQuery(db,
		"memberships_missing_created_at",
		`SELECT mac AS mac, group_id AS group_id, kind AS kind, created_at AS created_at
		   FROM device_group_memberships
		  WHERE created_at IS NULL OR TRIM(created_at) = ''`,
		50,
		"device_group_memberships.created_at is empty"))

	// 4) Cardinality checks for trusted devices.
	add(mkCardinalityCheck(db, "trusted_role_cardinality", "role", 1, 1))
	add(mkCardinalityCheck(db, "trusted_location_cardinality", "location", 1, 1))
	add(mkCardinalityCheck(db, "trusted_firmware_cardinality", "firmware", 0, 1))

	// 5) Schema: groups created_at/updated_at columns present.
	groupsHasCreated := tableHasColumn(db, "groups", "created_at")
	groupsHasUpdated := tableHasColumn(db, "groups", "updated_at")
	ok := groupsHasCreated && groupsHasUpdated
	msg := "groups table has created_at and updated_at columns"
	if !ok {
		msg = "groups table lacks created_at/updated_at columns (blocks audit/change history foundation)"
	}
	add(IntegrityCheck{Name: "groups_timestamps_columns", OK: ok, Count: b2i(!ok), Message: msg})

	// Ping DB cross-checks against the Managed inventory.
	if pingDB != nil && pingDB.SQL != nil {
		trustedSet, setErr := loadTrustedMACSet(db)
		if setErr != nil {
			return nil, setErr
		}
		add(mkPingBlankIdentityCheck(pingDB.SQL))
		add(mkPingOrphanCheck(pingDB.SQL, trustedSet, "ping_meta_orphan_device", "device_ping_meta"))
		add(mkPingOrphanCheck(pingDB.SQL, trustedSet, "ping_health_orphan_device", "device_health"))
		add(mkPingOrphanCheck(pingDB.SQL, trustedSet, "ping_samples_orphan_device", "ping_samples"))
		add(mkPingOrphanCheck(pingDB.SQL, trustedSet, "ping_snapshots_orphan_device", "health_snapshots"))
		add(mkDuplicateSnapshotCheck(pingDB.SQL))
	}

	// Final
	rep := &IntegrityReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		OK:          true,
		Summary:     summary,
		Checks:      checks,
	}
	for _, c := range checks {
		if !c.OK {
			rep.OK = false
			break
		}
	}
	return rep, nil
}

func mkCardinalityCheck(db *sql.DB, name, kind string, min, max int) IntegrityCheck {
	// For every trusted device, count memberships for a given kind.
	q := `
		SELECT td.mac AS mac, COUNT(dgm.group_id) AS cnt
		  FROM trusted_devices td
		  LEFT JOIN device_group_memberships dgm
		    ON dgm.mac = td.mac AND dgm.kind = ?
		 GROUP BY td.mac
		HAVING cnt < ? OR cnt > ?
	`
	rows, err := db.Query(q, kind, min, max)
	if err != nil {
		return IntegrityCheck{Name: name, OK: false, Count: 1, Message: err.Error()}
	}
	defer rows.Close()

	samples := make([]map[string]interface{}, 0, 50)
	count := 0
	for rows.Next() {
		var mac string
		var cnt int
		if scanErr := rows.Scan(&mac, &cnt); scanErr != nil {
			return IntegrityCheck{Name: name, OK: false, Count: 1, Message: scanErr.Error()}
		}
		count++
		if len(samples) < 50 {
			samples = append(samples, map[string]interface{}{"mac": mac, "count": cnt})
		}
	}
	_ = rows.Err()

	ok := count == 0
	msg := ""
	if !ok {
		msg = "trusted_devices with unexpected memberships cardinality for kind=" + kind
	}
	return IntegrityCheck{Name: name, OK: ok, Count: count, Message: msg, Samples: samples}
}

func mkCheckQuery(db *sql.DB, name, baseQuery string, sampleLimit int, message string) IntegrityCheck {
	// Count
	countQuery := "SELECT COUNT(1) FROM (" + baseQuery + ")"
	var total int
	if err := db.QueryRow(countQuery).Scan(&total); err != nil {
		return IntegrityCheck{Name: name, OK: false, Count: 1, Message: err.Error()}
	}
	if total == 0 {
		return IntegrityCheck{Name: name, OK: true, Count: 0, Message: message}
	}

	// Samples
	sampleQuery := baseQuery + " LIMIT " + itoa(sampleLimit)
	rows, err := db.Query(sampleQuery)
	if err != nil {
		return IntegrityCheck{Name: name, OK: false, Count: total, Message: err.Error()}
	}
	defer rows.Close()

	cols, _ := rows.Columns()
	samples := make([]map[string]interface{}, 0, sampleLimit)
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if scanErr := rows.Scan(ptrs...); scanErr != nil {
			return IntegrityCheck{Name: name, OK: false, Count: total, Message: scanErr.Error()}
		}
		m := map[string]interface{}{}
		for i, c := range cols {
			m[c] = normalizeSQLValue(vals[i])
		}
		samples = append(samples, m)
	}

	return IntegrityCheck{Name: name, OK: false, Count: total, Message: message, Samples: samples}
}

func normalizeSQLValue(v interface{}) interface{} {
	switch t := v.(type) {
	case nil:
		return nil
	case []byte:
		return string(t)
	default:
		return t
	}
}

func loadTrustedMACSet(db *sql.DB) (map[string]struct{}, error) {
	rows, err := db.Query(`SELECT mac FROM trusted_devices`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var mac string
		if err := rows.Scan(&mac); err != nil {
			return nil, err
		}
		mac = strings.ToLower(strings.TrimSpace(mac))
		if mac == "" {
			continue
		}
		out[mac] = struct{}{}
	}
	return out, rows.Err()
}

func mkPingBlankIdentityCheck(db *sql.DB) IntegrityCheck {
	tables := []string{"device_ping_meta", "device_health", "ping_samples", "health_snapshots"}
	total := 0
	samples := make([]map[string]interface{}, 0, len(tables))

	for _, table := range tables {
		rows, err := db.Query("SELECT device_id FROM " + table)
		if err != nil {
			return IntegrityCheck{Name: "ping_blank_device_identity", OK: false, Count: 1, Message: err.Error()}
		}
		n := 0
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return IntegrityCheck{Name: "ping_blank_device_identity", OK: false, Count: 1, Message: err.Error()}
			}
			if strings.TrimSpace(id) == "" {
				n++
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return IntegrityCheck{Name: "ping_blank_device_identity", OK: false, Count: 1, Message: err.Error()}
		}
		_ = rows.Close()
		if n == 0 {
			continue
		}
		total += n
		samples = append(samples, map[string]interface{}{"table": table, "rows": n})
	}

	return IntegrityCheck{
		Name:    "ping_blank_device_identity",
		OK:      total == 0,
		Count:   total,
		Message: "monitoring tables must not contain empty or Unicode-whitespace-only device_id values",
		Samples: samples,
	}
}

func mkPingOrphanCheck(db *sql.DB, trustedSet map[string]struct{}, name, table string) IntegrityCheck {
	rows, err := db.Query("SELECT device_id FROM " + table)
	if err != nil {
		return IntegrityCheck{Name: name, OK: false, Count: 1, Message: err.Error()}
	}
	defer rows.Close()

	counts := map[string]int{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return IntegrityCheck{Name: name, OK: false, Count: 1, Message: err.Error()}
		}
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" {
			continue // reported separately by ping_blank_device_identity
		}
		counts[id]++
	}
	if err := rows.Err(); err != nil {
		return IntegrityCheck{Name: name, OK: false, Count: 1, Message: err.Error()}
	}

	totalRows := 0
	samples := make([]map[string]interface{}, 0, 50)
	for id, n := range counts {
		if _, ok := trustedSet[id]; ok {
			continue
		}
		totalRows += n
		if len(samples) < 50 {
			samples = append(samples, map[string]interface{}{"device_id": id, "rows": n})
		}
	}
	return IntegrityCheck{
		Name: name, OK: totalRows == 0, Count: totalRows,
		Message: "ping rows reference device IDs not found in trusted_devices", Samples: samples,
	}
}

func mkDuplicateSnapshotCheck(db *sql.DB) IntegrityCheck {
	rows, err := db.Query(`
        SELECT device_id, at, COUNT(*) AS cnt
          FROM health_snapshots
         GROUP BY device_id, at
        HAVING COUNT(*) > 1
        ORDER BY cnt DESC
    `)
	if err != nil {
		return IntegrityCheck{Name: "ping_duplicate_snapshot_bucket", OK: false, Count: 1, Message: err.Error()}
	}
	defer rows.Close()
	extras := 0
	samples := make([]map[string]interface{}, 0, 50)
	for rows.Next() {
		var id, at string
		var cnt int
		if err := rows.Scan(&id, &at, &cnt); err != nil {
			return IntegrityCheck{Name: "ping_duplicate_snapshot_bucket", OK: false, Count: 1, Message: err.Error()}
		}
		extras += cnt - 1
		if len(samples) < 50 {
			samples = append(samples, map[string]interface{}{"device_id": id, "at": at, "count": cnt})
		}
	}
	return IntegrityCheck{
		Name: "ping_duplicate_snapshot_bucket", OK: extras == 0, Count: extras,
		Message: "health_snapshots must contain at most one row per device/minute bucket", Samples: samples,
	}
}

func tableHasColumn(db *sql.DB, table, col string) bool {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name string
		var ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false
		}
		if name == col {
			return true
		}
	}
	return false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func itoa(n int) string {
	// small, avoids strconv import in this file
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	buf := [32]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + (n % 10))
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
