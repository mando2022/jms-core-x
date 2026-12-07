package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (s *Server) licenseExecutionAllowed(now time.Time) (bool, string, string) {
	if s == nil || !s.licenseEnforce {
		return true, "", ""
	}
	if s.License == nil {
		reason := strings.TrimSpace(s.licenseInitError)
		if reason == "" {
			reason = "license subsystem is unavailable"
		}
		return false, "LICENSE_CONFIGURATION_ERROR", reason
	}
	ok, st := s.License.CanExecute(now.UTC())
	if ok {
		return true, st.State, st.Reason
	}
	return false, st.State, st.Reason
}

func (s *Server) startLicensedMonitoring(p *PingV2, resumeAutostart bool) {
	if !s.licenseEnforce || p == nil || p.Engine == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			s.controlPlane.withRead(func() {
				allowed, _, _ := s.licenseExecutionAllowed(time.Now())
				if !allowed {
					if p.Engine.IsRunning() {
						resumeAutostart = true
						p.Engine.StopAndWait()
					}
					return
				}
				if resumeAutostart {
					resumeAutostart = false
					mode, _ := p.DB.GetSetting("engine_startup_mode")
					if !p.Engine.IsRunning() && mode != "disabled" && mode != "manual" {
						p.Engine.Start()
						_, _ = p.refreshFromTrusted()
					}
				}
			})
		}
	}()
}

func (s *Server) shouldBlockForLicense(r *http.Request) bool {
	if s == nil || r == nil {
		return false
	}
	method := strings.ToUpper(strings.TrimSpace(r.Method))
	if method == http.MethodHead || method == http.MethodOptions {
		return false
	}
	if method == http.MethodGet {
		// Most GET routes are read-only and remain available while a license is
		// locked. This route is different: it actively opens a RouterOS API
		// connection and reads a managed device, so it is an operational action.
		switch r.URL.Path {
		case "/api/traffic/interfaces/live", "/api/ping":
		default:
			return false
		}
	}
	path := r.URL.Path
	// Authentication and licensing must remain usable after a lease expires;
	// otherwise the administrator could neither sign in nor restore validity.
	if strings.HasPrefix(path, "/api/auth/") || strings.HasPrefix(path, "/api/license/") {
		return false
	}
	// The administrator can still retrieve their data as an encrypted backup.
	if method == http.MethodPost && path == "/api/system/backup/create" {
		return false
	}
	ok, _, _ := s.licenseExecutionAllowed(time.Now().UTC())
	return !ok
}

func (s *Server) writeLicenseBlocked(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	if s == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "LICENSE_REQUIRED", "error": "license verification required"})
		return
	}
	if s.License != nil {
		st := s.License.Status(time.Now().UTC())
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": st.State, "error": st.Reason, "license": st})
		return
	}
	reason := strings.TrimSpace(s.licenseInitError)
	if reason == "" {
		reason = "license subsystem is unavailable"
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": "LICENSE_CONFIGURATION_ERROR", "error": reason})
}

func (s *Server) handleLicenseStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if s.License == nil {
		state := "DEVELOPMENT_BYPASS"
		canExecute := !s.licenseEnforce
		reason := strings.TrimSpace(s.licenseInitError)
		if s.licenseEnforce {
			state = "LICENSE_CONFIGURATION_ERROR"
			if reason == "" {
				reason = "license subsystem is unavailable"
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": state, "enforcement_enabled": s.licenseEnforce,
			"can_execute": canExecute, "reason": reason,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(s.License.Status(time.Now().UTC()))
}

func (s *Server) handleLicenseActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.License == nil {
		http.Error(w, "license subsystem unavailable", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		ActivationCode string `json:"activation_code"`
	}
	if r.Body != nil {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			http.Error(w, "invalid activation request", http.StatusBadRequest)
			return
		}
	}
	req.ActivationCode = strings.TrimSpace(req.ActivationCode)
	if len(req.ActivationCode) > 256 {
		http.Error(w, "activation code too long", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	st, err := s.License.Activate(ctx, req.ActivationCode)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error(), "license": st})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "license": st})
}

func (s *Server) handleLicenseRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.License == nil {
		http.Error(w, "license subsystem unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	st, err := s.License.Refresh(ctx)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error(), "license": st})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "license": st})
}
