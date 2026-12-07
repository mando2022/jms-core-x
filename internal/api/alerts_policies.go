package api

import (
	"encoding/json"
	"net/http"

	"discoverypro/internal/alerts"
	"discoverypro/internal/trusted"
)

// Alert Policies Builder (Readiness only)
// These policies are stored in trusted.db and used to filter the readiness candidates.

func (s *Server) handleAlertPoliciesGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	trusted.DbMu.Lock()
	tdb := trusted.DB()
	trusted.DbMu.Unlock()
	if tdb == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "policy": alerts.DefaultPolicies(), "note": "trusted_db_not_ready"})
		return
	}

	pol, err := alerts.LoadPolicies(tdb)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "policy": pol})
}

func (s *Server) handleAlertPoliciesSet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var body struct {
		Policy alerts.AlertPolicies `json:"policy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_json"})
		return
	}

	trusted.DbMu.Lock()
	tdb := trusted.DB()
	trusted.DbMu.Unlock()
	if tdb == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}

	pol := body.Policy.Normalize()
	if err := alerts.SavePolicies(tdb, pol); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	json.NewEncoder(w).Encode(map[string]any{"ok": true, "policy": pol})
}
