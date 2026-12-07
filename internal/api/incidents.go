package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"discoverypro/internal/incidents"
	"discoverypro/internal/trusted"
)

// Incident Engine (Phase 2) - minimal endpoints, no users/RBAC yet.

func (s *Server) handleIncidentsList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	limit := 200
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	items, err := incidents.List(db, status, limit)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "items": items})
}

func (s *Server) handleIncidentsGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	it, events, entities, err := incidents.Get(db, id)
	if err != nil {
		code := http.StatusBadRequest
		if err == incidents.ErrNotFound {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "incident": it, "events": events, "entities": entities})
}

func (s *Server) handleIncidentsCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body incidents.CreateRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	it, created, err := incidents.Create(db, body)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Best-effort (BETA): emit in-app notification when an incident is actually created.
	notificationsEmitIncidentCreated(db, it, created)
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "incident": it, "created": created})
}

func (s *Server) handleIncidentsAck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	it, changed, err := incidents.Ack(db, body.ID)
	if err != nil {
		code := http.StatusBadRequest
		if err == incidents.ErrNotFound {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "incident": it, "changed": changed})
}

func (s *Server) handleIncidentsResolve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	it, changed, err := incidents.Resolve(db, body.ID)
	if err != nil {
		code := http.StatusBadRequest
		if err == incidents.ErrNotFound {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Best-effort (BETA): emit only for the actual lifecycle transition. A repeated
	// Resolve is a no-op and must not duplicate recovery notifications.
	if changed {
		notificationsEmitIncidentResolved(db, it)
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "incident": it, "changed": changed})
}

func (s *Server) handleIncidentsComment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	it, err := incidents.Comment(db, body.ID, body.Message)
	if err != nil {
		code := http.StatusBadRequest
		if err == incidents.ErrNotFound {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "incident": it})
}
