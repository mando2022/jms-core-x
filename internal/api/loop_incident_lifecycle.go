package api

import (
	"database/sql"
	"fmt"
	"log"
	"strings"
	"time"

	"discoverypro/internal/incidents"
	"discoverypro/internal/sniffer"
	"discoverypro/internal/trusted"
)

// P0-D loop lifecycle.
//
// Only an explicit fresh UBNT LOOP/NORMAL state drives a transition. The
// announcement store deliberately removes LoopStatus when the UBNT observation
// expires; absence/staleness therefore never means recovery. Persisted state in
// trusted.db makes restart behavior deterministic and prevents a service restart
// from re-emitting loop_started for an unchanged loop.

type loopLifecycleState struct {
	MAC          string
	State        string
	Detail       string
	IncidentID   string
	Generation   int
	FirstSeenAt  string
	LastSeenAt   string
	Transitioned string
}

func normalizeLoopMAC(mac string) string {
	return strings.ToLower(strings.TrimSpace(mac))
}

func loopRootCauseKey(mac string) string {
	return "loop:device:" + normalizeLoopMAC(mac)
}

func loadLoopLifecycleState(db *sql.DB, mac string) (loopLifecycleState, bool, error) {
	var st loopLifecycleState
	mac = normalizeLoopMAC(mac)
	if db == nil || mac == "" {
		return st, false, nil
	}
	err := db.QueryRow(`
		SELECT mac, state, COALESCE(detail,''), COALESCE(incident_id,''), generation,
		       COALESCE(first_seen_at,''), COALESCE(last_seen_at,''), COALESCE(transitioned_at,'')
		FROM notification_loop_state WHERE mac=?
	`, mac).Scan(&st.MAC, &st.State, &st.Detail, &st.IncidentID, &st.Generation, &st.FirstSeenAt, &st.LastSeenAt, &st.Transitioned)
	if err == sql.ErrNoRows {
		return loopLifecycleState{MAC: mac, State: "unknown"}, false, nil
	}
	if err != nil {
		return st, false, err
	}
	st.State = strings.ToLower(strings.TrimSpace(st.State))
	return st, true, nil
}

func saveLoopLifecycleState(db *sql.DB, st loopLifecycleState, now time.Time) error {
	if db == nil {
		return errorsLoopDBNotReady
	}
	st.MAC = normalizeLoopMAC(st.MAC)
	st.State = strings.ToLower(strings.TrimSpace(st.State))
	st.Detail = strings.TrimSpace(st.Detail)
	st.IncidentID = strings.TrimSpace(st.IncidentID)
	if st.MAC == "" || (st.State != "loop" && st.State != "normal" && st.State != "unknown") {
		return fmt.Errorf("invalid loop state")
	}
	nowS := now.UTC().Format(time.RFC3339)
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	_, err := db.Exec(`
		INSERT INTO notification_loop_state
		(mac, state, detail, incident_id, generation, first_seen_at, last_seen_at, transitioned_at, updated_at)
		VALUES (?, ?, ?, ?, ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), ?)
		ON CONFLICT(mac) DO UPDATE SET
			state=excluded.state,
			detail=excluded.detail,
			incident_id=excluded.incident_id,
			generation=excluded.generation,
			first_seen_at=excluded.first_seen_at,
			last_seen_at=excluded.last_seen_at,
			transitioned_at=excluded.transitioned_at,
			updated_at=excluded.updated_at
	`, st.MAC, st.State, st.Detail, st.IncidentID, st.Generation, st.FirstSeenAt, st.LastSeenAt, st.Transitioned, nowS)
	return err
}

var errorsLoopDBNotReady = fmt.Errorf("trusted db not ready")

func findActiveIncidentByRootCause(db *sql.DB, rootKey string) (incidents.Incident, bool) {
	if db == nil || strings.TrimSpace(rootKey) == "" {
		return incidents.Incident{}, false
	}
	var it incidents.Incident
	var status string
	var resolved sql.NullString
	err := db.QueryRow(`
		SELECT id, root_cause_key, title, severity, status, created_at, updated_at, resolved_at
		FROM incidents
		WHERE root_cause_key=? AND status IN ('open','ack')
		ORDER BY datetime(updated_at) DESC LIMIT 1
	`, rootKey).Scan(&it.ID, &it.RootCauseKey, &it.Title, &it.Severity, &status, &it.CreatedAt, &it.UpdatedAt, &resolved)
	if err != nil {
		return incidents.Incident{}, false
	}
	it.Status = incidents.IncidentStatus(strings.ToLower(strings.TrimSpace(status)))
	if resolved.Valid {
		v := strings.TrimSpace(resolved.String)
		it.ResolvedAt = &v
	}
	return it, true
}

func loopDeviceContext(db *sql.DB, mac, announcedName string) (name, locationID string) {
	mac = strings.TrimSpace(mac)
	name = strings.TrimSpace(announcedName)
	if db == nil || mac == "" {
		if name == "" {
			name = mac
		}
		return name, ""
	}
	var managedName string
	_ = db.QueryRow(`SELECT COALESCE(name,'') FROM trusted_devices WHERE lower(mac)=lower(?) LIMIT 1`, mac).Scan(&managedName)
	if strings.TrimSpace(managedName) != "" {
		name = strings.TrimSpace(managedName)
	}
	_ = db.QueryRow(`
		SELECT g.id
		FROM device_group_memberships m
		JOIN groups g ON g.id=m.group_id
		WHERE lower(m.mac)=lower(?) AND g.group_type='location'
		ORDER BY g.name ASC LIMIT 1
	`, mac).Scan(&locationID)
	if name == "" {
		name = mac
	}
	return name, strings.TrimSpace(locationID)
}

func loopIncidentEntities(mac, locationID string) []incidents.IncidentEntity {
	out := []incidents.IncidentEntity{{EntityType: "device", EntityID: strings.TrimSpace(mac), Role: "root"}}
	if strings.TrimSpace(locationID) != "" {
		out = append(out, incidents.IncidentEntity{EntityType: "location", EntityID: strings.TrimSpace(locationID), Role: "affected"})
	}
	return out
}

func loopNotificationBody(it incidents.Incident, mac, detail string) string {
	body := "Device " + strings.TrimSpace(mac)
	if strings.TrimSpace(detail) != "" {
		body += " (" + strings.TrimSpace(detail) + ")"
	}
	if strings.TrimSpace(it.ID) != "" {
		body += " • Incident " + strings.TrimSpace(it.ID)
	}
	return body
}

func loopStateRefreshDue(st loopLifecycleState, detail string, now time.Time) bool {
	if strings.TrimSpace(detail) != strings.TrimSpace(st.Detail) {
		return true
	}
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(st.LastSeenAt))
	if err != nil {
		return true
	}
	return now.Sub(last) >= 30*time.Second
}

func processLoopObservation(db *sql.DB, mac, announcedName, observedState, detail string, now time.Time) error {
	mac = normalizeLoopMAC(mac)
	observedState = strings.ToLower(strings.TrimSpace(observedState))
	detail = strings.TrimSpace(detail)
	if db == nil || mac == "" {
		return nil
	}
	if observedState != "loop" && observedState != "normal" {
		// Stale/absent/unknown is deliberately not recovery.
		return nil
	}

	prev, existed, err := loadLoopLifecycleState(db, mac)
	if err != nil {
		return err
	}
	nowS := now.UTC().Format(time.RFC3339)

	if observedState == "loop" {
		if existed && prev.State == "loop" {
			// The device is still explicitly reporting LOOP. Keep the existing
			// lifecycle only while an active incident for this root still exists.
			// If an operator manually resolved it (or it disappeared for any other
			// reason), persistent LOOP must not become silent: start a new incident
			// generation on this observation.
			if active, ok := findActiveIncidentByRootCause(db, loopRootCauseKey(mac)); ok {
				prev.IncidentID = active.ID
				if !loopStateRefreshDue(prev, detail, now) {
					return nil
				}
				prev.Detail = detail
				prev.LastSeenAt = nowS
				return saveLoopLifecycleState(db, prev, now)
			}
		}

		name, locationID := loopDeviceContext(db, mac, announcedName)
		req := incidents.CreateRequest{
			RootCauseKey:          loopRootCauseKey(mac),
			Title:                 "Loop detected: " + name,
			Severity:              "critical",
			Entities:              loopIncidentEntities(mac, locationID),
			LifecycleEventType:    "loop_started",
			LifecycleEventMessage: "loop reported by device",
		}
		it, _, err := incidents.Create(db, req)
		if err != nil {
			return err
		}
		nextGen := prev.Generation + 1
		title := "Loop detected: " + name
		body := loopNotificationBody(it, mac, detail)
		msg := notificationsRenderTelegramIncident(db, "loop_started", it, title, body)
		if _, err := notificationsEnqueueEvent(db, "loop_started", fmt.Sprintf("loop_started:%s:%d", mac, nextGen), title, body, "critical", it.ID, msg); err != nil {
			return err
		}
		if err := notificationsMarkLatestIncidentLifecycleSourceProcessed(db, it.ID, "loop_started"); err != nil {
			return err
		}

		first := prev.FirstSeenAt
		if first == "" || prev.State != "loop" {
			first = nowS
		}
		return saveLoopLifecycleState(db, loopLifecycleState{
			MAC:          mac,
			State:        "loop",
			Detail:       detail,
			IncidentID:   it.ID,
			Generation:   nextGen,
			FirstSeenAt:  first,
			LastSeenAt:   nowS,
			Transitioned: nowS,
		}, now)
	}

	// Explicit NORMAL. An initial NORMAL establishes baseline only and emits
	// nothing. A NORMAL after a persisted LOOP is the only recovery transition.
	if !existed || prev.State != "loop" {
		if existed && prev.State == "normal" && !loopStateRefreshDue(prev, "", now) {
			return nil
		}
		prev.MAC = mac
		prev.State = "normal"
		prev.Detail = ""
		prev.LastSeenAt = nowS
		if prev.Transitioned == "" {
			prev.Transitioned = nowS
		}
		return saveLoopLifecycleState(db, prev, now)
	}

	it := incidents.Incident{}
	incidentID := strings.TrimSpace(prev.IncidentID)
	if incidentID == "" {
		if found, ok := findActiveIncidentByRootCause(db, loopRootCauseKey(mac)); ok {
			incidentID = found.ID
			it = found
		}
	}
	if incidentID != "" {
		resolved, _, err := incidents.ResolveWithLifecycleEvent(db, incidentID, "loop_cleared", "device explicitly reported NORMAL")
		if err != nil {
			return err
		}
		it = resolved
	}

	name, _ := loopDeviceContext(db, mac, announcedName)
	title := "Loop cleared: " + name
	body := loopNotificationBody(it, mac, prev.Detail)
	nextGen := prev.Generation + 1
	msg := "[SUCCESS] " + title + "\n" + body
	if strings.TrimSpace(it.ID) != "" {
		msg = notificationsRenderTelegramIncident(db, "loop_cleared", it, title, body)
	}
	if _, err := notificationsEnqueueEvent(db, "loop_cleared", fmt.Sprintf("loop_cleared:%s:%d", mac, nextGen), title, body, "success", it.ID, msg); err != nil {
		return err
	}
	if strings.TrimSpace(it.ID) != "" {
		if err := notificationsMarkLatestIncidentLifecycleSourceProcessed(db, it.ID, "loop_cleared"); err != nil {
			return err
		}
	}
	prev.State = "normal"
	prev.Detail = ""
	prev.IncidentID = it.ID
	prev.Generation = nextGen
	prev.LastSeenAt = nowS
	prev.Transitioned = nowS
	return saveLoopLifecycleState(db, prev, now)
}

func (s *Server) loopIncidentLifecycleTick() {
	db := trusted.DB()
	if db == nil {
		return
	}
	rows := sniffer.GetAnnouncementDevicesSnapshot().Devices
	now := time.Now().UTC()
	for _, d := range rows {
		state := strings.ToLower(strings.TrimSpace(d.LoopStatus))
		if state != "loop" && state != "normal" {
			continue
		}
		name := strings.TrimSpace(d.Hostname)
		if name == "" {
			name = strings.TrimSpace(d.Model)
		}
		if err := processLoopObservation(db, d.MAC, name, state, d.LoopDetail, now); err != nil {
			log.Println("[loop-lifecycle]", d.MAC, err)
		}
	}
}

func (s *Server) startLoopIncidentLifecycle() {
	go func() {
		time.Sleep(time.Second)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			ran := s.controlPlane.withRead(func() {
				if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); allowed {
					s.loopIncidentLifecycleTick()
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
