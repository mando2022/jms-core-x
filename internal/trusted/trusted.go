package trusted

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/appdata"
	"discoverypro/internal/maintenance"

	_ "modernc.org/sqlite"
)

var (
	db       *sql.DB
	dbOnce   sync.Once
	dbInitMu sync.Mutex

	DbMu sync.Mutex

	// Legacy add/update endpoints predate mandatory Role+Location membership.
	// They may still update an already-valid Managed device, but must never be
	// able to create a new device that bypasses the V2 onboarding invariants.
	ErrLegacyCreateRequiresV2     = errors.New("legacy_create_requires_upsert_v2")
	ErrManagedMembershipInvariant = errors.New("managed_membership_invariant_violation")
	ErrDeviceActionInProgress     = errors.New("device_action_in_progress")
)

// DB returns the database handle
func DB() *sql.DB {
	return db
}

// CloseDB closes the process-wide trusted database handle. It is safe to call
// during application shutdown and is also used by tests that point Core-X at a
// temporary data directory. Resetting dbOnce allows a later InitDB call to open
// the database for a new lifecycle instead of retaining a closed handle.
func CloseDB() error {
	dbInitMu.Lock()
	defer dbInitMu.Unlock()

	if db == nil {
		dbOnce = sync.Once{}
		return nil
	}
	err := db.Close()
	db = nil
	dbOnce = sync.Once{}
	return err
}

// =======================
// Group & Device Models
// =======================

type GroupInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
	Priority    string `json:"priority"`
	Kind        string `json:"kind"`
}

type DeviceInfo struct {
	MAC       string `json:"mac"`
	IPv4      string `json:"ipv4"`
	Name      string `json:"name"`
	DType     string `json:"dtype"`
	Comment   string `json:"comment"`
	FirstSeen string `json:"first_seen"`
	LastSeen  string `json:"last_seen"`

	// backward compatibility (Old UI)
	GroupName string `json:"group"`

	// new multi-group support
	Groups []GroupInfo `json:"groups"`

	//— Resolver output
	EffectivePriority string `json:"effective_priority"`
}

func trustedSQLiteDSN(path string) string {
	clean := filepath.Clean(path)
	slash := filepath.ToSlash(clean)
	if vol := filepath.VolumeName(clean); vol != "" && !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := &url.URL{Scheme: "file", Path: slash}
	q := u.Query()
	// P0 Integration REV3: apply the SQLite concurrency policy to every
	// database/sql connection, not only whichever pooled connection happens
	// to execute a one-shot PRAGMA. WAL lets readers coexist with the durable
	// notification writer; busy_timeout absorbs short writer contention on
	// Windows instead of turning it into SQLITE_BUSY storms.
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(ON)")
	u.RawQuery = q.Encode()
	return u.String()
}

// Init DB
func InitDB() error {
	dbInitMu.Lock()
	defer dbInitMu.Unlock()

	var err error
	dbOnce.Do(func() {
		layout, prepErr := appdata.Prepare()
		if prepErr != nil {
			err = prepErr
			return
		}
		if mkErr := os.MkdirAll(layout.DataDir, 0755); mkErr != nil {
			err = mkErr
			return
		}

		trustedPath := filepath.Join(layout.DataDir, "trusted.db")
		db, err = sql.Open("sqlite", trustedSQLiteDSN(trustedPath))
		if err != nil {
			return
		}

		_, err = db.Exec(`
            CREATE TABLE IF NOT EXISTS trusted_devices (
                mac TEXT PRIMARY KEY,
                ipv4 TEXT,
                name TEXT,
                dtype TEXT,
                comment TEXT,
                first_seen TEXT,
                last_seen TEXT,
                group_name TEXT
            );
        `)
		if err != nil {
			return
		}

		// جدول الجروبات
		_, err = db.Exec(`
           CREATE TABLE IF NOT EXISTS groups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    color TEXT NOT NULL DEFAULT '#1e90ff',
    description TEXT,
    priority TEXT NOT NULL DEFAULT 'NORMAL',
    group_type TEXT NOT NULL DEFAULT 'tag',
    role_id TEXT,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

        `)

		if err != nil {
			return
		}
		// B2-1: safe migration - add priority column if missing (ignore error if already exists)
		_, _ = db.Exec(`
            ALTER TABLE groups
            ADD COLUMN priority TEXT NOT NULL DEFAULT 'NORMAL'
        `)
		// B2-2: safe migration - add group_type column if missing
		_, _ = db.Exec(`
    ALTER TABLE groups
    ADD COLUMN group_type TEXT NOT NULL DEFAULT 'tag'
`)

		// B2-3: safe migration - add role_id column if missing
		_, _ = db.Exec(`
    ALTER TABLE groups
    ADD COLUMN role_id TEXT
`)
		// ---- Ping Policies ----
		_, err = db.Exec(`
            CREATE TABLE IF NOT EXISTS ping_policies (
                id TEXT PRIMARY KEY,
                name TEXT NOT NULL,
                interval_ms INTEGER NOT NULL,
                priority TEXT NOT NULL,
                probe_json TEXT NOT NULL,
                is_default INTEGER NOT NULL DEFAULT 0,
                created_at DATETIME DEFAULT CURRENT_TIMESTAMP
            );
        `)
		if err != nil {
			return
		}

		// B2-4: safe migration - add policy_id column if missing
		_, _ = db.Exec(`
            ALTER TABLE groups
            ADD COLUMN policy_id TEXT
        `)

		// B2-5: safe migration - add created_at column if missing
		_, _ = db.Exec(`
            ALTER TABLE groups
            ADD COLUMN created_at DATETIME DEFAULT CURRENT_TIMESTAMP
        `)
		// B2-6: safe migration - add updated_at column if missing
		_, _ = db.Exec(`
            ALTER TABLE groups
            ADD COLUMN updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
        `)
		// B2-7: backfill timestamps if empty (ignore if columns not present)
		_, _ = db.Exec(`
            UPDATE groups SET created_at = CURRENT_TIMESTAMP
            WHERE created_at IS NULL OR created_at = ''
        `)
		_, _ = db.Exec(`
            UPDATE groups SET updated_at = CURRENT_TIMESTAMP
            WHERE updated_at IS NULL OR updated_at = ''
        `)

		// ---- Seed default ping policies ----
		_, _ = db.Exec(`
            INSERT OR IGNORE INTO ping_policies (id, name, interval_ms, priority, probe_json, is_default)
            VALUES
                ('ap_main', 'AP Main', 30000, 'HIGH', '{"type":"icmp"}', 1),
                ('ap_secondary', 'AP Secondary', 60000, 'MED', '{"type":"icmp"}', 1),
                ('station_main', 'Station Main', 60000, 'MED', '{"type":"icmp"}', 1),
                ('station_secondary', 'Station Secondary', 120000, 'LOW', '{"type":"icmp"}', 1),
                ('server', 'Server', 20000, 'HIGH', '{"type":"icmp+tcp"}', 1),
                ('client', 'Client', 120000, 'LOW', '{"type":"icmp"}', 1);
        `)

		// ---- Topology Links (Locations Tree) ----
		// This table represents zone-to-zone dependencies (uplinks) between location groups.
		// It is intentionally medium-agnostic (wired/wireless/mixed). Medium can be added later as metadata.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS topology_links (
				id TEXT PRIMARY KEY,
				from_location_id TEXT NOT NULL,
				to_location_id TEXT NOT NULL,
				upstream_device_mac TEXT,
				downstream_device_mac TEXT,
				priority INTEGER NOT NULL DEFAULT 1,
				enabled INTEGER NOT NULL DEFAULT 1,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_topology_links_from ON topology_links(from_location_id);
			CREATE INDEX IF NOT EXISTS idx_topology_links_to ON topology_links(to_location_id);
			CREATE INDEX IF NOT EXISTS idx_topology_links_enabled ON topology_links(enabled);
		`)
		if err != nil {
			return
		}

		// ---- Device Topology Links (Device Graph for Network Map) ----
		// Additive: device-level edges independent of location graph constraints.
		// Used by /api/dashboard/technology so edits to trusted device upstream/downstream
		// affect the device map even when devices are in the same location.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS device_topology_links (
				id TEXT PRIMARY KEY,
				upstream_device_mac TEXT NOT NULL,
				downstream_device_mac TEXT NOT NULL,
				priority INTEGER NOT NULL DEFAULT 1,
				enabled INTEGER NOT NULL DEFAULT 1,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_device_topology_links_up ON device_topology_links(upstream_device_mac);
			CREATE INDEX IF NOT EXISTS idx_device_topology_links_down ON device_topology_links(downstream_device_mac);
			CREATE INDEX IF NOT EXISTS idx_device_topology_links_enabled ON device_topology_links(enabled);
		`)
		if err != nil {
			return
		}

		// ---- Topology Geo Metadata (additive; presentation only) ----
		// Coordinates never participate in dependency reasoning or reboot ordering.
		// They are used only by the dual Network Map (schematic + geographic).
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS topology_location_geo (
				location_id TEXT PRIMARY KEY,
				latitude REAL NOT NULL,
				longitude REAL NOT NULL,
				source TEXT NOT NULL DEFAULT 'manual',
				updated_at TEXT NOT NULL
			);
			CREATE TABLE IF NOT EXISTS topology_device_geo (
				mac TEXT PRIMARY KEY,
				latitude REAL NOT NULL,
				longitude REAL NOT NULL,
				source TEXT NOT NULL DEFAULT 'manual',
				updated_at TEXT NOT NULL
			);
		`)
		if err != nil {
			return
		}

		// ---- Global KV Settings (shared across modules) ----
		// Used by automation (Phase 4.x) and other lightweight feature flags.

		// ---- Audit Log (Change History) ----
		// Foundation table for immutable change history across Trusted / Groups / Technology.
		// Additive only: does not affect any existing flows.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS audit_log (
				id TEXT PRIMARY KEY,
				entity_type TEXT NOT NULL,
				entity_id TEXT NOT NULL,
				action TEXT NOT NULL,
				before_json TEXT,
				after_json TEXT,
				meta_json TEXT,
				created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			);
			CREATE INDEX IF NOT EXISTS idx_audit_entity ON audit_log(entity_type, entity_id);
			CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_log(created_at);
		`)
		if err != nil {
			return
		}

		// ---- Managed Device Action history ----
		// Credential storage lives only in the V3 group defaults/device override
		// tables below. The legacy device_action_credentials table is migration-only
		// and is never created for a clean V1.8 database.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS device_action_history (
				id TEXT PRIMARY KEY,
				mac TEXT NOT NULL,
				action TEXT NOT NULL,
				profile TEXT NOT NULL DEFAULT '',
				method_id TEXT NOT NULL DEFAULT '',
				method_type TEXT NOT NULL DEFAULT '',
				transport TEXT NOT NULL DEFAULT '',
				requested_by TEXT,
				requested_at TEXT NOT NULL,
				completed_at TEXT,
				status TEXT NOT NULL,
				verification TEXT,
				pre_uptime_sec INTEGER,
				post_uptime_sec INTEGER,
				detail TEXT,
				batch_id TEXT
			);
			CREATE INDEX IF NOT EXISTS idx_device_action_history_mac_at ON device_action_history(mac, requested_at DESC);
			CREATE INDEX IF NOT EXISTS idx_device_action_history_batch ON device_action_history(batch_id);
		`)
		if err != nil {
			return
		}
		// Upgrade history rows created by the earlier SmartManagedReboot candidate.
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN method_id TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN method_type TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN transport TEXT NOT NULL DEFAULT ''`)

		// ---- Core-X Device Action Engine V3 ----
		// Capabilities belong to the existing Firmware groups; per-device rows only
		// contain credential overrides. Batch state is durable so a backend restart
		// can report an interrupted operation instead of losing its position.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS group_action_capabilities (
				group_id TEXT NOT NULL,
				action TEXT NOT NULL,
				enabled INTEGER NOT NULL DEFAULT 1,
				capability_json TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				PRIMARY KEY(group_id, action)
			);
			CREATE TABLE IF NOT EXISTS group_action_credentials (
				group_id TEXT NOT NULL,
				action TEXT NOT NULL,
				username_mode TEXT NOT NULL DEFAULT 'none',
				username_value TEXT NOT NULL DEFAULT '',
				password_mode TEXT NOT NULL DEFAULT 'none',
				password_enc TEXT NOT NULL DEFAULT '',
				transport TEXT NOT NULL DEFAULT 'https',
				updated_at TEXT NOT NULL,
				PRIMARY KEY(group_id, action)
			);
			CREATE TABLE IF NOT EXISTS device_action_credential_overrides (
				mac TEXT NOT NULL,
				action TEXT NOT NULL,
				username_mode TEXT NOT NULL DEFAULT 'inherit',
				username_value TEXT NOT NULL DEFAULT '',
				password_mode TEXT NOT NULL DEFAULT 'inherit',
				password_enc TEXT NOT NULL DEFAULT '',
				transport_mode TEXT NOT NULL DEFAULT 'inherit',
				transport TEXT NOT NULL DEFAULT 'https',
				updated_at TEXT NOT NULL,
				PRIMARY KEY(mac, action)
			);
			CREATE TABLE IF NOT EXISTS device_action_ssh_host_keys (
				mac TEXT PRIMARY KEY,
				host_key_sha256 TEXT NOT NULL,
				first_seen TEXT NOT NULL,
				last_seen TEXT NOT NULL
			);
			CREATE TABLE IF NOT EXISTS device_action_batches (
				id TEXT PRIMARY KEY,
				action TEXT NOT NULL,
				source TEXT NOT NULL DEFAULT 'manual',
				requested_by TEXT,
				requested_at TEXT NOT NULL,
				started_at TEXT,
				finished_at TEXT,
				state TEXT NOT NULL,
				order_mode TEXT NOT NULL,
				total_items INTEGER NOT NULL DEFAULT 0,
				current_index INTEGER NOT NULL DEFAULT 0,
				options_json TEXT,
				detail TEXT
			);
			CREATE TABLE IF NOT EXISTS device_action_batch_items (
				id TEXT PRIMARY KEY,
				batch_id TEXT NOT NULL,
				position INTEGER NOT NULL,
				mac TEXT NOT NULL,
				state TEXT NOT NULL,
				ready INTEGER NOT NULL DEFAULT 0,
				preflight_json TEXT,
				job_id TEXT,
				started_at TEXT,
				completed_at TEXT,
				detail TEXT
			);
			CREATE INDEX IF NOT EXISTS idx_action_batch_items_batch_pos ON device_action_batch_items(batch_id, position);
			CREATE INDEX IF NOT EXISTS idx_action_batches_state ON device_action_batches(state, requested_at DESC);
		`)
		if err != nil {
			return
		}

		// ---- Core-X V2.0 automation hardening ----
		// Durable reservations prevent Manual/Auto/Single actions from overlapping.
		// Reconcile queue decouples inventory saves from transient Monitoring failures.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS device_action_reservations (
				mac TEXT PRIMARY KEY,
				action TEXT NOT NULL,
				owner_type TEXT NOT NULL,
				owner_id TEXT NOT NULL,
				reserved_at TEXT NOT NULL,
				expires_at TEXT NOT NULL
			);
			CREATE INDEX IF NOT EXISTS idx_action_reservations_owner ON device_action_reservations(owner_id);
			CREATE TABLE IF NOT EXISTS device_action_https_cert_keys (
				mac TEXT PRIMARY KEY,
				cert_sha256 TEXT NOT NULL,
				first_seen TEXT NOT NULL,
				last_seen TEXT NOT NULL
			);
			CREATE TABLE IF NOT EXISTS device_reconcile_queue (
				mac TEXT PRIMARY KEY,
				kind TEXT NOT NULL,
				last_error TEXT NOT NULL DEFAULT '',
				attempts INTEGER NOT NULL DEFAULT 0,
				next_attempt_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			);
			CREATE TABLE IF NOT EXISTS auto_action_occurrences (
				schedule_key TEXT NOT NULL,
				scheduled_for TEXT NOT NULL,
				state TEXT NOT NULL,
				batch_id TEXT NOT NULL DEFAULT '',
				last_error TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				PRIMARY KEY(schedule_key, scheduled_for)
			);
		`)
		if err != nil {
			return
		}
		_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS ux_action_batch_items_batch_position ON device_action_batch_items(batch_id, position)`)
		_, _ = db.Exec(`ALTER TABLE device_action_batches ADD COLUMN cancel_requested INTEGER NOT NULL DEFAULT 0`)
		_, _ = db.Exec(`ALTER TABLE device_action_batches ADD COLUMN success_count INTEGER NOT NULL DEFAULT 0`)
		_, _ = db.Exec(`ALTER TABLE device_action_batches ADD COLUMN error_count INTEGER NOT NULL DEFAULT 0`)
		_, _ = db.Exec(`ALTER TABLE device_action_batches ADD COLUMN blocked_count INTEGER NOT NULL DEFAULT 0`)
		_, _ = db.Exec(`ALTER TABLE device_action_batches ADD COLUMN plan_hash TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN device_name TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN ip_at_request TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN firmware_group_id TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN firmware_group_name TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE device_action_history ADD COLUMN capability_updated_at TEXT NOT NULL DEFAULT ''`)

		// ---- Audit Config (UI-managed; Optional) ----
		// Singleton config row that allows UI/admin to manage retention behavior.
		// Env vars still override these values.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS audit_config (
				id TEXT PRIMARY KEY,
				enabled INTEGER NOT NULL DEFAULT 1,
				retention_days INTEGER NOT NULL DEFAULT 7,
				purge_interval_hours INTEGER NOT NULL DEFAULT 168,
				purge_on_start INTEGER NOT NULL DEFAULT 0,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			);
		`)
		if err != nil {
			return
		}
		_, _ = db.Exec(`
			INSERT OR IGNORE INTO audit_config (id, enabled, retention_days, purge_interval_hours, purge_on_start)
			VALUES ('default', 1, 7, 168, 0);
		`)
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS settings (
				key TEXT PRIMARY KEY,
				value TEXT NOT NULL
			);
		`)
		if err != nil {
			return
		}

		// ---- Notifications (Foundation; Beta-gated at API/UI) ----
		// This is a global notifications model (no users/RBAC yet).
		// Channels/events can be extended later (Telegram/Email/TV).
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS notification_settings (
				id TEXT PRIMARY KEY,
				enabled INTEGER NOT NULL DEFAULT 0,
				channel TEXT NOT NULL,
				event_type TEXT NOT NULL,
				scope_type TEXT NOT NULL DEFAULT 'all',
				scope_group_id TEXT,
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
			);
			CREATE INDEX IF NOT EXISTS idx_notification_settings_event ON notification_settings(event_type);
			CREATE INDEX IF NOT EXISTS idx_notification_settings_scope ON notification_settings(scope_type, scope_group_id);
		`)
		if err != nil {
			return
		}

		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS notification_events (
				id TEXT PRIMARY KEY,
				event_type TEXT NOT NULL,
				payload_json TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'new',
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP
			);
			CREATE INDEX IF NOT EXISTS idx_notification_events_status ON notification_events(status);
		`)
		if err != nil {
			return
		}

		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS notification_inbox (
				id TEXT PRIMARY KEY,
				title TEXT NOT NULL,
				body TEXT NOT NULL,
				severity TEXT NOT NULL DEFAULT 'info',
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
				read_at DATETIME
			);
			CREATE INDEX IF NOT EXISTS idx_notification_inbox_read ON notification_inbox(read_at);
			CREATE INDEX IF NOT EXISTS idx_notification_inbox_created ON notification_inbox(created_at);
		`)
		if err != nil {
			return
		}

		// ---- Notifications: Telegram channel (Global) ----
		// Optional external channel config (no users/RBAC yet).
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS notification_telegram_config (
				id TEXT PRIMARY KEY,
				enabled INTEGER NOT NULL DEFAULT 0,
				bot_token TEXT,
				chat_ids_json TEXT NOT NULL DEFAULT '[]',
				message_template_created TEXT NOT NULL DEFAULT '',
				message_template_resolved TEXT NOT NULL DEFAULT '',
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
			);
		`)
		if err != nil {
			return
		}

		// Safe migrations: templates columns (ignore error if already exists)
		_, _ = db.Exec(`ALTER TABLE notification_telegram_config ADD COLUMN message_template_created TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE notification_telegram_config ADD COLUMN message_template_resolved TEXT NOT NULL DEFAULT ''`)

		// Delivery receipt log. In P0-D this is the successful-destination ledger
		// used by the durable queue so a Telegram retry does not resend to chats
		// that already accepted the same event.
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS notification_delivery_log (
				delivery_key TEXT PRIMARY KEY,
				channel TEXT NOT NULL,
				event_type TEXT NOT NULL,
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP
			);
			CREATE INDEX IF NOT EXISTS idx_notification_delivery_channel ON notification_delivery_log(channel);
			CREATE INDEX IF NOT EXISTS idx_notification_delivery_event ON notification_delivery_log(event_type);
		`)
		if err != nil {
			return
		}

		// ---- P0-D: durable notification event/outbox ----
		// notification_events existed as an unused foundation table. Keep it and
		// extend it in-place so old databases remain compatible. The event is the
		// durable source record; notification_deliveries tracks channel work.
		_, _ = db.Exec(`ALTER TABLE notification_events ADD COLUMN dedupe_key TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE notification_events ADD COLUMN severity TEXT NOT NULL DEFAULT 'info'`)
		_, _ = db.Exec(`ALTER TABLE notification_events ADD COLUMN title TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE notification_events ADD COLUMN body TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE notification_events ADD COLUMN incident_id TEXT NOT NULL DEFAULT ''`)
		_, _ = db.Exec(`ALTER TABLE notification_events ADD COLUMN updated_at DATETIME`)
		_, err = db.Exec(`
			CREATE UNIQUE INDEX IF NOT EXISTS idx_notification_events_dedupe
			ON notification_events(dedupe_key) WHERE dedupe_key <> '';
			CREATE INDEX IF NOT EXISTS idx_notification_events_created
			ON notification_events(created_at);

			CREATE TABLE IF NOT EXISTS notification_deliveries (
				id TEXT PRIMARY KEY,
				event_id TEXT NOT NULL,
				channel TEXT NOT NULL,
				destination TEXT NOT NULL DEFAULT 'global',
				dedupe_key TEXT NOT NULL UNIQUE,
				status TEXT NOT NULL DEFAULT 'pending',
				attempts INTEGER NOT NULL DEFAULT 0,
				next_attempt_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				last_error TEXT NOT NULL DEFAULT '',
				created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				delivered_at DATETIME,
				FOREIGN KEY(event_id) REFERENCES notification_events(id) ON DELETE CASCADE
			);
			CREATE INDEX IF NOT EXISTS idx_notification_deliveries_due
			ON notification_deliveries(status, next_attempt_at);
			CREATE INDEX IF NOT EXISTS idx_notification_deliveries_event
			ON notification_deliveries(event_id);
			CREATE INDEX IF NOT EXISTS idx_notification_deliveries_channel_due
			ON notification_deliveries(channel,status,datetime(next_attempt_at));
			CREATE INDEX IF NOT EXISTS idx_notification_receipts_channel_key
			ON notification_delivery_log(channel,delivery_key);

			CREATE TABLE IF NOT EXISTS notification_source_receipts (
				source_event_id TEXT PRIMARY KEY,
				source_type TEXT NOT NULL,
				processed_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			);

			CREATE TABLE IF NOT EXISTS notification_loop_state (
				mac TEXT PRIMARY KEY,
				state TEXT NOT NULL DEFAULT 'unknown',
				detail TEXT NOT NULL DEFAULT '',
				incident_id TEXT NOT NULL DEFAULT '',
				generation INTEGER NOT NULL DEFAULT 0,
				first_seen_at DATETIME,
				last_seen_at DATETIME,
				transitioned_at DATETIME,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			);
		`)
		if err != nil {
			return
		}

		// Existing deployments had only incident_created / incident_resolved.
		// Inherit those choices for loop transitions once, without overriding an
		// administrator who already created explicit loop rules.
		_, _ = db.Exec(`
			INSERT INTO notification_settings(id, enabled, channel, event_type, scope_type, scope_group_id, created_at, updated_at)
			SELECT 'builtin_loop_started_' || src.channel, MAX(src.enabled), src.channel, 'loop_started', 'all', NULL, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
			FROM notification_settings src
			WHERE src.event_type='incident_created' AND src.scope_type='all'
			  AND NOT EXISTS (SELECT 1 FROM notification_settings x WHERE x.channel=src.channel AND x.event_type='loop_started' AND x.scope_type='all')
			GROUP BY src.channel;
		`)
		_, _ = db.Exec(`
			INSERT INTO notification_settings(id, enabled, channel, event_type, scope_type, scope_group_id, created_at, updated_at)
			SELECT 'builtin_loop_cleared_' || src.channel, MAX(src.enabled), src.channel, 'loop_cleared', 'all', NULL, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
			FROM notification_settings src
			WHERE src.event_type='incident_resolved' AND src.scope_type='all'
			  AND NOT EXISTS (SELECT 1 FROM notification_settings x WHERE x.channel=src.channel AND x.event_type='loop_cleared' AND x.scope_type='all')
			GROUP BY src.channel;
		`)
		// جدول ربط الأجهزة بالجروبات (many-to-many)
		_, err = db.Exec(`
            CREATE TABLE IF NOT EXISTS device_group_memberships (
                mac TEXT NOT NULL,
                group_id TEXT NOT NULL,
                kind TEXT NOT NULL,
                created_at TEXT NOT NULL,
                PRIMARY KEY (mac, group_id)
            );
            CREATE INDEX IF NOT EXISTS idx_dgm_mac_kind ON device_group_memberships(mac, kind);
            CREATE INDEX IF NOT EXISTS idx_dgm_group_id ON device_group_memberships(group_id);
        `)
		if err != nil {
			return
		}

		// ---- Managed inventory integrity guards ----
		// Existing duplicate IPs are reported by the Integrity API rather than
		// guessed/reassigned. These triggers prevent any new conflict at DB level.
		_, err = db.Exec(`
			CREATE TRIGGER IF NOT EXISTS trg_trusted_ipv4_unique_insert
			BEFORE INSERT ON trusted_devices
			WHEN NEW.ipv4 IS NOT NULL AND TRIM(NEW.ipv4) <> ''
			 AND EXISTS (SELECT 1 FROM trusted_devices WHERE ipv4 = NEW.ipv4)
			BEGIN
				SELECT RAISE(ABORT, 'ipv4_conflict');
			END;

			CREATE TRIGGER IF NOT EXISTS trg_trusted_ipv4_unique_update
			BEFORE UPDATE OF ipv4 ON trusted_devices
			WHEN NEW.ipv4 IS NOT NULL AND TRIM(NEW.ipv4) <> ''
			 AND EXISTS (SELECT 1 FROM trusted_devices WHERE ipv4 = NEW.ipv4 AND mac <> OLD.mac)
			BEGIN
				SELECT RAISE(ABORT, 'ipv4_conflict');
			END;
		`)
		if err != nil {
			return
		}

		// V2.0.1 membership invariants at the persistence boundary. API validation
		// remains useful for friendly errors, but legacy/direct writers cannot
		// create semantic corruption anymore.
		_, err = db.Exec(`
			DROP TRIGGER IF EXISTS trg_membership_validate_insert;
			CREATE TRIGGER trg_membership_validate_insert
			BEFORE INSERT ON device_group_memberships
			BEGIN
				SELECT CASE WHEN lower(NEW.kind) NOT IN ('role','location','firmware','tag')
					THEN RAISE(ABORT, 'unsupported_membership_kind') END;
				SELECT CASE WHEN NOT EXISTS (
					SELECT 1 FROM trusted_devices d WHERE lower(replace(d.mac,'-',':'))=lower(replace(NEW.mac,'-',':'))
				) THEN RAISE(ABORT, 'membership_device_not_found') END;
				SELECT CASE WHEN NOT EXISTS (
					SELECT 1 FROM groups g WHERE g.id=NEW.group_id
				) THEN RAISE(ABORT, 'membership_group_not_found') END;
				SELECT CASE WHEN EXISTS (
					SELECT 1 FROM groups g WHERE g.id=NEW.group_id AND lower(COALESCE(g.group_type,''))<>lower(NEW.kind)
				) THEN RAISE(ABORT, 'membership_kind_mismatch') END;
				SELECT CASE WHEN lower(NEW.kind) IN ('role','location','firmware') AND EXISTS (
					SELECT 1 FROM device_group_memberships m
					WHERE lower(replace(m.mac,'-',':'))=lower(replace(NEW.mac,'-',':'))
					  AND lower(m.kind)=lower(NEW.kind)
					  AND m.group_id<>NEW.group_id
				) THEN RAISE(ABORT, 'membership_cardinality_violation') END;
			END;

			DROP TRIGGER IF EXISTS trg_membership_validate_update;
			CREATE TRIGGER trg_membership_validate_update
			BEFORE UPDATE OF mac,group_id,kind ON device_group_memberships
			BEGIN
				SELECT CASE WHEN lower(NEW.kind) NOT IN ('role','location','firmware','tag')
					THEN RAISE(ABORT, 'unsupported_membership_kind') END;
				SELECT CASE WHEN NOT EXISTS (
					SELECT 1 FROM trusted_devices d WHERE lower(replace(d.mac,'-',':'))=lower(replace(NEW.mac,'-',':'))
				) THEN RAISE(ABORT, 'membership_device_not_found') END;
				SELECT CASE WHEN NOT EXISTS (
					SELECT 1 FROM groups g WHERE g.id=NEW.group_id
				) THEN RAISE(ABORT, 'membership_group_not_found') END;
				SELECT CASE WHEN EXISTS (
					SELECT 1 FROM groups g WHERE g.id=NEW.group_id AND lower(COALESCE(g.group_type,''))<>lower(NEW.kind)
				) THEN RAISE(ABORT, 'membership_kind_mismatch') END;
				SELECT CASE WHEN lower(NEW.kind) IN ('role','location','firmware') AND EXISTS (
					SELECT 1 FROM device_group_memberships m
					WHERE lower(replace(m.mac,'-',':'))=lower(replace(NEW.mac,'-',':'))
					  AND lower(m.kind)=lower(NEW.kind)
					  AND m.group_id<>NEW.group_id
					  AND NOT (lower(replace(m.mac,'-',':'))=lower(replace(OLD.mac,'-',':')) AND m.group_id=OLD.group_id)
				) THEN RAISE(ABORT, 'membership_cardinality_violation') END;
			END;
		`)
		if err != nil {
			return
		}

		// Same-database lifecycle cleanup. Ping DB cleanup is orchestrated by the
		// API because ping.db is a separate SQLite database.
		_, err = db.Exec(`
			DROP TRIGGER IF EXISTS trg_trusted_delete_cleanup;
			CREATE TRIGGER trg_trusted_delete_cleanup
			AFTER DELETE ON trusted_devices
			BEGIN
				DELETE FROM device_action_credential_overrides WHERE lower(mac) = lower(OLD.mac);
				DELETE FROM device_action_ssh_host_keys WHERE lower(mac) = lower(OLD.mac);
				DELETE FROM device_action_https_cert_keys WHERE lower(mac) = lower(OLD.mac);
				DELETE FROM device_action_reservations WHERE lower(mac) = lower(OLD.mac);
				DELETE FROM device_reconcile_queue WHERE lower(mac) = lower(OLD.mac);
				DELETE FROM device_group_memberships WHERE lower(mac) = lower(OLD.mac);
				DELETE FROM device_topology_links
				 WHERE lower(upstream_device_mac) = lower(OLD.mac)
				    OR lower(downstream_device_mac) = lower(OLD.mac);
				UPDATE topology_links SET upstream_device_mac = NULL
				 WHERE lower(COALESCE(upstream_device_mac,'')) = lower(OLD.mac);
				UPDATE topology_links SET downstream_device_mac = NULL
				 WHERE lower(COALESCE(downstream_device_mac,'')) = lower(OLD.mac);
			END;
		`)
		if err != nil {
			return
		}

		err = maintenance.Init(db)
	})

	return err
}

// Validation
func IsValidMAC(mac string) bool {
	if mac == "" {
		return false
	}
	_, err := net.ParseMAC(mac)
	return err == nil
}

func IsValidIPv4(ip string) bool {
	return net.ParseIP(ip) != nil && !strings.Contains(ip, ":")
}

func IsMACExists(mac string) (bool, error) {
	DbMu.Lock()
	defer DbMu.Unlock()

	row := db.QueryRow(`SELECT mac FROM trusted_devices WHERE mac = ?`, mac)
	var found string
	err := row.Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func IsIPExists(ip string) (bool, error) {
	DbMu.Lock()
	defer DbMu.Unlock()

	row := db.QueryRow(`SELECT ipv4 FROM trusted_devices WHERE ipv4 = ?`, ip)
	var found string
	err := row.Scan(&found)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// FindIPConflict returns the MAC currently owning ip when it belongs to a
// different managed device. It never guesses which device should win.
func FindIPConflict(ip, currentMAC string) (string, error) {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return "", errors.New("trusted DB not initialized")
	}
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "", nil
	}
	row := db.QueryRow(`
		SELECT mac FROM trusted_devices
		 WHERE ipv4 = ? AND lower(mac) <> lower(?)
		 LIMIT 1
	`, ip, strings.TrimSpace(currentMAC))
	var mac string
	if err := row.Scan(&mac); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return mac, nil
}

// Add or Update
func AddOrUpdate(dev DeviceInfo) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return errors.New("trusted DB not initialized")
	}

	dev.MAC = strings.TrimSpace(dev.MAC)
	if dev.MAC == "" {
		return errors.New("MAC is required")
	}
	if !IsValidMAC(dev.MAC) {
		return errors.New("Invalid MAC format")
	}
	if !IsValidIPv4(dev.IPv4) {
		return errors.New("Invalid IPv4 format")
	}

	// The legacy endpoint has no Role/Location input. Creating through it would
	// bypass the V2 Managed-device invariant, so it may only update an existing
	// device that already has exactly one Role and one Location membership.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var existingMAC string
	err = tx.QueryRow(`SELECT mac FROM trusted_devices WHERE lower(mac)=lower(?)`, dev.MAC).Scan(&existingMAC)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLegacyCreateRequiresV2
	}
	if err != nil {
		return err
	}

	for _, kind := range []string{"role", "location"} {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM device_group_memberships WHERE lower(mac)=lower(?) AND lower(kind)=?`, existingMAC, kind).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("%w: %s", ErrManagedMembershipInvariant, kind)
		}
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	_, err = tx.Exec(`
		UPDATE trusted_devices
		SET ipv4=?, name=?, dtype=?, comment=?, last_seen=?, group_name=?
		WHERE lower(mac)=lower(?)
	`, dev.IPv4, dev.Name, dev.DType, dev.Comment, now, dev.GroupName, existingMAC)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Remove trusted
func Remove(mac string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	mac = strings.TrimSpace(mac)
	if mac == "" {
		return errors.New("MAC is required")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = tx.Exec(`DELETE FROM device_action_reservations WHERE lower(mac)=lower(?) AND expires_at<=?`, mac, now)
	var active int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM device_action_reservations WHERE lower(mac)=lower(?) AND expires_at>?`, mac, now).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return ErrDeviceActionInProgress
	}
	if _, err := tx.Exec(`DELETE FROM trusted_devices WHERE lower(mac)=lower(?)`, mac); err != nil {
		return err
	}
	return tx.Commit()
}

// Update comment
func UpdateComment(mac string, comment string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`UPDATE trusted_devices SET comment = ? WHERE mac = ?`, comment, mac)
	return err
}

// Clear group
func ClearGroup(name string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	if strings.TrimSpace(name) == "" {
		return nil
	}
	_, err := db.Exec(`UPDATE trusted_devices SET group_name = '' WHERE group_name = ?`, name)
	return err
}

// groub
func UpdateGroup(mac, group string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return errors.New("trusted DB not initialized")
	}

	_, err := db.Exec(`
        UPDATE trusted_devices
        SET group_name = ?
        WHERE mac = ?
    `, group, mac)

	return err
}

// Get all trusted
func GetAll() ([]DeviceInfo, error) {
	DbMu.Lock()
	defer DbMu.Unlock()

	if db == nil {
		return nil, errors.New("trusted DB not initialized")
	}

	rows, err := db.Query(`
        SELECT mac, ipv4, name, dtype, comment, first_seen, last_seen, group_name
        FROM trusted_devices
    `)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []DeviceInfo
	for rows.Next() {
		var d DeviceInfo
		if err := rows.Scan(
			&d.MAC,
			&d.IPv4,
			&d.Name,
			&d.DType,
			&d.Comment,
			&d.FirstSeen,
			&d.LastSeen,
			&d.GroupName,
		); err != nil {
			return nil, err
		}

		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range list {
		d := &list[i]

		// Load memberships + group details (many-to-many)
		gRows, err := db.Query(`
            SELECT g.id, g.name, g.color, g.description, g.priority, g.group_type
            FROM device_group_memberships m
            JOIN groups g ON g.id = m.group_id
            WHERE m.mac = ?
            ORDER BY m.created_at
        `, d.MAC)
		if err != nil {
			return nil, err
		}

		var gs []GroupInfo
		// Enforce single Location membership at read-time to prevent duplicate location chips.
		// Rule: keep the last location by created_at (query is ordered by m.created_at).
		var lastLocation *GroupInfo
		for gRows.Next() {
			var gi GroupInfo
			if err := gRows.Scan(
				&gi.ID,
				&gi.Name,
				&gi.Color,
				&gi.Description,
				&gi.Priority,
				&gi.Kind,
			); err != nil {
				gRows.Close()
				return nil, err
			}

			if gi.Kind == "location" {
				// keep only the most recent location
				cpy := gi
				lastLocation = &cpy
				continue
			}
			gs = append(gs, gi)
		}
		if lastLocation != nil {
			gs = append(gs, *lastLocation)
		}
		if err := gRows.Err(); err != nil {
			gRows.Close()
			return nil, err
		}
		gRows.Close()

		d.Groups = gs
		d.EffectivePriority = ResolveEffectivePriorityFromGroups(d.Groups)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return list, nil
}

// GetByMAC returns a single trusted device with its memberships (best-effort).
// Additive helper used by audit/change history.
func GetByMAC(mac string) (*DeviceInfo, map[string][]string, error) {
	DbMu.Lock()
	defer DbMu.Unlock()
	if db == nil {
		return nil, nil, errors.New("trusted DB not initialized")
	}
	mac = strings.TrimSpace(strings.ToLower(mac))
	if mac == "" {
		return nil, nil, errors.New("missing_mac")
	}

	row := db.QueryRow(`
		SELECT mac, ipv4, name, dtype, comment, first_seen, last_seen, group_name
		FROM trusted_devices WHERE lower(mac)=lower(?)
	`, mac)
	var d DeviceInfo
	if err := row.Scan(&d.MAC, &d.IPv4, &d.Name, &d.DType, &d.Comment, &d.FirstSeen, &d.LastSeen, &d.GroupName); err != nil {
		return nil, nil, err
	}

	// Memberships: kind -> []group_id (ordered by created_at)
	mem := map[string][]string{}
	rows, err := db.Query(`
		SELECT lower(m.kind), m.group_id
		FROM device_group_memberships m
		WHERE lower(m.mac)=lower(?)
		ORDER BY m.created_at
	`, d.MAC)
	if err != nil {
		return &d, mem, nil
	}
	defer rows.Close()
	for rows.Next() {
		var kind, gid string
		if err := rows.Scan(&kind, &gid); err != nil {
			continue
		}
		kind = strings.ToLower(strings.TrimSpace(kind))
		gid = strings.TrimSpace(gid)
		if kind == "" || gid == "" {
			continue
		}
		mem[kind] = append(mem[kind], gid)
	}
	return &d, mem, nil
}
