package api

import (
	"database/sql"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/trusted"
)

func parseBoolEnv(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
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

func parseIntEnv(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// startAuditRetentionLoop runs an optional purge loop for audit_log.
// It is best-effort and must never crash the server.
//
// Config precedence:
// 1) Env (if set)
// 2) DB singleton audit_config row (UI/admin managed)
// 3) Defaults
//
// Env overrides (optional):
// - AUDIT_ENABLED
// - AUDIT_RETENTION_DAYS
// - AUDIT_PURGE_INTERVAL_HOURS
// - AUDIT_PURGE_ON_START
func (s *Server) startAuditRetentionLoop() {
	batchSize := parseIntEnv("AUDIT_PURGE_BATCH", 2000)

	loadEffective := func() (audit.Config, *sql.DB) {
		trusted.DbMu.Lock()
		db := trusted.DB()
		trusted.DbMu.Unlock()
		cfg, _ := audit.EffectiveConfig(db)
		// allow env to override even if EffectiveConfig already applied (kept for backward compat)
		cfg.Enabled = parseBoolEnv("AUDIT_ENABLED", cfg.Enabled)
		cfg.RetentionDays = parseIntEnv("AUDIT_RETENTION_DAYS", cfg.RetentionDays)
		cfg.PurgeIntervalHours = parseIntEnv("AUDIT_PURGE_INTERVAL_HOURS", cfg.PurgeIntervalHours)
		cfg.PurgeOnStart = parseBoolEnv("AUDIT_PURGE_ON_START", cfg.PurgeOnStart)
		return cfg, db
	}

	purge := func(reason string) {
		defer func() {
			if r := recover(); r != nil {
				log.Println("audit retention panic recovered:", r)
			}
		}()
		cfg, db := loadEffective()
		if !cfg.Enabled {
			return
		}
		if db == nil {
			return
		}
		if cfg.RetentionDays <= 0 {
			return
		}
		cutoff := time.Now().Add(-time.Duration(cfg.RetentionDays) * 24 * time.Hour)
		deleted, err := audit.PurgeOlderThan(db, cutoff, batchSize)
		if err != nil {
			log.Println("audit purge error (", reason, "):", err)
			return
		}
		if deleted > 0 {
			log.Println("audit purged", deleted, "rows (", reason, ")")
		}
	}

	go func() {
		var cfg audit.Config
		if !s.controlPlane.withRead(func() { cfg, _ = loadEffective() }) {
			cfg = audit.Config{}
		}
		if cfg.Enabled && cfg.PurgeOnStart {
			s.controlPlane.withRead(func() { purge("startup") })
		}
		interval := time.Duration(cfg.PurgeIntervalHours) * time.Hour
		if interval <= 0 {
			interval = 168 * time.Hour
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for range t.C {
			// refresh interval in case admin changed it.
			if !s.controlPlane.withRead(func() { cfg, _ = loadEffective() }) {
				continue
			}
			if !cfg.Enabled {
				continue
			}
			s.controlPlane.withRead(func() { purge("scheduled") })
		}
	}()
}
