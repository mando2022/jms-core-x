package pingx

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// sqliteDeviceIDWhitespaceChars mirrors the Unicode White_Space code points
// recognized by strings.TrimSpace. SQLite trim() otherwise removes only ASCII
// space by default, which would allow a whitespace-only identity such as U+2003
// EM SPACE through a direct SQL write.
const sqliteDeviceIDWhitespaceChars = "char(9)||char(10)||char(11)||char(12)||char(13)||char(32)||char(133)||char(160)||char(5760)||char(8192)||char(8193)||char(8194)||char(8195)||char(8196)||char(8197)||char(8198)||char(8199)||char(8200)||char(8201)||char(8202)||char(8232)||char(8233)||char(8239)||char(8287)||char(12288)"

func sqliteTrimDeviceIDExpr(expr string) string {
	return fmt.Sprintf("trim(COALESCE(%s, ''), %s)", expr, sqliteDeviceIDWhitespaceChars)
}

func sqliteNonBlankDeviceIDExpr(expr string) string {
	return "length(" + sqliteTrimDeviceIDExpr(expr) + ") > 0"
}

// InitSchema initializes all ping-related tables.
func InitSchema(db *sql.DB) error {
	stmts := []string{
		// ---- Device Ping Meta (source of truth per device)
		fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS device_ping_meta (
			device_id   TEXT NOT NULL PRIMARY KEY CHECK (%s),
			role        TEXT NOT NULL,
			group_id    TEXT NOT NULL DEFAULT '',
			parent_id   TEXT,
			policy_json TEXT NOT NULL DEFAULT '{}',
			priority    INTEGER,
			updated_at  TEXT NOT NULL DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_device_ping_meta_role ON device_ping_meta(role);
		CREATE INDEX IF NOT EXISTS idx_device_ping_meta_group ON device_ping_meta(group_id);
		`, sqliteNonBlankDeviceIDExpr("device_id")),
		// ---- Ping Policies (probe + optional role-based interval)
		`
		CREATE TABLE IF NOT EXISTS ping_policies (
			id          TEXT PRIMARY KEY,
			name        TEXT NOT NULL DEFAULT '',
			probe_json  TEXT NOT NULL DEFAULT '{}',
			priority    TEXT NOT NULL DEFAULT 'NORMAL',
			interval_ms INTEGER NOT NULL DEFAULT 0,
			is_default  INTEGER NOT NULL DEFAULT 0,
			updated_at  TEXT NOT NULL DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_ping_policies_priority ON ping_policies(priority);
		`,
		// ---- Ping Profiles (smart profile: global + byRole + groups)
		`
		CREATE TABLE IF NOT EXISTS ping_profiles (
			id           TEXT PRIMARY KEY,
			mode         TEXT NOT NULL,
			profile_json TEXT NOT NULL DEFAULT '{}',
			updated_at   TEXT NOT NULL DEFAULT (datetime('now'))
		);
		-- Ensure default row exists
		-- Ensure default row exists (explicit updated_at to support older DBs without DEFAULT)
		INSERT INTO ping_profiles(id, mode, profile_json, updated_at)
		SELECT 'default', 'smart', '{}', datetime('now')
		WHERE NOT EXISTS (SELECT 1 FROM ping_profiles WHERE id='default');
		`,
		// ---- Ping Samples (raw probe events)
		fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS ping_samples (
			device_id   TEXT NOT NULL CHECK (%s),
			probe_type  TEXT NOT NULL,
			success     INTEGER NOT NULL,
			latency_ms  REAL NOT NULL DEFAULT 0,
			error       TEXT NOT NULL DEFAULT '',
			at          TEXT NOT NULL DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_ping_samples_device_at ON ping_samples(device_id, at);
		`, sqliteNonBlankDeviceIDExpr("device_id")),
		// ---- Device Health (latest computed state per device)
		fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS device_health (
			device_id       TEXT NOT NULL PRIMARY KEY CHECK (%s),
			state           TEXT NOT NULL,
			confidence      INTEGER NOT NULL,
			since           TEXT NOT NULL,
			last_change     TEXT NOT NULL,
			avg_latency_ms  REAL NOT NULL DEFAULT 0,
			loss_rate       REAL NOT NULL DEFAULT 0,
			updated_at      TEXT NOT NULL DEFAULT (datetime('now'))
		);
		`, sqliteNonBlankDeviceIDExpr("device_id")),
		// Durable recovery markers retain short down/up transitions between UI polls.
		`CREATE TABLE IF NOT EXISTS device_recoveries(device_id TEXT PRIMARY KEY,recovered_at TEXT NOT NULL);
         CREATE TRIGGER IF NOT EXISTS uptime_recovery_transition AFTER UPDATE ON device_health
         WHEN OLD.state IN ('offline','likely_offline') AND NEW.state IN ('online','online_warning','degraded')
         BEGIN INSERT INTO device_recoveries(device_id,recovered_at)VALUES(NEW.device_id,NEW.updated_at) ON CONFLICT(device_id)DO UPDATE SET recovered_at=excluded.recovered_at;END;
         CREATE TRIGGER IF NOT EXISTS uptime_recovery_cleanup AFTER DELETE ON device_health BEGIN DELETE FROM device_recoveries WHERE device_id=OLD.device_id;END;`,
		// ---- Health Snapshots (timeline)
		fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS health_snapshots (
			device_id       TEXT NOT NULL CHECK (%s),
			confidence      INTEGER NOT NULL,
			state           TEXT NOT NULL,
			avg_latency_ms  REAL NOT NULL DEFAULT 0,
			loss_rate       REAL NOT NULL DEFAULT 0,
			at              TEXT NOT NULL DEFAULT (datetime('now'))
		);
		CREATE INDEX IF NOT EXISTS idx_health_snapshots_device_at ON health_snapshots(device_id, at);
		`, sqliteNonBlankDeviceIDExpr("device_id")),
		// ---- Ping Settings (feature flags)
		`
		CREATE TABLE IF NOT EXISTS ping_settings (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
		`,
		// ---- Alert Mutes (device-level)
		`
			CREATE TABLE IF NOT EXISTS alert_mutes (
				mac        TEXT PRIMARY KEY,
				mute_until TEXT NOT NULL,
				created_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			CREATE INDEX IF NOT EXISTS idx_alert_mutes_until ON alert_mutes(mute_until);
			`,
	}

	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("init ping schema failed: %w", err)
		}
	}

	// ---- P0-A identity migration: monitoring rows with an empty/whitespace-only
	// device identity are never valid. Remove legacy rows before any reader can
	// turn them into phantom health/alerts, then install triggers so older table
	// layouts (which cannot gain CHECK constraints via CREATE IF NOT EXISTS) are
	// protected as well.
	if err := migrateBlankDeviceIdentitySafety(db); err != nil {
		return fmt.Errorf("migrate blank monitoring identities failed: %w", err)
	}

	// ---- Integrity migration: health_snapshots is defined as one row per
	// (device_id, minute bucket). Older builds used plain INSERT and could
	// accumulate many rows for the same bucket. Keep the latest row per bucket,
	// then enforce the invariant at SQLite level.
	if err := migrateHealthSnapshotUniqueness(db); err != nil {
		return fmt.Errorf("migrate health_snapshots uniqueness failed: %w", err)
	}

	// ---- Best-effort migrations (do not fail if column already exists)
	// ping_policies older schemas might miss (name,is_default,updated_at,interval_ms).
	_, _ = db.Exec("ALTER TABLE ping_policies ADD COLUMN name TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE ping_policies ADD COLUMN is_default INTEGER NOT NULL DEFAULT 0")
	_, _ = db.Exec("ALTER TABLE ping_policies ADD COLUMN updated_at TEXT NOT NULL DEFAULT (datetime('now'))")
	_, _ = db.Exec("ALTER TABLE ping_policies ADD COLUMN interval_ms INTEGER NOT NULL DEFAULT 0")
	// Repair only the placeholder created by earlier versions. Existing
	// persisted roles and global preferences remain exactly as saved.
	seed, err := json.Marshal(DefaultSmartProfile())
	if err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE ping_profiles SET profile_json=?,updated_at=datetime('now')
		WHERE id='default' AND trim(profile_json) IN ('', '{}')`, string(seed)); err != nil {
		return fmt.Errorf("seed default monitoring profile: %w", err)
	}

	return nil
}

// migrateBlankDeviceIdentitySafety removes legacy monitoring rows that cannot
// be associated with a managed device and installs durable SQLite guards.
//
// This migration is intentionally narrow: only empty/whitespace-only identities
// are deleted. Non-empty historical device IDs are left untouched for normal
// orphan/inventory repair policy.
func migrateBlankDeviceIdentitySafety(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// v2 widens the SQLite invariant from ASCII whitespace to the complete
	// Unicode White_Space set used by strings.TrimSpace. Keep the v1 marker for
	// provenance, but require one v2 cleanup pass for existing databases.
	cleanupRequired := true
	var marker string
	markerErr := tx.QueryRow(`SELECT value FROM ping_settings WHERE key='schema_blank_device_identity_v2'`).Scan(&marker)
	if markerErr == nil && marker == "1" {
		cleanupRequired = false
	} else if markerErr != nil && markerErr != sql.ErrNoRows {
		return markerErr
	}

	tables := []string{"device_ping_meta", "ping_samples", "device_health", "health_snapshots"}
	for _, table := range tables {
		if cleanupRequired {
			q := "DELETE FROM " + table + " WHERE length(" + sqliteTrimDeviceIDExpr("device_id") + ") = 0"
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}

		// Recreate on every startup so an existing v1 ASCII-only trigger cannot
		// survive an upgrade and weaken direct-SQL protection.
		insertName := fmt.Sprintf("trg_%s_nonblank_device_id_insert", table)
		updateName := fmt.Sprintf("trg_%s_nonblank_device_id_update", table)
		if _, err := tx.Exec("DROP TRIGGER IF EXISTS " + insertName); err != nil {
			return err
		}
		if _, err := tx.Exec("DROP TRIGGER IF EXISTS " + updateName); err != nil {
			return err
		}

		insertTrigger := fmt.Sprintf(`
			CREATE TRIGGER %s
			BEFORE INSERT ON %s
			FOR EACH ROW
			WHEN NOT (%s)
			BEGIN
				SELECT RAISE(ABORT, 'blank device_id');
			END
		`, insertName, table, sqliteNonBlankDeviceIDExpr("NEW.device_id"))
		if _, err := tx.Exec(insertTrigger); err != nil {
			return err
		}

		updateTrigger := fmt.Sprintf(`
			CREATE TRIGGER %s
			BEFORE UPDATE OF device_id ON %s
			FOR EACH ROW
			WHEN NOT (%s)
			BEGIN
				SELECT RAISE(ABORT, 'blank device_id');
			END
		`, updateName, table, sqliteNonBlankDeviceIDExpr("NEW.device_id"))
		if _, err := tx.Exec(updateTrigger); err != nil {
			return err
		}
	}

	if cleanupRequired {
		if _, err := tx.Exec(`
			INSERT INTO ping_settings(key, value) VALUES('schema_blank_device_identity_v2', '1')
			ON CONFLICT(key) DO UPDATE SET value='1'
		`); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// migrateHealthSnapshotUniqueness repairs legacy duplicate minute-bucket rows
// and installs a durable uniqueness constraint. The latest rowid wins because
// it is the last state written for that exact bucket.
func migrateHealthSnapshotUniqueness(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		DELETE FROM health_snapshots
		 WHERE rowid NOT IN (
		       SELECT MAX(rowid)
		         FROM health_snapshots
		        GROUP BY device_id, at
		 )
	`); err != nil {
		return err
	}

	if _, err := tx.Exec(`
		CREATE UNIQUE INDEX IF NOT EXISTS ux_health_snapshots_device_at
		ON health_snapshots(device_id, at)
	`); err != nil {
		return err
	}

	return tx.Commit()
}
