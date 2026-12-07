package api

import (
	"encoding/json"
	"net/http"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/trusted"
)

// GET /api/audit/config
// Returns the effective audit config (env overrides DB).
func (s *Server) handleAuditConfigGet(w http.ResponseWriter, r *http.Request) {
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	cfg, _ := audit.EffectiveConfig(db)
	resp := map[string]any{
		"enabled":              cfg.Enabled,
		"retention_days":       cfg.RetentionDays,
		"purge_interval_hours": cfg.PurgeIntervalHours,
		"purge_on_start":       cfg.PurgeOnStart,
		"admin_enabled":        auditAdminEnabled(),
		"source":               cfg.Source,
		"generated_at":         time.Now().Format(time.RFC3339),
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": resp})
}

// PUT /api/admin/audit/config
// Updates DB-backed config (env still overrides).
// This route is only registered when AUDIT_ADMIN_ENABLED=1.
func (s *Server) handleAdminAuditConfigPut(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	type bodyT struct {
		Enabled            *bool `json:"enabled"`
		RetentionDays      *int  `json:"retention_days"`
		PurgeIntervalHours *int  `json:"purge_interval_hours"`
		PurgeOnStart       *bool `json:"purge_on_start"`
	}
	var b bodyT
	_ = json.NewDecoder(r.Body).Decode(&b)

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "db not ready"})
		return
	}
	cur, _ := audit.LoadDBConfig(db)
	if b.Enabled != nil {
		cur.Enabled = *b.Enabled
	}
	if b.RetentionDays != nil {
		cur.RetentionDays = *b.RetentionDays
	}
	if b.PurgeIntervalHours != nil {
		cur.PurgeIntervalHours = *b.PurgeIntervalHours
	}
	if b.PurgeOnStart != nil {
		cur.PurgeOnStart = *b.PurgeOnStart
	}
	if err := audit.UpdateDBConfig(db, cur); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
