package api

import (
	"database/sql"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"discoverypro/internal/alerts"
	"discoverypro/internal/incidents"
	"discoverypro/internal/mutes"
	"discoverypro/internal/pingx"
	"discoverypro/internal/settings"
	"discoverypro/internal/trusted"
)

// Phase 4.0: minimal, deterministic background loop.
//
// It evaluates current Alert Readiness root-cause groups periodically and applies safe automation policies:
//   - 4.1 auto-create incidents for sustained critical root-cause groups
//   - 4.2 auto-resolve policy-owned incidents after fresh recovery evidence
//
// All automation is OFF by default and controlled via trusted.db settings keys.
// No UI changes are required; incidents/events appear normally in timelines.

const (
	settingAutoCreateEnabled      = "auto_incidents_create_enabled"
	settingAutoResolveEnabled     = "auto_incidents_resolve_enabled"
	settingAutoCreateCriticalMins = "auto_incidents_create_critical_minutes"
	settingAutoMinOpenMins        = "auto_incidents_min_open_minutes"
	settingAutoEvalIntervalSec    = "auto_incidents_eval_interval_seconds"

	// Phase 4.3: flap protection (OFF by default)
	settingFlapCooldownEnabled = "auto_incidents_flap_cooldown_enabled"
	settingFlapDebounceEnabled = "auto_incidents_flap_debounce_enabled"
	settingFlapCooldownMins    = "auto_incidents_cooldown_after_resolve_minutes"
	settingFlapDebounceMins    = "auto_incidents_debounce_minutes"
)

func (s *Server) startAutoIncidentLoop() {
	go func() {
		// Start with a small delay so DB init settles.
		time.Sleep(800 * time.Millisecond)
		var lastInterval int
		var ticker *time.Ticker
		for {
			interval := 60
			ran := s.controlPlane.withRead(func() {
				interval = s.getAutoEvalIntervalSeconds()
			})
			if !ran {
				time.Sleep(250 * time.Millisecond)
				continue
			}
			if interval <= 0 {
				interval = 60
			}
			if ticker == nil || interval != lastInterval {
				if ticker != nil {
					ticker.Stop()
				}
				ticker = time.NewTicker(time.Duration(interval) * time.Second)
				lastInterval = interval
			}

			// Do one tick immediately on interval change.
			s.controlPlane.withRead(s.autoIncidentTick)
			<-ticker.C
		}
	}()
}

func (s *Server) getAutoEvalIntervalSeconds() int {
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		return 60
	}
	v, err := settings.Get(db, settingAutoEvalIntervalSec)
	if err != nil {
		return 60
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return 60
	}
	if n < 15 {
		return 15
	}
	if n > 600 {
		return 600
	}
	return n
}

func (s *Server) autoIncidentTick() {
	if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed {
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		return
	}

	enCreate := settings.GetBool(db, settingAutoCreateEnabled, false)
	enResolve := settings.GetBool(db, settingAutoResolveEnabled, false)
	if !enCreate && !enResolve {
		return
	}

	createMins := s.getIntSetting(db, settingAutoCreateCriticalMins, 5, 1, 120)
	minOpenMins := s.getIntSetting(db, settingAutoMinOpenMins, 5, 1, 1440)

	flapCooldownEnabled := settings.GetBool(db, settingFlapCooldownEnabled, false)
	flapDebounceEnabled := settings.GetBool(db, settingFlapDebounceEnabled, false)
	cooldownMins := s.getIntSetting(db, settingFlapCooldownMins, 10, 1, 1440)
	debounceMins := s.getIntSetting(db, settingFlapDebounceMins, createMins, 1, 120)

	// Compute the same snapshot the UI uses.
	cands, _, _, groups, _, err := s.computeAlertsReadinessSnapshot(db)
	if err != nil {
		log.Println("[auto] readiness snapshot error:", err)
		return
	}

	// Active root-cause keys for resolve decisions.
	active := map[string]bool{}
	for _, g := range groups {
		active["group:"+g.Key] = true
	}
	for _, c := range cands {
		active["alert:"+c.ID] = true
	}

	now := time.Now().UTC()

	// Unknown monitoring or mute state is not authorization to open/close
	// incidents. Use the same store the monitoring engine already owns.
	if PingDB == nil {
		return
	}

	if enCreate {
		threshold := time.Duration(createMins) * time.Minute
		if flapDebounceEnabled {
			threshold = time.Duration(debounceMins) * time.Minute
		}
		if PingV2Global != nil && PingV2Global.Engine != nil && PingV2Global.Engine.IsRunning() {
			s.autoCreateFromCriticalGroups(db, PingDB.SQL, groups, threshold, flapCooldownEnabled, time.Duration(cooldownMins)*time.Minute, now)
		}
	}
	if enResolve {
		if PingV2Global != nil && PingV2Global.Engine != nil && PingV2Global.Engine.IsRunning() {
			s.autoResolveInactiveIncidents(db, active, time.Duration(minOpenMins)*time.Minute, now)
		}
	}
}

func (s *Server) getIntSetting(db *sql.DB, key string, def int, min int, max int) int {
	if db == nil {
		return def
	}
	v, err := settings.Get(db, key)
	if err != nil {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	if n < min {
		n = min
	}
	if n > max {
		n = max
	}
	return n
}

func (s *Server) autoCreateFromCriticalGroups(db *sql.DB, muteDB *sql.DB, groups []alerts.AlertGroup, threshold time.Duration, flapCooldownEnabled bool, cooldown time.Duration, now time.Time) {
	muted := map[string]time.Time{}
	if muteDB != nil {
		var err error
		muted, err = mutes.ActiveMuteMap(muteDB, now)
		if err != nil {
			log.Println("[auto] mute state unavailable:", err)
			return
		}
	}
	// Track critical groups across ticks so we only auto-create after the state is stable.
	seenNow := map[string]bool{}
	for _, g := range groups {
		if strings.ToLower(strings.TrimSpace(g.Severity)) != "critical" {
			continue
		}
		seenNow[g.Key] = true
		s.autoMu.Lock()
		first, ok := s.autoFirstSeen[g.Key]
		if !ok {
			s.autoFirstSeen[g.Key] = now
			s.autoMu.Unlock()
			continue
		}
		s.autoMu.Unlock()
		if now.Sub(first) < threshold {
			continue
		}

		// Muted device guard: if the root-cause device (or any member device) is muted, skip auto-create.
		// Mute storage is in ping.db, so we rely on muteDB (can be nil).
		blockedByMute := !muted[mutes.NormalizeMAC(g.CauseDevice)].IsZero()
		for _, c := range g.Candidates {
			if strings.EqualFold(c.Kind, "device") && !muted[mutes.NormalizeMAC(c.EntityID)].IsZero() {
				blockedByMute = true
			}
		}
		if blockedByMute {
			continue
		}

		rootKey := "group:" + g.Key
		if flapCooldownEnabled {
			if lastID, lastAt, ok, err := incidents.LastResolvedByRootCauseKey(db, rootKey); err == nil && ok {
				if now.Sub(lastAt) < cooldown {
					// Best-effort: annotate the last resolved incident once in a while to show suppression.
					s.autoMu.Lock()
					lastNote, noted := s.autoCooldownNoted[rootKey]
					if !noted || now.Sub(lastNote) > time.Minute {
						s.autoCooldownNoted[rootKey] = now
						s.autoMu.Unlock()
						if err := incidents.AddEvent(db, lastID, "suppressed_by_cooldown", fmt.Sprintf("suppressed by cooldown (%dm)", int(cooldown.Minutes()))); err != nil {
							log.Println("[auto] cooldown incident event error:", err)
						}
					} else {
						s.autoMu.Unlock()
					}
					continue
				}
			}
		}
		req := incidents.CreateRequest{
			RootCauseKey:          rootKey,
			Title:                 strings.TrimSpace(g.Title),
			Severity:              strings.TrimSpace(g.Severity),
			Entities:              incidentEntitiesForAlertGroup(g),
			LifecycleEventType:    "auto-created",
			LifecycleEventMessage: "auto-created by policy",
		}

		it, created, err := incidents.Create(db, req)
		if err != nil {
			log.Println("[auto] create incident error:", err)
			continue
		}
		// Best-effort (BETA): emit in-app notification on actual creation.
		notificationsEmitIncidentCreated(db, it, created)
	}

	// Cleanup state for groups no longer present (or not critical).
	s.autoMu.Lock()
	for k := range s.autoFirstSeen {
		if !seenNow[k] {
			delete(s.autoFirstSeen, k)
		}
	}
	s.autoMu.Unlock()
}

func incidentEntitiesForAlertGroup(g alerts.AlertGroup) []incidents.IncidentEntity {
	out := make([]incidents.IncidentEntity, 0, 4)
	seen := map[string]bool{}
	add := func(entityType, entityID, role string) {
		entityType = strings.ToLower(strings.TrimSpace(entityType))
		entityID = strings.TrimSpace(entityID)
		role = strings.TrimSpace(role)
		if entityType == "" || entityID == "" {
			return
		}
		keyID := entityID
		if entityType == "device" {
			keyID = strings.ToLower(entityID)
		}
		key := entityType + "|" + keyID
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, incidents.IncidentEntity{EntityType: entityType, EntityID: entityID, Role: role})
	}

	basis := strings.ToLower(strings.TrimSpace(g.GroupingBasis))
	rootKind := strings.ToLower(strings.TrimSpace(g.RootKind))
	rootID := strings.TrimSpace(g.RootEntityID)

	// P0-B: the grouping decision now carries an explicit root. Preserve it in
	// the incident so per-device fallback groups do not become location-only
	// incidents and causal groups retain their verified cause device.
	if (rootKind == "device" || rootKind == "location") && rootID != "" {
		role := "root"
		if basis == "cause" && rootKind == "device" {
			role = "cause"
		}
		add(rootKind, rootID, role)
	}

	if strings.TrimSpace(g.LocationID) != "" {
		role := "affected"
		if basis == "location" && rootKind == "location" && strings.TrimSpace(g.RootEntityID) == strings.TrimSpace(g.LocationID) {
			role = "root"
		}
		add("location", g.LocationID, role)
	}
	if strings.TrimSpace(g.CauseDevice) != "" {
		add("device", g.CauseDevice, "cause")
	}
	if g.Branch != nil {
		for _, location := range g.Branch.Locations {
			add("location", location, "affected")
		}
		for _, device := range g.Branch.Confirmed {
			add("device", device.MAC, "affected")
		}
	}

	// Include affected device members for both automatic and explicit causal
	// groups. For entity fallback there is normally exactly one and it is already
	// the root; de-duplication above keeps the role deterministic.
	for _, c := range g.Candidates {
		if strings.EqualFold(strings.TrimSpace(c.Kind), "device") {
			add("device", c.EntityID, "affected")
		}
	}
	return out
}

func (s *Server) autoResolveInactiveIncidents(db *sql.DB, active map[string]bool, minOpen time.Duration, now time.Time) {
	if PingDB == nil {
		return
	}
	rows, err := PingDB.GetHealthSummary()
	if err != nil {
		return
	}
	health := make(map[string]pingx.DeviceHealth, len(rows))
	for _, item := range rows {
		health[canonicalTopologyMAC(item.DeviceID)] = item
	}
	s.autoResolveWithHealth(db, active, health, minOpen, now)
}

func (s *Server) autoResolveWithHealth(db *sql.DB, active map[string]bool, health map[string]pingx.DeviceHealth, minOpen time.Duration, now time.Time) {
	openItems, err := incidents.List(db, "open", 500)
	if err != nil {
		log.Println("[auto] list open incidents error:", err)
		return
	}
	ackItems, err := incidents.List(db, "ack", 500)
	if err != nil {
		log.Println("[auto] list ack incidents error:", err)
		return
	}
	items := append(openItems, ackItems...)
	for _, it := range items {
		if it.ID == "" {
			continue
		}
		// P0-D loop incidents are owned by the explicit device-reported
		// LOOP -> NORMAL lifecycle. Absence/staleness is not recovery, so the
		// generic readiness resolver must never auto-resolve a loop incident.
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.RootCauseKey)), "loop:") {
			continue
		}
		if active[strings.TrimSpace(it.RootCauseKey)] {
			continue
		}
		created, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(it.CreatedAt))
		if err != nil || now.Sub(created) < minOpen {
			continue
		}
		_, events, entities, err := incidents.Get(db, it.ID)
		if err != nil {
			continue
		}
		owned := false
		for _, event := range events {
			if event.Type == "auto-created" {
				owned = true
			}
		}
		if !owned {
			continue
		}
		// A missing group, mute or deleted device cannot prove recovery.
		// Require fresh healthy observations for recorded impacted devices.
		recovered, count := true, 0
		for _, entity := range entities {
			if entity.EntityType != "device" {
				continue
			}
			count++
			h, ok := health[canonicalTopologyMAC(entity.EntityID)]
			if !ok || (h.State != pingx.HealthOnline && h.State != pingx.HealthOnlineWarning) ||
				!h.UpdatedAt.After(created) || now.Sub(h.UpdatedAt) > topologyFreshness || h.UpdatedAt.After(now) {
				recovered = false
				break
			}
		}
		if !recovered || count == 0 {
			continue
		}
		resolvedIt, changed, rerr := incidents.ResolveWithLifecycleEvent(db, it.ID, "auto-resolved", "fresh monitoring confirms recovery of the affected devices")
		if rerr != nil {
			// Ignore not_found/invalid as idempotent noise.
			continue
		}
		// Best-effort (BETA): emit only when this call performed the actual
		// lifecycle transition. The auto-resolved timeline event committed in the
		// same transaction above.
		if changed {
			notificationsEmitIncidentResolved(db, resolvedIt)
		}
	}
}
