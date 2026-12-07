package audit

import (
	"database/sql"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config is the effective audit configuration.
// Env vars override DB values.
// DB values are UI-administered (optional) and use a singleton row (id='default').
type Config struct {
	Enabled            bool
	RetentionDays      int
	PurgeIntervalHours int
	PurgeOnStart       bool
	Source             string // env | db | default
}

func parseBool(s string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "" {
		return def
	}
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func parseInt(s string, def int) int {
	v := strings.TrimSpace(s)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func clampInt(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// LoadDBConfig reads the singleton audit_config row.
// Returns defaults if the table/row isn't available.
func LoadDBConfig(db *sql.DB) (Config, error) {
	c := Config{Enabled: true, RetentionDays: 7, PurgeIntervalHours: 168, PurgeOnStart: false, Source: "default"}
	if db == nil {
		return c, nil
	}
	row := db.QueryRow(`SELECT enabled, retention_days, purge_interval_hours, purge_on_start FROM audit_config WHERE id='default' LIMIT 1`)
	var en, rd, ph, ps int
	if err := row.Scan(&en, &rd, &ph, &ps); err != nil {
		// If table missing or row missing, treat as defaults.
		return c, nil
	}
	c.Enabled = en != 0
	c.RetentionDays = clampInt(rd, 1, 365)
	c.PurgeIntervalHours = clampInt(ph, 1, 24*365)
	c.PurgeOnStart = ps != 0
	c.Source = "db"
	return c, nil
}

// EffectiveConfig merges env overrides with DB config.
func EffectiveConfig(db *sql.DB) (Config, error) {
	base, _ := LoadDBConfig(db)
	c := base
	src := base.Source

	// Env overrides (if set)
	if v := strings.TrimSpace(os.Getenv("AUDIT_ENABLED")); v != "" {
		c.Enabled = parseBool(v, c.Enabled)
		src = "env"
	}
	if v := strings.TrimSpace(os.Getenv("AUDIT_RETENTION_DAYS")); v != "" {
		c.RetentionDays = clampInt(parseInt(v, c.RetentionDays), 1, 365)
		src = "env"
	}
	if v := strings.TrimSpace(os.Getenv("AUDIT_PURGE_INTERVAL_HOURS")); v != "" {
		c.PurgeIntervalHours = clampInt(parseInt(v, c.PurgeIntervalHours), 1, 24*365)
		src = "env"
	}
	if v := strings.TrimSpace(os.Getenv("AUDIT_PURGE_ON_START")); v != "" {
		c.PurgeOnStart = parseBool(v, c.PurgeOnStart)
		src = "env"
	}
	c.Source = src
	return c, nil
}

// UpdateDBConfig writes the singleton audit_config row.
// This is best-effort: callers may ignore errors.
func UpdateDBConfig(db *sql.DB, c Config) error {
	if db == nil {
		return errors.New("db is nil")
	}
	_, err := db.Exec(`
		UPDATE audit_config
		SET enabled=?, retention_days=?, purge_interval_hours=?, purge_on_start=?, updated_at=?
		WHERE id='default'
	`, boolToInt(c.Enabled), clampInt(c.RetentionDays, 1, 365), clampInt(c.PurgeIntervalHours, 1, 24*365), boolToInt(c.PurgeOnStart), time.Now().Format(time.RFC3339))
	if err != nil {
		return err
	}
	// If row didn't exist for some reason, ensure it's present.
	_, _ = db.Exec(`
		INSERT OR IGNORE INTO audit_config (id, enabled, retention_days, purge_interval_hours, purge_on_start)
		VALUES ('default', ?, ?, ?, ?)
	`, boolToInt(c.Enabled), clampInt(c.RetentionDays, 1, 365), clampInt(c.PurgeIntervalHours, 1, 24*365), boolToInt(c.PurgeOnStart))
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Small cache to avoid DB reads on every Emit.
var (
	cacheMu     sync.Mutex
	cacheCfg    Config
	cacheLoaded time.Time
)

// CachedEffectiveEnabled returns whether audit is enabled, using env override if present.
// If env is not set, it consults DB at most once every 5 seconds.
func CachedEffectiveEnabled(db *sql.DB) bool {
	if v := strings.TrimSpace(os.Getenv("AUDIT_ENABLED")); v != "" {
		return parseBool(v, true)
	}
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if time.Since(cacheLoaded) < 5*time.Second {
		return cacheCfg.Enabled
	}
	cfg, _ := EffectiveConfig(db)
	cacheCfg = cfg
	cacheLoaded = time.Now()
	return cfg.Enabled
}
