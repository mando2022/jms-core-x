package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"discoverypro/internal/settings"
	"discoverypro/internal/trusted"
)

// Automation (Incidents) settings API.
// This powers the small Settings UI so operators can enable/disable automation safely
// without manually editing trusted.db.

type autoIncidentsSettings struct {
	AutoCreateEnabled         bool `json:"auto_create_enabled"`
	AutoResolveEnabled        bool `json:"auto_resolve_enabled"`
	AutoCreateCriticalMinutes int  `json:"auto_create_critical_minutes"`
	AutoMinOpenMinutes        int  `json:"auto_min_open_minutes"`
	AutoEvalIntervalSeconds   int  `json:"auto_eval_interval_seconds"`

	// Phase 4.3 flap protection (OFF by default)
	FlapCooldownEnabled         bool `json:"flap_cooldown_enabled"`
	FlapDebounceEnabled         bool `json:"flap_debounce_enabled"`
	CooldownAfterResolveMinutes int  `json:"cooldown_after_resolve_minutes"`
	DebounceMinutes             int  `json:"debounce_minutes"`
}

func (s *Server) handleAutoIncidentsSettings(w http.ResponseWriter, r *http.Request) {
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		http.Error(w, "db not ready", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodGet:
		critical := s.getIntSetting(db, settingAutoCreateCriticalMins, 5, 1, 120)
		st := autoIncidentsSettings{
			AutoCreateEnabled:           settings.GetBool(db, settingAutoCreateEnabled, false),
			AutoResolveEnabled:          settings.GetBool(db, settingAutoResolveEnabled, false),
			AutoCreateCriticalMinutes:   critical,
			AutoMinOpenMinutes:          s.getIntSetting(db, settingAutoMinOpenMins, 5, 1, 1440),
			AutoEvalIntervalSeconds:     s.getAutoEvalIntervalSeconds(),
			FlapCooldownEnabled:         settings.GetBool(db, settingFlapCooldownEnabled, false),
			FlapDebounceEnabled:         settings.GetBool(db, settingFlapDebounceEnabled, false),
			CooldownAfterResolveMinutes: s.getIntSetting(db, settingFlapCooldownMins, 10, 1, 1440),
			DebounceMinutes:             s.getIntSetting(db, settingFlapDebounceMins, critical, 1, 120),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "settings": st})
		return

	case http.MethodPost:
		// Partial updates.
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}

		// Apply updates (only known keys). We clamp numeric values to safe bounds.
		if v, ok := req["auto_create_enabled"]; ok {
			_ = settings.SetBool(db, settingAutoCreateEnabled, parseBool(v, false))
		}
		if v, ok := req["auto_resolve_enabled"]; ok {
			_ = settings.SetBool(db, settingAutoResolveEnabled, parseBool(v, false))
		}
		if v, ok := req["auto_create_critical_minutes"]; ok {
			_ = settings.Set(db, settingAutoCreateCriticalMins, strconv.Itoa(clamp(parseInt(v, 5), 1, 120)))
		}
		if v, ok := req["auto_min_open_minutes"]; ok {
			_ = settings.Set(db, settingAutoMinOpenMins, strconv.Itoa(clamp(parseInt(v, 5), 1, 1440)))
		}
		if v, ok := req["auto_eval_interval_seconds"]; ok {
			_ = settings.Set(db, settingAutoEvalIntervalSec, strconv.Itoa(clamp(parseInt(v, 60), 15, 600)))
		}
		if v, ok := req["flap_cooldown_enabled"]; ok {
			_ = settings.SetBool(db, settingFlapCooldownEnabled, parseBool(v, false))
		}
		if v, ok := req["flap_debounce_enabled"]; ok {
			_ = settings.SetBool(db, settingFlapDebounceEnabled, parseBool(v, false))
		}
		if v, ok := req["cooldown_after_resolve_minutes"]; ok {
			_ = settings.Set(db, settingFlapCooldownMins, strconv.Itoa(clamp(parseInt(v, 10), 1, 1440)))
		}
		if v, ok := req["debounce_minutes"]; ok {
			_ = settings.Set(db, settingFlapDebounceMins, strconv.Itoa(clamp(parseInt(v, 5), 1, 120)))
		}

		critical := s.getIntSetting(db, settingAutoCreateCriticalMins, 5, 1, 120)
		st := autoIncidentsSettings{
			AutoCreateEnabled:           settings.GetBool(db, settingAutoCreateEnabled, false),
			AutoResolveEnabled:          settings.GetBool(db, settingAutoResolveEnabled, false),
			AutoCreateCriticalMinutes:   critical,
			AutoMinOpenMinutes:          s.getIntSetting(db, settingAutoMinOpenMins, 5, 1, 1440),
			AutoEvalIntervalSeconds:     s.getAutoEvalIntervalSeconds(),
			FlapCooldownEnabled:         settings.GetBool(db, settingFlapCooldownEnabled, false),
			FlapDebounceEnabled:         settings.GetBool(db, settingFlapDebounceEnabled, false),
			CooldownAfterResolveMinutes: s.getIntSetting(db, settingFlapCooldownMins, 10, 1, 1440),
			DebounceMinutes:             s.getIntSetting(db, settingFlapDebounceMins, critical, 1, 120),
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "settings": st})
		return
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
}

func parseBool(v any, def bool) bool {
	if v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	s := strings.TrimSpace(strings.ToLower(fmt.Sprint(v)))
	if s == "true" || s == "1" || s == "yes" || s == "on" {
		return true
	}
	if s == "false" || s == "0" || s == "no" || s == "off" {
		return false
	}
	return def
}

func parseInt(v any, def int) int {
	if v == nil {
		return def
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
	default:
		if n, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(v))); err == nil {
			return n
		}
	}
	return def
}

func clamp(n, min, max int) int {
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}
