package api

import (
	"encoding/json"
	"net/http"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/trusted"
)

type auditPurgeRequest struct {
	RetentionDays int  `json:"retention_days"`
	DryRun        bool `json:"dry_run"`
}

// POST /api/admin/audit/purge
// Body: {"retention_days": 7, "dry_run": false}
func (s *Server) handleAdminAuditPurge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !auditAdminEnabled() {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "admin disabled"})
		return
	}

	var req auditPurgeRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.RetentionDays <= 0 {
		req.RetentionDays = parseIntEnv("AUDIT_RETENTION_DAYS", 7)
	}
	batchSize := parseIntEnv("AUDIT_PURGE_BATCH", 2000)
	cutoff := time.Now().Add(-time.Duration(req.RetentionDays) * 24 * time.Hour)

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "deleted": 0})
		return
	}

	if req.DryRun {
		n, err := audit.CountOlderThan(db, cutoff)
		if err != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "would_delete": n, "retention_days": req.RetentionDays})
		return
	}

	deleted, err := audit.PurgeOlderThan(db, cutoff, batchSize)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "deleted": deleted, "retention_days": req.RetentionDays})
}

// POST /api/admin/audit/clear
// Body: {"dry_run": true}
func (s *Server) handleAdminAuditClear(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !auditAdminEnabled() {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "admin disabled"})
		return
	}

	var req struct {
		DryRun bool `json:"dry_run"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "deleted": 0})
		return
	}

	if req.DryRun {
		row := db.QueryRow("SELECT COUNT(1) FROM audit_log")
		var n int
		_ = row.Scan(&n)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "would_delete": n})
		return
	}

	batchSize := parseIntEnv("AUDIT_PURGE_BATCH", 2000)
	deleted, err := audit.ClearAll(db, batchSize)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "deleted": deleted})
}
