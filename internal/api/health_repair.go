package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"discoverypro/internal/trusted"
)

// RepairRequest is an explicit, opt-in repair operation.
// Additive-only: it does not run automatically.
type RepairRequest struct {
	FixKindMismatch bool `json:"fix_kind_mismatch"`
	// FixOrphanMemberships removes memberships whose group_id does not exist in groups.
	FixOrphanMemberships       bool `json:"fix_orphan_memberships"`
	FixOrphanDeviceMemberships bool `json:"fix_orphan_device_memberships"`
	FixOrphanPingData          bool `json:"fix_orphan_ping_data"`
	FixDuplicateSnapshots      bool `json:"fix_duplicate_snapshots"`
	DryRun                     bool `json:"dry_run"`
	SampleLimit                int  `json:"sample_limit"`
}

type RepairResult struct {
	GeneratedAt string                   `json:"generated_at"`
	OK          bool                     `json:"ok"`
	Applied     bool                     `json:"applied"`
	Name        string                   `json:"name"`
	Affected    int64                    `json:"affected"`
	Message     string                   `json:"message,omitempty"`
	Samples     []map[string]interface{} `json:"samples,omitempty"`
}

func (s *Server) handleHealthRepair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	db := trusted.DB()
	if db == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "trusted db not initialized"})
		return
	}

	req := RepairRequest{DryRun: true, SampleLimit: 50}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if req.SampleLimit <= 0 || req.SampleLimit > 200 {
		req.SampleLimit = 50
	}

	// Explicit, opt-in repairs.
	// Additive-only: require selecting exactly one repair operation.
	if b2i(req.FixKindMismatch)+b2i(req.FixOrphanMemberships)+b2i(req.FixOrphanDeviceMemberships)+b2i(req.FixOrphanPingData)+b2i(req.FixDuplicateSnapshots) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "select exactly one repair operation",
		})
		return
	}

	var (
		res *RepairResult
		err error
	)
	switch {
	case req.FixKindMismatch:
		res, err = repairMembershipKindMismatch(db, req.DryRun, req.SampleLimit)
	case req.FixOrphanMemberships:
		res, err = repairOrphanMemberships(db, req.DryRun, req.SampleLimit)
	case req.FixOrphanDeviceMemberships:
		res, err = repairOrphanDeviceMemberships(db, req.DryRun, req.SampleLimit)
	case req.FixOrphanPingData:
		res, err = repairOrphanPingData(db, req.DryRun, req.SampleLimit)
	case req.FixDuplicateSnapshots:
		res, err = repairDuplicateSnapshots(req.DryRun, req.SampleLimit)
	}
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func repairOrphanMemberships(db *sql.DB, dryRun bool, sampleLimit int) (*RepairResult, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Samples BEFORE applying changes.
	sampleQuery := `
        SELECT dgm.mac AS mac, dgm.group_id AS group_id, dgm.kind AS kind, dgm.created_at AS created_at
          FROM device_group_memberships dgm
         WHERE NOT EXISTS (SELECT 1 FROM groups g WHERE g.id = dgm.group_id)
         LIMIT ` + itoa(sampleLimit)

	rows, err := tx.Query(sampleQuery)
	if err != nil {
		return nil, err
	}
	cols, _ := rows.Columns()
	samples := make([]map[string]interface{}, 0, sampleLimit)
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if scanErr := rows.Scan(ptrs...); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		m := map[string]interface{}{}
		for i, c := range cols {
			m[c] = normalizeSQLValue(vals[i])
		}
		samples = append(samples, m)
	}
	_ = rows.Close()

	var affected int64
	if dryRun {
		countQ := `SELECT COUNT(1)
                    FROM device_group_memberships dgm
                   WHERE NOT EXISTS (SELECT 1 FROM groups g WHERE g.id = dgm.group_id)`
		if err := tx.QueryRow(countQ).Scan(&affected); err != nil {
			return nil, err
		}
	} else {
		delQ := `DELETE FROM device_group_memberships
                  WHERE NOT EXISTS (SELECT 1 FROM groups g WHERE g.id = device_group_memberships.group_id)`
		r, execErr := tx.Exec(delQ)
		if execErr != nil {
			return nil, execErr
		}
		affected, _ = r.RowsAffected()
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	msg := "removed orphan memberships (device_group_memberships rows whose group_id is missing from groups)"
	if dryRun {
		msg = "dry-run: would remove orphan memberships (device_group_memberships rows whose group_id is missing from groups)"
	}
	return &RepairResult{
		GeneratedAt: time.Now().Format(time.RFC3339),
		OK:          true,
		Applied:     !dryRun,
		Name:        "memberships_orphan_group",
		Affected:    affected,
		Message:     msg,
		Samples:     samples,
	}, nil
}

func repairMembershipKindMismatch(db *sql.DB, dryRun bool, sampleLimit int) (*RepairResult, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Collect samples BEFORE applying changes.
	sampleQuery := `
        SELECT dgm.mac AS mac, dgm.group_id AS group_id, dgm.kind AS membership_kind, g.group_type AS group_type
          FROM device_group_memberships dgm
          JOIN groups g ON g.id = dgm.group_id
         WHERE COALESCE(g.group_type,'') <> COALESCE(dgm.kind,'')
         LIMIT ` + itoa(sampleLimit)

	rows, err := tx.Query(sampleQuery)
	if err != nil {
		return nil, err
	}
	cols, _ := rows.Columns()
	samples := make([]map[string]interface{}, 0, sampleLimit)
	for rows.Next() {
		vals := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if scanErr := rows.Scan(ptrs...); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		m := map[string]interface{}{}
		for i, c := range cols {
			m[c] = normalizeSQLValue(vals[i])
		}
		samples = append(samples, m)
	}
	_ = rows.Close()

	// Apply repair (or just count in dry-run).
	var affected int64
	if dryRun {
		// Count mismatches
		countQ := `SELECT COUNT(1)
                    FROM device_group_memberships dgm
                    JOIN groups g ON g.id = dgm.group_id
                   WHERE COALESCE(g.group_type,'') <> COALESCE(dgm.kind,'')`
		if err := tx.QueryRow(countQ).Scan(&affected); err != nil {
			return nil, err
		}
	} else {
		// Validate the projected repaired state before mutating anything. Updating a
		// mismatched row must never create multiple Role/Location/Firmware memberships.
		var conflictMAC, conflictKind string
		var conflictCount int
		conflictErr := tx.QueryRow(`
			SELECT dgm.mac, lower(g.group_type), COUNT(*)
			  FROM device_group_memberships dgm
			  JOIN groups g ON g.id=dgm.group_id
			 WHERE lower(g.group_type) IN ('role','location','firmware')
			 GROUP BY dgm.mac, lower(g.group_type)
			HAVING COUNT(*) > 1
			 LIMIT 1`).Scan(&conflictMAC, &conflictKind, &conflictCount)
		if conflictErr == nil {
			return nil, fmt.Errorf("repair_would_violate_cardinality:%s:%s:%d", conflictMAC, conflictKind, conflictCount)
		}
		if conflictErr != sql.ErrNoRows {
			return nil, conflictErr
		}

		// Update membership.kind to match groups.group_type only after projected
		// invariants have passed.
		upd := `
            UPDATE device_group_memberships
               SET kind = (SELECT g.group_type FROM groups g WHERE g.id = device_group_memberships.group_id)
             WHERE EXISTS (
                   SELECT 1
                     FROM groups g
                    WHERE g.id = device_group_memberships.group_id
                      AND COALESCE(g.group_type,'') <> COALESCE(device_group_memberships.kind,'')
             )`
		r, execErr := tx.Exec(upd)
		if execErr != nil {
			return nil, execErr
		}
		affected, _ = r.RowsAffected()
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	msg := "repaired device_group_memberships.kind to match groups.group_type"
	if dryRun {
		msg = "dry-run: would repair device_group_memberships.kind to match groups.group_type"
	}
	return &RepairResult{
		GeneratedAt: time.Now().Format(time.RFC3339),
		OK:          true,
		Applied:     !dryRun,
		Name:        "memberships_kind_mismatch",
		Affected:    affected,
		Message:     msg,
		Samples:     samples,
	}, nil
}

func repairOrphanDeviceMemberships(db *sql.DB, dryRun bool, sampleLimit int) (*RepairResult, error) {
	q := `SELECT dgm.mac, dgm.group_id, dgm.kind
            FROM device_group_memberships dgm
            LEFT JOIN trusted_devices td ON lower(td.mac)=lower(dgm.mac)
           WHERE td.mac IS NULL`
	rows, err := db.Query(q + ` LIMIT ` + itoa(sampleLimit))
	if err != nil {
		return nil, err
	}
	samples := []map[string]interface{}{}
	for rows.Next() {
		var mac, gid, kind string
		if err := rows.Scan(&mac, &gid, &kind); err != nil {
			rows.Close()
			return nil, err
		}
		samples = append(samples, map[string]interface{}{"mac": mac, "group_id": gid, "kind": kind})
	}
	rows.Close()
	var affected int64
	if dryRun {
		if err := db.QueryRow(`SELECT COUNT(*) FROM device_group_memberships dgm LEFT JOIN trusted_devices td ON lower(td.mac)=lower(dgm.mac) WHERE td.mac IS NULL`).Scan(&affected); err != nil {
			return nil, err
		}
	} else {
		r, err := db.Exec(`DELETE FROM device_group_memberships WHERE NOT EXISTS (SELECT 1 FROM trusted_devices td WHERE lower(td.mac)=lower(device_group_memberships.mac))`)
		if err != nil {
			return nil, err
		}
		affected, _ = r.RowsAffected()
	}
	msg := "removed memberships for devices not found in trusted_devices"
	if dryRun {
		msg = "dry-run: would remove memberships for devices not found in trusted_devices"
	}
	return &RepairResult{GeneratedAt: time.Now().Format(time.RFC3339), OK: true, Applied: !dryRun, Name: "memberships_orphan_device", Affected: affected, Message: msg, Samples: samples}, nil
}

func repairOrphanPingData(trustedDB *sql.DB, dryRun bool, sampleLimit int) (*RepairResult, error) {
	if PingDB == nil || PingDB.SQL == nil {
		return nil, sql.ErrConnDone
	}
	trustedSet, err := loadTrustedMACSet(trustedDB)
	if err != nil {
		return nil, err
	}
	rows, err := PingDB.SQL.Query(`SELECT lower(device_id) AS device_id FROM device_ping_meta UNION SELECT lower(device_id) FROM device_health UNION SELECT lower(device_id) FROM ping_samples UNION SELECT lower(device_id) FROM health_snapshots`)
	if err != nil {
		return nil, err
	}
	ids := []string{}
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if _, ok := trustedSet[id]; ok || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	rows.Close()
	samples := []map[string]interface{}{}
	for i, id := range ids {
		if i >= sampleLimit {
			break
		}
		samples = append(samples, map[string]interface{}{"device_id": id})
	}
	if !dryRun {
		for _, id := range ids {
			if err := PingDB.DeleteDeviceData(id); err != nil {
				return nil, err
			}
		}
		if PingV2Global != nil {
			_, _ = PingV2Global.refreshFromTrusted()
		}
	}
	msg := "removed ping state/history for device IDs not found in trusted_devices"
	if dryRun {
		msg = "dry-run: would remove ping state/history for device IDs not found in trusted_devices"
	}
	return &RepairResult{GeneratedAt: time.Now().Format(time.RFC3339), OK: true, Applied: !dryRun, Name: "ping_orphan_device", Affected: int64(len(ids)), Message: msg, Samples: samples}, nil
}

func repairDuplicateSnapshots(dryRun bool, sampleLimit int) (*RepairResult, error) {
	if PingDB == nil || PingDB.SQL == nil {
		return nil, sql.ErrConnDone
	}
	chk := mkDuplicateSnapshotCheck(PingDB.SQL)
	samples := chk.Samples
	if len(samples) > sampleLimit {
		samples = samples[:sampleLimit]
	}
	if !dryRun && chk.Count > 0 {
		tx, err := PingDB.SQL.Begin()
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`DELETE FROM health_snapshots WHERE rowid NOT IN (SELECT MAX(rowid) FROM health_snapshots GROUP BY device_id, at)`); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ux_health_snapshots_device_at ON health_snapshots(device_id, at)`); err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
	}
	msg := "deduplicated health snapshot minute buckets"
	if dryRun {
		msg = "dry-run: would deduplicate health snapshot minute buckets"
	}
	return &RepairResult{GeneratedAt: time.Now().Format(time.RFC3339), OK: true, Applied: !dryRun, Name: "ping_duplicate_snapshot_bucket", Affected: int64(chk.Count), Message: msg, Samples: samples}, nil
}
