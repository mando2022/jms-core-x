package api

import (
	"database/sql"
	"log"
	"strings"

	"github.com/google/uuid"

	"discoverypro/internal/incidents"
	"discoverypro/internal/trusted"
)

// P0-D notification emission is enqueue-only. Event producers never perform
// external I/O, and a Telegram outage cannot make the incident path fail or
// lose the event. The durable worker in notifications_queue.go owns delivery.

// notificationsInappInsertInbox remains for the developer-only test endpoint
// and compatibility. Production event emission uses the durable outbox.
func notificationsInappInsertInbox(db *sql.DB, title, body, severity string) {
	if !notificationsEnabled() || db == nil {
		return
	}
	sev := notificationsNormalizeSeverity(severity)
	id := "ni_" + uuid.New().String()

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	if _, err := db.Exec(`
		INSERT INTO notification_inbox (id, title, body, severity)
		VALUES (?, ?, ?, ?)
	`, id, title, body, sev); err != nil {
		log.Println("[notifications] insert inbox error:", err)
	}
}

func notificationsRenderTelegramIncident(db *sql.DB, eventType string, it incidents.Incident, title, body string) string {
	cfg := telegramConfig{}
	if loaded, err := telegramConfigLoad(db); err == nil {
		cfg = loaded
	}
	tpl := telegramPickTemplate(cfg, eventType)
	vars := telegramBuildVars(db, it, eventType)
	msg := telegramRenderTemplate(tpl, vars)
	if strings.TrimSpace(msg) == "" {
		msg = "[" + strings.ToUpper(notificationsNormalizeSeverity(it.Severity)) + "] " + title
		if strings.TrimSpace(body) != "" {
			msg += "\n" + body
		}
	}
	return msg
}

func notificationsIsLoopOwnedIncident(it incidents.Incident) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.RootCauseKey)), "loop:")
}

func notificationsQueueIncidentCreated(db *sql.DB, it incidents.Incident) error {
	if notificationsIsLoopOwnedIncident(it) {
		return nil
	}
	title := "Incident created"
	if strings.TrimSpace(it.Title) != "" {
		title = "Incident created: " + it.Title
	}
	body := "Incident " + it.ID
	if strings.TrimSpace(it.RootCauseKey) != "" {
		body += " (root=" + it.RootCauseKey + ")"
	}
	msg := notificationsRenderTelegramIncident(db, "incident_created", it, title, body)
	_, err := notificationsEnqueueEvent(
		db,
		"incident_created",
		"incident_created:"+strings.TrimSpace(it.ID),
		title,
		body,
		it.Severity,
		it.ID,
		msg,
	)
	return err
}

func notificationsEmitIncidentCreated(db *sql.DB, it incidents.Incident, created bool) {
	if !created {
		return
	}
	if err := notificationsQueueIncidentCreated(db, it); err != nil {
		log.Println("[notifications] enqueue incident_created:", err)
	}
}

func notificationsQueueIncidentResolved(db *sql.DB, it incidents.Incident) error {
	if notificationsIsLoopOwnedIncident(it) {
		return nil
	}
	title := "Incident resolved"
	if strings.TrimSpace(it.Title) != "" {
		title = "Incident resolved: " + it.Title
	}
	body := "Incident " + it.ID
	if strings.TrimSpace(it.RootCauseKey) != "" {
		body += " (root=" + it.RootCauseKey + ")"
	}
	msg := notificationsRenderTelegramIncident(db, "incident_resolved", it, title, body)
	_, err := notificationsEnqueueEvent(
		db,
		"incident_resolved",
		"incident_resolved:"+strings.TrimSpace(it.ID),
		title,
		body,
		"success",
		it.ID,
		msg,
	)
	return err
}

func notificationsEmitIncidentResolved(db *sql.DB, it incidents.Incident) {
	if err := notificationsQueueIncidentResolved(db, it); err != nil {
		log.Println("[notifications] enqueue incident_resolved:", err)
	}
}
