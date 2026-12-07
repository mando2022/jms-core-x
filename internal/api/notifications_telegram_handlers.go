package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/trusted"
)

// Telegram channel (Global) - Optional, best-effort.
//
// Routes:
//  - GET /api/notifications/telegram/config
//  - PUT /api/notifications/telegram/config
//  - POST /api/notifications/telegram/test

func (s *Server) handleTelegramConfig(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if !telegramEnabled() {
		http.Error(w, "telegram disabled", http.StatusNotFound)
		return
	}

	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodGet:
		cfg, err := telegramConfigLoad(db)
		if err != nil {
			http.Error(w, "telegram config read failed", http.StatusInternalServerError)
			return
		}
		// Explicit public DTO: the bot token is never serialized back to the browser.
		writeJSON(w, http.StatusOK, struct {
			Enabled                 bool     `json:"enabled"`
			BotToken                string   `json:"bot_token"`
			BotTokenSet             bool     `json:"bot_token_set"`
			ChatIDs                 []string `json:"chat_ids"`
			MessageTemplateCreated  string   `json:"message_template_created,omitempty"`
			MessageTemplateResolved string   `json:"message_template_resolved,omitempty"`
			CreatedAt               string   `json:"created_at,omitempty"`
			UpdatedAt               string   `json:"updated_at,omitempty"`
		}{
			Enabled:                 cfg.Enabled,
			BotToken:                "",
			BotTokenSet:             strings.TrimSpace(cfg.BotToken) != "",
			ChatIDs:                 cfg.ChatIDs,
			MessageTemplateCreated:  cfg.MessageTemplateCreated,
			MessageTemplateResolved: cfg.MessageTemplateResolved,
			CreatedAt:               cfg.CreatedAt,
			UpdatedAt:               cfg.UpdatedAt,
		})
		return

	case http.MethodPut:
		b, _ := ioReadAllLimit(r, 1<<20)
		var req struct {
			Enabled                 bool     `json:"enabled"`
			BotToken                string   `json:"bot_token"`
			ChatIDs                 []string `json:"chat_ids"`
			MessageTemplateCreated  string   `json:"message_template_created"`
			MessageTemplateResolved string   `json:"message_template_resolved"`
		}
		if err := json.Unmarshal(b, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		cfg := telegramConfig{
			Enabled:                 req.Enabled,
			BotToken:                strings.TrimSpace(req.BotToken),
			ChatIDs:                 req.ChatIDs,
			MessageTemplateCreated:  req.MessageTemplateCreated,
			MessageTemplateResolved: req.MessageTemplateResolved,
		}
		// GET never returns the stored secret. An empty PUT token therefore means
		// "keep the existing token" rather than clearing it accidentally.
		existing, loadErr := telegramConfigLoad(db)
		if loadErr != nil {
			http.Error(w, "telegram config read failed", http.StatusInternalServerError)
			return
		}
		if cfg.BotToken == "" {
			cfg.BotToken = existing.BotToken
		}
		cfg.MessageTemplateCreated = strings.TrimSpace(cfg.MessageTemplateCreated)
		cfg.MessageTemplateResolved = strings.TrimSpace(cfg.MessageTemplateResolved)
		// guard: avoid oversized templates
		if len(cfg.MessageTemplateCreated) > 8000 {
			http.Error(w, "message_template_created too large", http.StatusBadRequest)
			return
		}
		if len(cfg.MessageTemplateResolved) > 8000 {
			http.Error(w, "message_template_resolved too large", http.StatusBadRequest)
			return
		}
		// Normalize chat ids (trim + drop empties)
		clean := make([]string, 0, len(cfg.ChatIDs))
		seen := map[string]bool{}
		for _, id := range cfg.ChatIDs {
			v := strings.TrimSpace(id)
			if v == "" {
				continue
			}
			if seen[v] {
				continue
			}
			seen[v] = true
			clean = append(clean, v)
		}
		cfg.ChatIDs = clean
		if cfg.Enabled {
			// If enabled, require minimal config.
			if cfg.BotToken == "" {
				http.Error(w, "bot_token required when enabled", http.StatusBadRequest)
				return
			}
			if len(cfg.ChatIDs) == 0 {
				http.Error(w, "chat_ids required when enabled", http.StatusBadRequest)
				return
			}
		}
		if err := telegramConfigSave(db, cfg); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "saved_at": time.Now().UTC().Format(time.RFC3339)})
		return
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
}

// POST /api/notifications/telegram/test
// Optional JSON body: {"text": "..."}
func (s *Server) handleTelegramTest(w http.ResponseWriter, r *http.Request) {
	if !notificationsEnabled() {
		http.Error(w, "notifications disabled", http.StatusNotFound)
		return
	}
	if !telegramEnabled() {
		http.Error(w, "telegram disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "trusted db not ready", http.StatusServiceUnavailable)
		return
	}

	cfg, err := telegramConfigLoad(db)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !telegramIsConfigured(cfg) {
		http.Error(w, "telegram is not configured/enabled", http.StatusBadRequest)
		return
	}

	text := "Test notification from corex-AI (Telegram channel)"
	if b, _ := ioReadAllLimit(r, 1<<20); len(b) > 0 {
		var req struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(b, &req)
		if strings.TrimSpace(req.Text) != "" {
			text = strings.TrimSpace(req.Text)
		}
	}

	if err := telegramSendMessage(r.Context(), cfg, text); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
