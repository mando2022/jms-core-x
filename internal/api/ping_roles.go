package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"discoverypro/internal/trusted"
)

type pingRoleRow struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IntervalMs int    `json:"interval_ms"`
	Priority   string `json:"priority"`
	ProbeJSON  string `json:"probe_json"`
	IsDefault  bool   `json:"is_default"`
}

type pingRolePatchReq struct {
	ID         string  `json:"id"`
	Name       *string `json:"name,omitempty"`
	IntervalMs *int    `json:"interval_ms,omitempty"`
	Priority   *string `json:"priority,omitempty"`
	ProbeJSON  *string `json:"probe_json,omitempty"`
	IsDefault  *bool   `json:"is_default,omitempty"`
}

// handleRoles provides a strict, safe contract for editing ping roles (ping_policies).
// It updates BOTH trusted DB (source for orchestration) and ping DB (source for RoleIntervals).
//
// Methods:
// - GET: list roles
// - PATCH: patch a role by whitelisted fields only (no overwrite)
func (p *PingV2) handleRoles(w http.ResponseWriter, r *http.Request) {
	if !p.requireReady(w) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		p.handleRolesList(w, r)
		return
	case http.MethodPatch:
		p.handleRolesPatch(w, r)
		return
	default:
		http.Error(w, "method_not_allowed", http.StatusMethodNotAllowed)
		return
	}
}

func (p *PingV2) handleRolesList(w http.ResponseWriter, r *http.Request) {
	trusted.DbMu.Lock()
	rows, err := trusted.DB().Query(`
		SELECT id, name, interval_ms, priority, probe_json, is_default
		FROM ping_policies
		ORDER BY name ASC
	`)
	trusted.DbMu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	defer rows.Close()

	out := []pingRoleRow{}
	for rows.Next() {
		var rr pingRoleRow
		var isDef int
		if err := rows.Scan(&rr.ID, &rr.Name, &rr.IntervalMs, &rr.Priority, &rr.ProbeJSON, &isDef); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		rr.IsDefault = isDef != 0
		out = append(out, rr)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (p *PingV2) handleRolesPatch(w http.ResponseWriter, r *http.Request) {
	var req pingRolePatchReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid_json", 400)
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		http.Error(w, "missing_id", 400)
		return
	}

	set := []string{}
	args := []any{}

	if req.Name != nil {
		v := strings.TrimSpace(*req.Name)
		if v == "" {
			http.Error(w, "invalid_name", 400)
			return
		}
		set = append(set, "name=?")
		args = append(args, v)
	}
	if req.IntervalMs != nil {
		v := *req.IntervalMs
		if v <= 0 {
			http.Error(w, "invalid_interval_ms", 400)
			return
		}
		set = append(set, "interval_ms=?")
		args = append(args, v)
	}
	if req.Priority != nil {
		v := strings.ToUpper(strings.TrimSpace(*req.Priority))
		if v != "" && v != "HIGH" && v != "MED" && v != "LOW" {
			http.Error(w, "invalid_priority", 400)
			return
		}
		set = append(set, "priority=?")
		args = append(args, v)
	}
	if req.ProbeJSON != nil {
		v := strings.TrimSpace(*req.ProbeJSON)
		if v == "" {
			http.Error(w, "invalid_probe_json", 400)
			return
		}
		if !json.Valid([]byte(v)) {
			http.Error(w, "probe_json_not_valid_json", 400)
			return
		}
		var probe map[string]any
		if err := json.Unmarshal([]byte(v), &probe); err != nil {
			http.Error(w, "probe_json_not_valid_json", 400)
			return
		}
		if ports, ok := probe["tcpPorts"].([]any); ok {
			for _, item := range ports {
				n, ok := item.(float64)
				if !ok || int(n) < 1 || int(n) > 65535 {
					http.Error(w, "invalid_tcp_port", 400)
					return
				}
			}
		}
		if n, ok := probe["httpTimeoutMs"].(float64); ok && (int(n) < 0 || int(n) > 10000) {
			http.Error(w, "invalid_http_timeout_ms", 400)
			return
		}
		set = append(set, "probe_json=?")
		args = append(args, v)
	}
	if req.IsDefault != nil {
		val := 0
		if *req.IsDefault {
			val = 1
		}
		set = append(set, "is_default=?")
		args = append(args, val)
	}

	if len(set) == 0 {
		http.Error(w, "no_fields", 400)
		return
	}
	args = append(args, req.ID)

	q := "UPDATE ping_policies SET " + strings.Join(set, ", ") + " WHERE id=?"

	// 1) Update trusted DB (orchestration source)
	trusted.DbMu.Lock()
	_, err := trusted.DB().Exec(q, args...)
	trusted.DbMu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// 2) Mirror update into ping DB (RoleIntervals source)
	if PingDB != nil && PingDB.SQL != nil {
		_, _ = PingDB.SQL.Exec(q, args...)
		if PingDB.GetBoolSetting("use_role_intervals", false) && p.Engine != nil {
			p.Engine.LoadProfileFromDB()
		}
	}

	// Existing managed devices cache their effective probe policy in
	// device_ping_meta. Re-run orchestration so policy edits take effect now, not
	// only after a future re-add/edit of each device. Invalid legacy devices are
	// skipped individually; one bad record must not block the policy update.
	if devs, listErr := trusted.GetAll(); listErr == nil {
		for _, d := range devs {
			ms, mErr := trusted.ListMembershipsByMAC(d.MAC)
			if mErr != nil {
				continue
			}
			ids := make([]string, 0, len(ms))
			for _, m := range ms {
				ids = append(ids, m.GroupID)
			}
			_ = ApplyTrustedMembershipOrchestration(d.MAC, ids)
		}
		if p.Engine != nil {
			_, _ = p.refreshFromTrusted()
		}
	}

	w.WriteHeader(http.StatusNoContent)
}
