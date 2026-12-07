package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"discoverypro/internal/trusted"
)

type telegramConfig struct {
	Enabled                 bool     `json:"enabled"`
	BotToken                string   `json:"-"`
	ChatIDs                 []string `json:"chat_ids"`
	MessageTemplateCreated  string   `json:"message_template_created,omitempty"`
	MessageTemplateResolved string   `json:"message_template_resolved,omitempty"`
	CreatedAt               string   `json:"created_at,omitempty"`
	UpdatedAt               string   `json:"updated_at,omitempty"`
}

func telegramConfigLoad(db *sql.DB) (telegramConfig, error) {
	var cfg telegramConfig
	if db == nil {
		return cfg, errors.New("trusted db not ready")
	}

	// Singleton row: id='telegram'
	var enabledInt int
	var token string
	var chatJSON string
	var tplCreated, tplResolved string
	var createdAt, updatedAt string
	err := db.QueryRow(`
		SELECT COALESCE(enabled,0), COALESCE(bot_token,''), COALESCE(chat_ids_json,'[]'),
		       COALESCE(message_template_created,''), COALESCE(message_template_resolved,''),
		       COALESCE(created_at,''), COALESCE(updated_at,'')
		FROM notification_telegram_config
		WHERE id = 'telegram'
	`).Scan(&enabledInt, &token, &chatJSON, &tplCreated, &tplResolved, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// default empty config
			return telegramConfig{Enabled: false, BotToken: "", ChatIDs: []string{}, MessageTemplateCreated: "", MessageTemplateResolved: ""}, nil
		}
		return cfg, err
	}
	cfg.Enabled = enabledInt != 0
	plainToken, legacyToken, err := telegramDecryptStoredToken(token)
	if err != nil {
		return cfg, fmt.Errorf("load telegram bot token: %w", err)
	}
	cfg.BotToken = strings.TrimSpace(plainToken)
	if legacyToken && cfg.BotToken != "" {
		// R2 stored Telegram tokens as plaintext. Migrate the exact row in-place
		// as soon as it is successfully read, without changing any other config.
		enc, encErr := telegramEncryptToken(cfg.BotToken)
		if encErr != nil {
			return cfg, fmt.Errorf("migrate telegram bot token: %w", encErr)
		}
		trusted.DbMu.Lock()
		_, migErr := db.Exec(`UPDATE notification_telegram_config SET bot_token=? WHERE id='telegram' AND bot_token=?`, enc, token)
		trusted.DbMu.Unlock()
		if migErr != nil {
			return cfg, fmt.Errorf("migrate telegram bot token: %w", migErr)
		}
	}
	if err := json.Unmarshal([]byte(chatJSON), &cfg.ChatIDs); err != nil {
		return cfg, errors.New("invalid Telegram destinations")
	}
	cfg.MessageTemplateCreated = tplCreated
	cfg.MessageTemplateResolved = tplResolved
	cfg.CreatedAt = createdAt
	cfg.UpdatedAt = updatedAt
	return cfg, nil
}

func telegramConfigSave(db *sql.DB, cfg telegramConfig) error {
	if db == nil {
		return errors.New("trusted db not ready")
	}

	chatJSON, _ := json.Marshal(cfg.ChatIDs)
	storedToken, err := telegramEncryptToken(cfg.BotToken)
	if err != nil {
		return fmt.Errorf("encrypt telegram bot token: %w", err)
	}
	en := 0
	if cfg.Enabled {
		en = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	_, err = db.Exec(`
		INSERT INTO notification_telegram_config (id, enabled, bot_token, chat_ids_json, message_template_created, message_template_resolved, created_at, updated_at)
		VALUES ('telegram', ?, ?, ?, ?, ?, COALESCE((SELECT created_at FROM notification_telegram_config WHERE id='telegram'), ?), ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled,
			bot_token=excluded.bot_token,
			chat_ids_json=excluded.chat_ids_json,
			message_template_created=excluded.message_template_created,
			message_template_resolved=excluded.message_template_resolved,
			updated_at=excluded.updated_at
	`, en, storedToken, string(chatJSON), cfg.MessageTemplateCreated, cfg.MessageTemplateResolved, now, now)
	return err
}

func telegramIsConfigured(cfg telegramConfig) bool {
	if !cfg.Enabled {
		return false
	}
	if strings.TrimSpace(cfg.BotToken) == "" {
		return false
	}
	if len(cfg.ChatIDs) == 0 {
		return false
	}
	return true
}

func telegramSendMessage(ctx context.Context, cfg telegramConfig, text string) error {
	hc := &http.Client{
		Timeout:       7 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return telegramSendMessageWithClient(ctx, cfg, text, hc, "https://api.telegram.org")
}

type telegramDeliveryError struct {
	detail     string
	retryAfter time.Duration
	permanent  bool
}

func (e *telegramDeliveryError) Error() string { return e.detail }

func truncateValidUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func telegramSendMessageWithClient(ctx context.Context, cfg telegramConfig, text string, hc *http.Client, apiBase string) error {
	if !notificationsEnabled() || !telegramEnabled() {
		return errors.New("telegram notifications are disabled")
	}
	if !telegramIsConfigured(cfg) {
		return errors.New("telegram is not configured/enabled")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("telegram message is empty")
	}

	// Telegram messages have a platform size limit. Keep a safety margin so
	// notification templates cannot be rejected only because of message size.
	if len(text) > 3500 {
		text = truncateValidUTF8(text, 3500) + "..."
	}

	if hc == nil {
		return errors.New("telegram http client is nil")
	}
	apiBase = strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if apiBase == "" {
		return errors.New("telegram api base url is empty")
	}
	url := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, strings.TrimSpace(cfg.BotToken))
	failures := make([]string, 0)
	delivered := 0
	var retryAfter time.Duration
	allPermanent := true

	for _, chatID := range cfg.ChatIDs {
		cid := strings.TrimSpace(chatID)
		if cid == "" {
			continue
		}
		payload := map[string]any{
			"chat_id":                  cid,
			"text":                     text,
			"disable_web_page_preview": true,
		}
		b, err := json.Marshal(payload)
		if err != nil {
			allPermanent = false
			failures = append(failures, fmt.Sprintf("chat %s: encode request: %v", cid, err))
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
		if err != nil {
			// Never include the request URL in an externally visible error because
			// Telegram embeds the bot token in the URL path.
			failures = append(failures, fmt.Sprintf("chat %s: create request failed", cid))
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			// net/http transport errors commonly include req.URL.String(). That URL
			// contains /bot<TOKEN>/sendMessage, so returning/logging the raw error
			// would disclose the secret. Surface only a stable classification.
			detail := "request failed"
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				detail = "request timed out"
			} else if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				detail = "request canceled"
			}
			failures = append(failures, fmt.Sprintf("chat %s: %s", cid, detail))
			allPermanent = false
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		if readErr != nil {
			failures = append(failures, fmt.Sprintf("chat %s: could not read provider response", cid))
			allPermanent = false
			continue
		}
		var envelope struct {
			OK          *bool  `json:"ok"`
			ErrorCode   int    `json:"error_code"`
			Description string `json:"description"`
			Parameters  struct {
				RetryAfter int64 `json:"retry_after"`
			} `json:"parameters"`
		}
		valid := json.Unmarshal(body, &envelope) == nil
		if resp.StatusCode/100 != 2 || !valid || envelope.OK == nil || !*envelope.OK {
			detail := strings.TrimSpace(envelope.Description)
			// Defensive redaction in case an upstream/proxy reflects the token.
			detail = strings.ReplaceAll(detail, strings.TrimSpace(cfg.BotToken), "[REDACTED]")
			if detail == "" {
				detail = fmt.Sprintf("provider did not confirm delivery (HTTP %d)", resp.StatusCode)
			}
			code := resp.StatusCode
			if valid && envelope.OK != nil && !*envelope.OK && envelope.ErrorCode != 0 {
				code = envelope.ErrorCode
			}
			switch code {
			case 400, 401, 403, 404:
				// A confirmed Telegram rejection requires an operator action.
				if !valid || envelope.OK == nil || *envelope.OK {
					allPermanent = false
				}
			default:
				allPermanent = false
			}
			failures = append(failures, fmt.Sprintf("chat %s: %s", cid, notificationOpsSafeError(detail)))
			if code == http.StatusTooManyRequests {
				seconds := envelope.Parameters.RetryAfter
				if seconds <= 0 {
					seconds = 60
				}
				// Telegram sends a small positive number of seconds. Bound a
				// malformed value before converting to time.Duration.
				retryAfter = time.Duration(min(seconds, int64(30*24*60*60))) * time.Second
				break
			}
			continue
		}
		delivered++
	}

	if delivered == 0 && len(failures) == 0 {
		return errors.New("telegram has no usable chat ids")
	}
	if len(failures) > 0 {
		err := &telegramDeliveryError{
			detail:     fmt.Sprintf("telegram delivery failed (%d delivered, %d failed): %s", delivered, len(failures), strings.Join(failures, "; ")),
			retryAfter: retryAfter, permanent: allPermanent,
		}
		log.Println("[telegram]", err)
		return err
	}
	return nil
}
