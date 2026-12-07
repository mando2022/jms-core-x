package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"

	"discoverypro/internal/incidents"
	"discoverypro/internal/trusted"
)

// P0-D turns the previously-unused notification_events foundation into a
// durable outbox. One event fans out to one durable delivery row per channel.
// Telegram keeps a per-chat success ledger in notification_delivery_log so a
// partial failure retries only destinations that have not already succeeded.
// External delivery is intentionally at-least-once: a process crash after the
// remote service accepts a message but before the local receipt commits can
// cause a duplicate, but it must never silently lose the event.

type notificationQueuedPayload struct {
	TelegramText string                    `json:"telegram_text,omitempty"`
	Telegram     *notificationTelegramPlan `json:"telegram_plan,omitempty"`
}

type notificationTelegramPlan struct {
	Chats   []string `json:"chats"`
	BotHash string   `json:"bot_hash,omitempty"`
}

func notificationBotHash(token string) string {
	if token == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

type notificationQueuedEvent struct {
	ID         string
	EventType  string
	DedupeKey  string
	Severity   string
	Title      string
	Body       string
	IncidentID string
	Payload    notificationQueuedPayload
}

type notificationDelivery struct {
	ID       string
	EventID  string
	Channel  string
	Attempts int
}

type notificationTelegramSender func(context.Context, telegramConfig, string) error

func notificationsInitializeSourceBaseline(db *sql.DB) error {
	if db == nil {
		return nil
	}
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	// The notification baseline consumes incident_events, so its source schema
	// is a hard precondition. Older/pre-migration trusted.db files can legitimately
	// lack these tables. Create/verify them before marking the baseline ready;
	// otherwise the worker would mark success against an absent source and then
	// fail reconciliation forever with "no such table: incident_events".
	if err := incidents.EnsureSchema(db); err != nil {
		return fmt.Errorf("ensure incident schema before notification baseline: %w", err)
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var marker string
	_ = tx.QueryRow(`SELECT value FROM settings WHERE key='p0d_notification_source_baseline_v1'`).Scan(&marker)
	if strings.TrimSpace(marker) == "1" {
		return tx.Commit()
	}
	var hasEvents int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='incident_events'`).Scan(&hasEvents); err != nil {
		return err
	}
	if hasEvents != 1 {
		return errors.New("incident_events schema not ready")
	}
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO notification_source_receipts(source_event_id, source_type, processed_at)
		SELECT id, 'incident_lifecycle', CURRENT_TIMESTAMP
		FROM incident_events
		WHERE type IN ('created','resolved','loop_started','loop_cleared')
	`); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO settings(key,value) VALUES('p0d_notification_source_baseline_v1','1')
		ON CONFLICT(key) DO UPDATE SET value='1'
	`); err != nil {
		return err
	}
	return tx.Commit()
}

func notificationsMarkSourceProcessed(db *sql.DB, sourceEventID string) error {
	if db == nil || strings.TrimSpace(sourceEventID) == "" {
		return nil
	}
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	_, err := db.Exec(`
		INSERT OR IGNORE INTO notification_source_receipts(source_event_id, source_type)
		VALUES (?, 'incident_lifecycle')
	`, strings.TrimSpace(sourceEventID))
	return err
}

func notificationsSourceBaselineReady(db *sql.DB) bool {
	if db == nil {
		return false
	}
	var baseline string
	if err := db.QueryRow(`SELECT value FROM settings WHERE key='p0d_notification_source_baseline_v1'`).Scan(&baseline); err != nil {
		return false
	}
	return strings.TrimSpace(baseline) == "1"
}

func notificationsMarkLatestIncidentLifecycleSourceProcessed(db *sql.DB, incidentID, eventType string) error {
	if db == nil {
		return nil
	}
	incidentID = strings.TrimSpace(incidentID)
	eventType = strings.ToLower(strings.TrimSpace(eventType))
	if incidentID == "" || eventType == "" {
		return nil
	}
	var sourceID string
	err := db.QueryRow(`
		SELECT id FROM incident_events
		WHERE incident_id=? AND lower(trim(type))=?
		ORDER BY at DESC, id DESC
		LIMIT 1
	`, incidentID, eventType).Scan(&sourceID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return notificationsMarkSourceProcessed(db, sourceID)
}

func notificationsLifecycleEventAlreadyQueued(db *sql.DB, incidentID, eventType string) (bool, error) {
	if db == nil {
		return false, nil
	}
	incidentID = strings.TrimSpace(incidentID)
	eventType = strings.ToLower(strings.TrimSpace(eventType))
	if incidentID == "" || eventType == "" {
		return false, nil
	}
	var n int
	err := db.QueryRow(`
		SELECT COUNT(1) FROM notification_events
		WHERE incident_id=? AND lower(trim(event_type))=?
	`, incidentID, eventType).Scan(&n)
	return n > 0, err
}

func notificationsReconcileIncidentLifecycle(db *sql.DB, limit int) (int, error) {
	if db == nil {
		return 0, nil
	}
	// Historical source reconciliation is fail-closed until baseline has
	// completed successfully. Otherwise a transient startup failure could make
	// old incident events look like new notifications.
	if !notificationsSourceBaselineReady(db) {
		return 0, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := db.Query(`
		SELECT e.id, e.incident_id, e.type, COALESCE(e.message,'')
		FROM incident_events e
		LEFT JOIN notification_source_receipts r ON r.source_event_id=e.id
		WHERE r.source_event_id IS NULL AND e.type IN ('created','resolved','loop_started','loop_cleared')
		ORDER BY e.at ASC, e.id ASC
		LIMIT ?
	`, limit)
	if err != nil {
		return 0, err
	}
	type row struct{ sourceID, incidentID, eventType, message string }
	batch := make([]row, 0, limit)
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.sourceID, &x.incidentID, &x.eventType, &x.message); err != nil {
			_ = rows.Close()
			return 0, err
		}
		batch = append(batch, x)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	processed := 0
	for _, x := range batch {
		var it incidents.Incident
		var status string
		var resolved sql.NullString
		err := db.QueryRow(`
			SELECT id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at
			FROM incidents WHERE id=?
		`, x.incidentID).Scan(&it.ID, &it.RootCauseKey, &it.Title, &it.Severity, &status, &it.CreatedAt, &it.UpdatedAt, &resolved)
		if err == sql.ErrNoRows {
			if err := notificationsMarkSourceProcessed(db, x.sourceID); err != nil {
				return processed, err
			}
			processed++
			continue
		}
		if err != nil {
			return processed, err
		}
		it.Status = incidents.IncidentStatus(strings.ToLower(strings.TrimSpace(status)))
		if resolved.Valid {
			v := strings.TrimSpace(resolved.String)
			it.ResolvedAt = &v
		}
		// Loop incidents have their own explicit LOOP/NORMAL notification lifecycle
		// and must not additionally generate generic incident-created/resolved alerts.
		isLoop := strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.RootCauseKey)), "loop:")
		switch strings.ToLower(strings.TrimSpace(x.eventType)) {
		case "created":
			if !isLoop {
				if err := notificationsQueueIncidentCreated(db, it); err != nil {
					return processed, err
				}
			}
		case "resolved":
			if !isLoop {
				if err := notificationsQueueIncidentResolved(db, it); err != nil {
					return processed, err
				}
			}
		case "loop_started", "loop_cleared":
			// Loop lifecycle has its own renderer. Recovering the source event
			// here guarantees the outbox after a crash between incident commit
			// and enqueue. If the producer already enqueued the event but crashed
			// before recording the source receipt, do not create a second event.
			if isLoop {
				alreadyQueued, err := notificationsLifecycleEventAlreadyQueued(db, it.ID, x.eventType)
				if err != nil {
					return processed, err
				}
				if !alreadyQueued {
					title := it.Title
					if x.eventType == "loop_cleared" {
						title = strings.Replace(title, "Loop detected:", "Loop cleared:", 1)
					}
					body := strings.TrimSpace(x.message)
					if body == "" {
						body = "Loop lifecycle event for incident " + it.ID
					}
					sev := it.Severity
					if x.eventType == "loop_cleared" {
						sev = "success"
					}
					if _, err := notificationsEnqueueEvent(db, x.eventType, "source:"+x.sourceID, title, body, sev, it.ID, body); err != nil {
						return processed, err
					}
				}
			}
		}
		if err := notificationsMarkSourceProcessed(db, x.sourceID); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func notificationsRepairLegacyIncidentSeverities(db *sql.DB) (int64, error) {
	if db == nil {
		return 0, nil
	}
	var incidentsTable int
	if err := db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='incidents'`).Scan(&incidentsTable); err != nil || incidentsTable == 0 {
		return 0, err
	}
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	res, err := db.Exec(`
		UPDATE notification_inbox
		SET severity = CASE
			WHEN EXISTS (SELECT 1 FROM incidents i WHERE lower(trim(i.severity))='critical' AND instr(notification_inbox.body, i.id)>0) THEN 'critical'
			WHEN EXISTS (SELECT 1 FROM incidents i WHERE lower(trim(i.severity)) IN ('major','high','error') AND instr(notification_inbox.body, i.id)>0) THEN 'error'
			WHEN EXISTS (SELECT 1 FROM incidents i WHERE lower(trim(i.severity)) IN ('minor','warning','warn') AND instr(notification_inbox.body, i.id)>0) THEN 'warn'
			ELSE severity
		END
		WHERE lower(trim(severity))='info'
		  AND lower(title) LIKE 'incident created:%'
		  AND EXISTS (
			SELECT 1 FROM incidents i
			WHERE instr(notification_inbox.body, i.id)>0
			  AND lower(trim(i.severity)) IN ('critical','major','high','error','minor','warning','warn')
		  )
	`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func notificationsNormalizeSeverity(severity string) string {
	sev := strings.ToLower(strings.TrimSpace(severity))
	switch sev {
	case "critical":
		return "critical"
	case "major", "high", "error":
		return "error"
	case "minor", "warning", "warn":
		return "warn"
	case "success", "resolved", "ok":
		return "success"
	default:
		return "info"
	}
}

func notificationsEnqueueEvent(db *sql.DB, eventType, dedupeKey, title, body, severity, incidentID, telegramText string) (string, error) {
	return notificationsEnqueueForDevice(db, eventType, dedupeKey, title, body, severity, incidentID, telegramText, "")
}

func notificationsEnqueueForDevice(db *sql.DB, eventType, dedupeKey, title, body, severity, incidentID, telegramText, deviceMAC string) (string, error) {
	if !notificationsEnabled() || db == nil {
		return "", nil
	}
	eventType = strings.ToLower(strings.TrimSpace(eventType))
	dedupeKey = strings.TrimSpace(dedupeKey)
	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	incidentID = strings.TrimSpace(incidentID)
	severity = notificationsNormalizeSeverity(severity)
	if eventType == "" || dedupeKey == "" || title == "" {
		return "", errors.New("invalid notification event")
	}

	now := time.Now().UTC().Format(time.RFC3339)

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var existing string
	err = tx.QueryRow(`SELECT id FROM notification_events WHERE dedupe_key=?`, dedupeKey).Scan(&existing)
	if err == nil {
		return existing, nil
	}
	if err != sql.ErrNoRows {
		return "", err
	}
	want := map[string]bool{}
	var configuredInapp int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM notification_settings WHERE event_type=? AND channel='inapp'`, eventType).Scan(&configuredInapp); err != nil {
		return "", err
	}
	rows, err := tx.Query(`
		SELECT DISTINCT ns.channel FROM notification_settings ns
		WHERE ns.enabled=1 AND ns.event_type=? AND (
			ns.scope_type='all'
			OR EXISTS (SELECT 1 FROM groups g WHERE g.id=ns.scope_group_id AND g.group_type=ns.scope_type AND (
				(g.group_type='location' AND EXISTS (SELECT 1 FROM incident_entities e
					WHERE e.incident_id=? AND e.entity_type='location' AND e.entity_id=g.id))
				OR EXISTS (SELECT 1 FROM device_group_memberships m WHERE m.group_id=g.id AND (
					lower(m.mac)=? OR EXISTS (SELECT 1 FROM incident_entities e
						WHERE e.incident_id=? AND e.entity_type='device' AND lower(e.entity_id)=lower(m.mac))))
			))
		)`, eventType, incidentID, strings.ToLower(strings.TrimSpace(deviceMAC)), incidentID)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var channel string
		if err := rows.Scan(&channel); err != nil {
			rows.Close()
			return "", err
		}
		want[channel] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", err
	}
	// The quota feature already delivered to Inbox by default in REV27.
	wantInapp := want["inapp"] || (eventType == "traffic_quota" && configuredInapp == 0)
	wantTelegram := telegramEnabled() && want["telegram"]
	if !wantInapp && !wantTelegram {
		return "", nil
	}
	payload := notificationQueuedPayload{TelegramText: strings.TrimSpace(telegramText)}
	if wantTelegram {
		var rawToken, rawChats string
		err := tx.QueryRow(`SELECT COALESCE(bot_token,''),COALESCE(chat_ids_json,'[]') FROM notification_telegram_config WHERE id='telegram'`).Scan(&rawToken, &rawChats)
		payload.Telegram = &notificationTelegramPlan{Chats: []string{}}
		if err != nil && err != sql.ErrNoRows {
			return "", err
		}
		if err == nil {
			token, _, err := telegramDecryptStoredToken(rawToken)
			if err != nil {
				return "", fmt.Errorf("read Telegram configuration for notification: %w", err)
			}
			var ids []string
			if err := json.Unmarshal([]byte(rawChats), &ids); err != nil {
				return "", errors.New("invalid Telegram destinations in notification settings")
			}
			payload.Telegram.Chats = uniqueNotificationChats(ids)
			payload.Telegram.BotHash = notificationBotHash(strings.TrimSpace(token))
		}
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	id := "ne_" + uuid.NewString()
	res, err := tx.Exec(`
		INSERT OR IGNORE INTO notification_events
		(id, event_type, payload_json, status, created_at, dedupe_key, severity, title, body, incident_id, updated_at)
		VALUES (?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)
	`, id, eventType, string(payloadBytes), now, dedupeKey, severity, title, body, incidentID, now)
	if err != nil {
		return "", err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		if err := tx.QueryRow(`SELECT id FROM notification_events WHERE dedupe_key=?`, dedupeKey).Scan(&id); err != nil {
			return "", err
		}
		if err := tx.Commit(); err != nil {
			return "", err
		}
		return id, nil
	}

	insertDelivery := func(channel string) error {
		_, err := tx.Exec(`
			INSERT OR IGNORE INTO notification_deliveries
			(id, event_id, channel, destination, dedupe_key, status, attempts, next_attempt_at, created_at, updated_at)
			VALUES (?, ?, ?, 'global', ?, 'pending', 0, ?, ?, ?)
		`, "nd_"+uuid.NewString(), id, channel, dedupeKey+"|"+channel, now, now, now)
		return err
	}
	if wantInapp {
		if err := insertDelivery("inapp"); err != nil {
			return "", err
		}
	}
	if wantTelegram {
		if err := insertDelivery("telegram"); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func notificationsLoadQueuedEvent(db *sql.DB, id string) (notificationQueuedEvent, error) {
	var ev notificationQueuedEvent
	var raw string
	err := db.QueryRow(`
		SELECT id, event_type, COALESCE(dedupe_key,''), COALESCE(severity,'info'),
		       COALESCE(title,''), COALESCE(body,''), COALESCE(incident_id,''), COALESCE(payload_json,'{}')
		FROM notification_events WHERE id=?
	`, id).Scan(&ev.ID, &ev.EventType, &ev.DedupeKey, &ev.Severity, &ev.Title, &ev.Body, &ev.IncidentID, &raw)
	if err != nil {
		return ev, err
	}
	if err := json.Unmarshal([]byte(raw), &ev.Payload); err != nil {
		return ev, errors.New("invalid stored notification payload")
	}
	return ev, nil
}

func notificationsRetryDelay(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return 5 * time.Second
	case attempts == 2:
		return 15 * time.Second
	case attempts == 3:
		return time.Minute
	case attempts == 4:
		return 5 * time.Minute
	case attempts == 5:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

func notificationsClaimDueDelivery(db *sql.DB, now time.Time) (notificationDelivery, bool, error) {
	return notificationsClaimChannelDelivery(db, now, "")
}

func notificationsClaimChannelDelivery(db *sql.DB, now time.Time, channel string) (notificationDelivery, bool, error) {
	var out notificationDelivery
	if db == nil {
		return out, false, nil
	}
	nowS := now.UTC().Format(time.RFC3339)
	staleS := now.Add(-5 * time.Minute).UTC().Format(time.RFC3339)

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	tx, err := db.Begin()
	if err != nil {
		return out, false, err
	}
	defer tx.Rollback()

	// A restart/crash can strand a row in sending. After a conservative lease it
	// becomes eligible again; at-least-once delivery is preferred over loss.
	if _, err := tx.Exec(`
		UPDATE notification_deliveries
		SET status='pending', updated_at=?
		WHERE status='sending' AND datetime(updated_at) <= datetime(?)
	`, nowS, staleS); err != nil {
		return out, false, err
	}

	err = tx.QueryRow(`
		SELECT id, event_id, channel, attempts
		FROM notification_deliveries
		WHERE status='pending' AND datetime(next_attempt_at) <= datetime(?)
		  AND (?='' OR channel=?)
		  AND (channel<>'telegram' OR NOT EXISTS (
			SELECT 1 FROM settings WHERE key='telegram_provider_cooldown_until' AND datetime(value)>datetime(?)))
		ORDER BY datetime(next_attempt_at) ASC, datetime(created_at) ASC, id ASC
		LIMIT 1
	`, nowS, channel, channel, nowS).Scan(&out.ID, &out.EventID, &out.Channel, &out.Attempts)
	if err == sql.ErrNoRows {
		if err := tx.Commit(); err != nil {
			return out, false, err
		}
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	out.Attempts++
	res, err := tx.Exec(`
		UPDATE notification_deliveries
		SET status='sending', attempts=?, updated_at=?
		WHERE id=? AND status='pending'
	`, out.Attempts, nowS, out.ID)
	if err != nil {
		return out, false, err
	}
	aff, _ := res.RowsAffected()
	if aff != 1 {
		if err := tx.Commit(); err != nil {
			return out, false, err
		}
		return notificationDelivery{}, false, nil
	}
	if err := tx.Commit(); err != nil {
		return out, false, err
	}
	return out, true, nil
}

func notificationsTelegramDestinationDelivered(db *sql.DB, eventID, chatID string) (bool, error) {
	key := "tg:" + strings.TrimSpace(eventID) + ":" + strings.TrimSpace(chatID)
	var n int
	err := db.QueryRow(`SELECT COUNT(1) FROM notification_delivery_log WHERE delivery_key=? AND channel='telegram'`, key).Scan(&n)
	return n > 0, err
}

func notificationsMarkTelegramDestinationDelivered(db *sql.DB, eventID, eventType, chatID string) error {
	key := "tg:" + strings.TrimSpace(eventID) + ":" + strings.TrimSpace(chatID)
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	_, err := db.Exec(`
		INSERT OR IGNORE INTO notification_delivery_log(delivery_key, channel, event_type)
		VALUES (?, 'telegram', ?)
	`, key, strings.ToLower(strings.TrimSpace(eventType)))
	return err
}

func notificationsDeliverInapp(db *sql.DB, ev notificationQueuedEvent) error {
	if db == nil {
		return errors.New("trusted db not ready")
	}
	id := "ni_" + ev.ID
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	_, err := db.Exec(`
		INSERT OR IGNORE INTO notification_inbox(id, title, body, severity, created_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
	`, id, ev.Title, ev.Body, notificationsNormalizeSeverity(ev.Severity))
	return err
}

func notificationsDeliverTelegram(ctx context.Context, db *sql.DB, ev notificationQueuedEvent, send notificationTelegramSender) error {
	if db == nil {
		return errors.New("trusted db not ready")
	}
	if send == nil {
		return errors.New("telegram sender unavailable")
	}
	cfg, err := telegramConfigLoad(db)
	if err != nil {
		return fmt.Errorf("telegram config unavailable: %w", err)
	}
	plan := ev.Payload.Telegram
	if plan == nil || plan.BotHash == "" || len(plan.Chats) == 0 {
		return &telegramDeliveryError{detail: "No verified destination plan exists for this event. Create a new notification after configuring Telegram.", permanent: true}
	}
	if notificationBotHash(cfg.BotToken) != plan.BotHash {
		return &telegramDeliveryError{detail: "The configured Telegram bot changed after the event was queued.", permanent: true}
	}
	if !telegramIsConfigured(cfg) || !telegramEnabled() || !notificationsEnabled() {
		return errors.New("telegram is not configured/enabled")
	}
	msg := strings.TrimSpace(ev.Payload.TelegramText)
	if msg == "" {
		msg = "[" + strings.ToUpper(notificationsNormalizeSeverity(ev.Severity)) + "] " + ev.Title
		if strings.TrimSpace(ev.Body) != "" {
			msg += "\n" + ev.Body
		}
	}

	allowed := make(map[string]bool, len(cfg.ChatIDs))
	for _, cid := range uniqueNotificationChats(cfg.ChatIDs) {
		allowed[cid] = true
	}
	var failures []string
	var retryAfter time.Duration
	permanentOnly := true
	for _, cid := range plan.Chats {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		delivered, err := notificationsTelegramDestinationDelivered(db, ev.ID, cid)
		if err != nil {
			return errors.New("cannot verify previous Telegram receipt")
		}
		if delivered {
			continue
		}
		if !allowed[cid] {
			failures = append(failures, fmt.Sprintf("chat %s: destination removed after queueing", cid))
			continue
		}
		// Reload before each destination so a changed config cannot keep
		// draining an old, multi-destination job from its stale first read.
		current, err := telegramConfigLoad(db)
		if err != nil {
			return errors.New("could not recheck Telegram destination settings")
		}
		if notificationBotHash(current.BotToken) != plan.BotHash {
			return &telegramDeliveryError{detail: "The configured Telegram bot changed after the event was queued.", permanent: true}
		}
		if !current.Enabled {
			return errors.New("Telegram paused by the administrator")
		}
		found := false
		for _, id := range current.ChatIDs {
			if strings.TrimSpace(id) == cid {
				found = true
				break
			}
		}
		if !found {
			failures = append(failures, fmt.Sprintf("chat %s: destination removed after queueing", cid))
			continue
		}
		one := cfg
		one.ChatIDs = []string{cid}
		if err := send(ctx, one, msg); err != nil {
			failures = append(failures, fmt.Sprintf("chat %s: %v", cid, err))
			var provider *telegramDeliveryError
			if errors.As(err, &provider) {
				retryAfter = max(retryAfter, provider.retryAfter)
				permanentOnly = permanentOnly && provider.permanent
			} else {
				permanentOnly = false
			}
			if retryAfter > 0 {
				break
			}
			continue
		}
		if err := notificationsMarkTelegramDestinationDelivered(db, ev.ID, ev.EventType, cid); err != nil {
			failures = append(failures, fmt.Sprintf("chat %s: receipt write failed", cid))
			permanentOnly = false
		}
	}
	if len(failures) > 0 {
		return &telegramDeliveryError{detail: strings.Join(failures, "; "), retryAfter: retryAfter, permanent: permanentOnly}
	}
	return nil
}

func notificationsFinishDelivery(db *sql.DB, d notificationDelivery, deliveryErr error, now time.Time) error {
	nowS := now.UTC().Format(time.RFC3339)
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if deliveryErr == nil {
		if _, err := tx.Exec(`
			UPDATE notification_deliveries
			SET status='sent', last_error='', delivered_at=?, updated_at=?
			WHERE id=?
		`, nowS, nowS, d.ID); err != nil {
			return err
		}
	} else {
		delay := notificationsRetryDelay(d.Attempts)
		status := "pending"
		var provider *telegramDeliveryError
		if errors.As(deliveryErr, &provider) {
			delay = max(delay, provider.retryAfter)
			if provider.permanent {
				status = "failed"
			}
		}
		next := now.Add(delay).UTC().Format(time.RFC3339)
		if provider != nil && provider.retryAfter > 0 && d.Channel == "telegram" {
			if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES('telegram_provider_cooldown_until',?)
				ON CONFLICT(key) DO UPDATE SET value=excluded.value
				WHERE datetime(excluded.value)>datetime(settings.value)`, next); err != nil {
				return err
			}
		}
		errText := notificationOpsSafeError(deliveryErr.Error())
		if _, err := tx.Exec(`
			UPDATE notification_deliveries
			SET status=?, last_error=?, next_attempt_at=?, updated_at=?
			WHERE id=?
		`, status, errText, next, nowS, d.ID); err != nil {
			return err
		}
	}

	if err := notificationRefreshEventOperationalStatusTx(tx, d.EventID, nowS); err != nil {
		return err
	}
	return tx.Commit()
}

func notificationsProcessOneDue(db *sql.DB, send notificationTelegramSender, now time.Time) (bool, error) {
	return notificationsProcessOneChannel(context.Background(), db, send, now, "")
}

func notificationsProcessOneChannel(ctx context.Context, db *sql.DB, send notificationTelegramSender, now time.Time, channel string) (bool, error) {
	d, ok, err := notificationsClaimChannelDelivery(db, now, channel)
	if err != nil || !ok {
		return ok, err
	}
	started := time.Now()
	ev, err := notificationsLoadQueuedEvent(db, d.EventID)
	if err == nil {
		switch strings.ToLower(strings.TrimSpace(d.Channel)) {
		case "inapp":
			err = notificationsDeliverInapp(db, ev)
		case "telegram":
			err = notificationsDeliverTelegram(ctx, db, ev, send)
		default:
			err = fmt.Errorf("unsupported notification channel: %s", d.Channel)
		}
	}
	if finishErr := notificationsFinishDelivery(db, d, err, now.Add(time.Since(started))); finishErr != nil {
		return true, finishErr
	}
	return true, nil
}

func notificationsProcessDue(db *sql.DB, send notificationTelegramSender, max int, now time.Time) (int, error) {
	// Drain local work before making network requests. Production also runs
	// independent workers, so arriving Inbox work never waits on the network.
	local, err := notificationsProcessChannelDue(context.Background(), db, nil, max, now, "inapp")
	if err != nil || (max > 0 && local >= max) {
		return local, err
	}
	if max <= 0 {
		max = 20
	}
	remote, err := notificationsProcessChannelDue(context.Background(), db, send, max-local, now, "telegram")
	return local + remote, err
}

func notificationsProcessChannelDue(ctx context.Context, db *sql.DB, send notificationTelegramSender, max int, now time.Time, channel string) (int, error) {
	if max <= 0 {
		max = 20
	}
	processed := 0
	for processed < max && ctx.Err() == nil {
		ok, err := notificationsProcessOneChannel(ctx, db, send, now, channel)
		if err != nil {
			return processed, err
		}
		if !ok {
			break
		}
		processed++
	}
	return processed, nil
}

func notificationsResetSending(db *sql.DB, now time.Time) error {
	if db == nil {
		return nil
	}
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	_, err := db.Exec(`
		UPDATE notification_deliveries
		SET status='pending', next_attempt_at=?, updated_at=?
		WHERE status='sending'
	`, now.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	return err
}

func (s *Server) startNotificationDeliveryLoop() {
	if !notificationsEnabled() {
		return
	}
	if db := trusted.DB(); db != nil {
		if err := notificationsResetSending(db, time.Now().UTC()); err != nil {
			log.Println("[notifications] reset sending deliveries:", err)
		}
	}
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			s.controlPlane.withNetworkRead(context.Background(), 25*time.Second, func(ctx context.Context) {
				if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed {
					return
				}
				if _, err := notificationsProcessChannelDue(ctx, trusted.DB(), telegramSendMessage, 1, time.Now().UTC(), "telegram"); err != nil {
					log.Println("[notifications] Telegram worker:", err)
				}
			})
			<-ticker.C
		}
	}()
	go func() {
		// Recover persisted work immediately after startup, then keep the loop
		// lightweight. The queue itself, not this goroutine, owns durability.
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		var lastBaselineAttempt time.Time
		for {
			ran := s.controlPlane.withRead(func() {
				db := trusted.DB()
				if db == nil {
					return
				}
				now := time.Now().UTC()
				baselineReady := notificationsSourceBaselineReady(db)
				if !baselineReady && (lastBaselineAttempt.IsZero() || now.Sub(lastBaselineAttempt) >= 5*time.Second) {
					lastBaselineAttempt = now
					if err := notificationsInitializeSourceBaseline(db); err != nil {
						log.Println("[notifications] source baseline retry:", err)
					} else {
						baselineReady = notificationsSourceBaselineReady(db)
					}
				}
				if baselineReady {
					if _, err := notificationsReconcileIncidentLifecycle(db, 50); err != nil {
						log.Println("[notifications] incident reconciliation:", err)
					}
				}
				// Delivery of already-enqueued rows remains independent from source
				// baseline readiness, so a baseline write problem cannot stall the
				// durable outbox itself.
				if _, err := notificationsProcessChannelDue(context.Background(), db, nil, 20, now, "inapp"); err != nil {
					log.Println("[notifications] durable delivery worker:", err)
				}
			})
			if !ran {
				time.Sleep(250 * time.Millisecond)
				continue
			}
			<-ticker.C
		}
	}()
}
