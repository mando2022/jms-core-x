package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"discoverypro/internal/audit"
	"discoverypro/internal/trusted"
)

// Audit / Change History (Foundation)
// GET /api/audit?entity_type=trusted&entity_id=<id>&limit=50&offset=0
//
// Additive only: no UI dependency. Intended for later Dashboard & details panels.
func (s *Server) handleAuditList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	q := r.URL.Query()
	entityType := q.Get("entity_type")
	entityID := q.Get("entity_id")
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if limit == 0 {
		limit = 50
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()

	res, err := audit.List(db, audit.Query{
		EntityType: entityType,
		EntityID:   entityID,
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": res})
}
