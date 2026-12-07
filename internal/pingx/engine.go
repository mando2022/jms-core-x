package pingx

import (
	"context"
	"encoding/json"
	"log"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Engine struct {
	probeBudgetMu sync.Mutex
	probeActive   int
	probeDevices  map[string]bool
	db            *DB

	running   atomic.Bool
	startedAt time.Time

	mu          sync.Mutex
	cancel      context.CancelFunc
	lifecycleWG sync.WaitGroup

	// in-memory rolling windows per device
	ringsMu sync.Mutex
	rings   map[string]*Ring

	// device registry
	devMu   sync.RWMutex
	devices map[string]TrackedDevice

	// settings
	settingsMu  sync.RWMutex
	profile     SmartPingProfile
	scheduler   Scheduler
	healthMu    sync.RWMutex
	healthState map[string]HealthState

	availabilityMu sync.Mutex
	availability   map[string]AvailabilityCounters

	rateMu         sync.Mutex
	nextProbeSlot  time.Time
	groupProbeSlot map[string]time.Time

	// registrationSeq gives every logical managed-device registration a monotonic
	// revision. In-flight probes carry the revision they started with, so a probe
	// that finishes after removal/re-addition cannot write into the new device
	// lifecycle.
	registrationSeq atomic.Uint64
}

type AvailabilityCounters struct {
	ConsecutiveFailedCycles     int
	ConsecutiveSuccessfulCycles int
}

// LookupDevice returns a snapshot of a tracked device (MAC/deviceID + IP + meta).
// It is safe to call from API handlers.
func (e *Engine) LookupDevice(deviceID string) (TrackedDevice, bool) {
	deviceID = strings.TrimSpace(deviceID)
	if e == nil || deviceID == "" {
		return TrackedDevice{}, false
	}
	e.devMu.RLock()
	defer e.devMu.RUnlock()
	d, ok := e.devices[deviceID]
	return d, ok
}

// Timeout returns the current probe timeout configured in the loaded profile.
func (e *Engine) Timeout() time.Duration {
	if e == nil {
		return 1500 * time.Millisecond
	}
	e.settingsMu.RLock()
	tms := e.profile.Global.TimeoutMs
	e.settingsMu.RUnlock()
	if tms <= 0 {
		tms = 1500
	}
	if tms > 10000 {
		tms = 10000
	}
	return time.Duration(tms) * time.Millisecond
}

type TrackedDevice struct {
	DeviceID string
	IP       string
	Meta     DevicePingMeta
	NextRun  time.Time

	// Revision is internal lifecycle identity. It is intentionally not persisted
	// or exposed through the API. A new revision is allocated when a device is
	// newly registered or when probe-affecting identity changes.
	Revision uint64
}

func NewEngine(db *DB) *Engine {
	e := &Engine{
		db:             db,
		rings:          make(map[string]*Ring),
		devices:        make(map[string]TrackedDevice),
		healthState:    make(map[string]HealthState),
		availability:   make(map[string]AvailabilityCounters),
		groupProbeSlot: make(map[string]time.Time),
	}
	// default profile baseline (smart)
	e.profile = DefaultSmartProfile()
	e.scheduler = NewTreeScheduler(e.profile, e.getHealthState, e.getParentID)
	return e
}

func DefaultSmartProfile() SmartPingProfile {
	return SmartPingProfile{
		Mode: PingModeSmart,
		Global: GlobalPingLimits{
			MaxProbesPerSecond: 300,
			MaxConcurrency:     256,
			TimeoutMs:          1500,
		},
		ByRole:    DefaultRolesProfile(),
		Groups:    map[string]GroupPingSettings{},
		UpdatedAt: time.Now().UTC(),
	}
}

func (e *Engine) IsRunning() bool { return e.running.Load() }

func (e *Engine) Status() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.settingsMu.RLock()
	defer e.settingsMu.RUnlock()

	uptime := 0
	if e.running.Load() {
		uptime = int(time.Since(e.startedAt).Seconds())
	}
	return map[string]any{
		"running":           e.running.Load(),
		"mode":              string(e.profile.Mode),
		"uptimeSeconds":     uptime,
		"lastProfileUpdate": e.profile.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func (e *Engine) LoadProfileFromDB() {
	// Pull ping_profiles.default. If anything fails, keep the in-memory defaults and log the reason.
	row := e.db.SQL.QueryRow(`SELECT mode, profile_json FROM ping_profiles WHERE id='default'`)
	var mode string
	var js string
	if err := row.Scan(&mode, &js); err != nil {
		log.Println("[pingx] LoadProfileFromDB scan error:", err)
		return
	}
	if strings.TrimSpace(js) == "" {
		log.Println("[pingx] LoadProfileFromDB empty profile_json; keeping defaults")
		return
	}

	var prof SmartPingProfile
	if err := json.Unmarshal([]byte(js), &prof); err != nil {
		// If profile_json is invalid, keep defaults but surface the error for diagnosis.
		log.Println("[pingx] LoadProfileFromDB unmarshal error:", err)
		return
	}

	if prof.ByRole == nil || len(prof.ByRole) == 0 {
		// Defensive: never run without roles; keep defaults.
		log.Println("[pingx] LoadProfileFromDB missing roles; keeping defaults")
		return
	}

	prof.Mode = PingMode(mode)
	prof.UpdatedAt = time.Now().UTC()
	prof.Global = normalizeGlobalLimits(prof.Global)

	// Backward-compatible normalization for newly introduced role fields.
	// If a persisted profile predates these fields (zeros), keep legacy behavior
	// while providing conservative defaults for RTT thresholds.
	for k, rs := range prof.ByRole {
		if rs.ProbesPerCycle <= 0 {
			rs.ProbesPerCycle = 1
		}
		if rs.ProbesPerCycle > 10 {
			rs.ProbesPerCycle = 10
		}
		if rs.OfflineAfter <= 0 {
			rs.OfflineAfter = 1
		}
		if rs.RecoverAfter <= 0 {
			rs.RecoverAfter = 1
		}
		if rs.BurstCount < 0 {
			rs.BurstCount = 0
		}
		if rs.BurstCount > 20 {
			rs.BurstCount = 20
		}
		if rs.LatencyGoodMaxMs <= 0 {
			rs.LatencyGoodMaxMs = 50
		}
		if rs.LatencyWarnMaxMs <= 0 {
			rs.LatencyWarnMaxMs = 150
		}
		if rs.LatencyDangerMaxMs <= 0 {
			rs.LatencyDangerMaxMs = 500
		}
		if rs.LossGoodMaxPct <= 0 {
			rs.LossGoodMaxPct = 5
		}
		if rs.LossWarnMaxPct <= 0 {
			rs.LossWarnMaxPct = 15
		}
		if rs.LossDangerMaxPct <= 0 {
			rs.LossDangerMaxPct = 40
		}
		prof.ByRole[k] = rs
	}

	// C2: optionally apply RoleIntervals to SmartPingProfile.ByRole (no behavior change by default)
	if e.db.GetBoolSetting("use_role_intervals", false) {
		if intervals, err := LoadRoleIntervals(e.db.SQL); err == nil {
			ApplyRoleIntervalsToProfile(&prof, intervals)
		}
	}

	e.settingsMu.Lock()
	e.profile = prof
	e.scheduler = NewTreeScheduler(e.profile, e.getHealthState, e.getParentID)
	e.settingsMu.Unlock()
	e.rateMu.Lock()
	e.nextProbeSlot = time.Time{}
	e.groupProbeSlot = make(map[string]time.Time)
	e.rateMu.Unlock()
}

func (e *Engine) SaveProfileToDB(mode PingMode, profile any) error {
	b, err := json.Marshal(profile)
	if err != nil {
		return err
	}
	var prof SmartPingProfile
	if err := json.Unmarshal(b, &prof); err != nil {
		return err
	}
	prof.Mode = mode
	prof.Global = normalizeGlobalLimits(prof.Global)
	for role, rs := range prof.ByRole {
		prof.ByRole[role] = normalizeRoleSettings(rs)
	}
	prof.UpdatedAt = time.Now().UTC()
	b, err = json.Marshal(prof)
	if err != nil {
		return err
	}
	_, err = e.db.SQL.Exec(`
		INSERT INTO ping_profiles (id, mode, profile_json, updated_at)
		VALUES ('default', ?, ?, datetime('now'))
		ON CONFLICT(id) DO UPDATE SET
			mode=excluded.mode,
			profile_json=excluded.profile_json,
			updated_at=excluded.updated_at
	`, string(mode), string(b))
	return err
}

func normalizeGlobalLimits(g GlobalPingLimits) GlobalPingLimits {
	if g.MaxProbesPerSecond <= 0 {
		g.MaxProbesPerSecond = 300
	}
	if g.MaxProbesPerSecond > 10000 {
		g.MaxProbesPerSecond = 10000
	}
	if g.MaxConcurrency <= 0 {
		g.MaxConcurrency = 256
	}
	if g.MaxConcurrency > 2048 {
		g.MaxConcurrency = 2048
	}
	if g.TimeoutMs <= 0 {
		g.TimeoutMs = 1500
	}
	if g.TimeoutMs > 10000 {
		g.TimeoutMs = 10000
	}
	return g
}

func normalizeRoleSettings(rs RolePingSettings) RolePingSettings {
	if rs.IntervalSeconds <= 0 {
		rs.IntervalSeconds = 30
	}
	if rs.OfflineAfter <= 0 {
		rs.OfflineAfter = 1
	}
	if rs.RecoverAfter <= 0 {
		rs.RecoverAfter = 1
	}
	if rs.BurstCount < 0 {
		rs.BurstCount = 0
	}
	if rs.BurstCount > 20 {
		rs.BurstCount = 20
	}
	if rs.ProbesPerCycle <= 0 {
		rs.ProbesPerCycle = 1
	}
	if rs.ProbesPerCycle > 10 {
		rs.ProbesPerCycle = 10
	}
	if rs.LatencyGoodMaxMs <= 0 {
		rs.LatencyGoodMaxMs = 50
	}
	if rs.LatencyWarnMaxMs <= 0 {
		rs.LatencyWarnMaxMs = 150
	}
	if rs.LatencyDangerMaxMs <= 0 {
		rs.LatencyDangerMaxMs = 500
	}
	if rs.LossGoodMaxPct <= 0 {
		rs.LossGoodMaxPct = 5
	}
	if rs.LossWarnMaxPct <= 0 {
		rs.LossWarnMaxPct = 15
	}
	if rs.LossDangerMaxPct <= 0 {
		rs.LossDangerMaxPct = 40
	}
	return rs
}

func (e *Engine) Start() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.running.Load() {
		return
	}
	e.lifecycleWG.Wait()
	e.running.Store(true)
	e.startedAt = time.Now()
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel

	e.LoadProfileFromDB()

	e.lifecycleWG.Add(2)
	go func() {
		defer e.lifecycleWG.Done()
		e.loop(ctx)
	}()
	go func() {
		defer e.lifecycleWG.Done()
		e.ttlLoop(ctx)
	}()
	log.Println("[pingx] engine started")
}

func (e *Engine) Stop() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopLocked()
	e.lifecycleWG.Wait()
}

// StopAndWait cancels monitoring and waits until both engine loops and any
// in-flight batch workers have returned. Restore uses this before closing
// ping.db so a cancelled probe cannot race a closed/replaced database handle.
func (e *Engine) StopAndWait() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopLocked()
	e.lifecycleWG.Wait()
}

func (e *Engine) stopLocked() {
	if !e.running.Load() {
		return
	}
	if e.cancel != nil {
		e.cancel()
	}
	e.running.Store(false)
	log.Println("[pingx] engine stopped")
}

func (e *Engine) ttlLoop(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = e.db.TTL24hCleanup()
		}
	}
}

// RegisterDevices: feed devices from trusted list (or later merged/detected).
// Existing identical registrations retain their revision; a new registration or
// probe-affecting change receives a fresh revision.
func (e *Engine) RegisterDevices(devs []TrackedDevice) {
	now := time.Now()
	e.settingsMu.RLock()
	prof := e.profile
	e.settingsMu.RUnlock()

	e.devMu.Lock()
	defer e.devMu.Unlock()

	resetLifecycle := make(map[string]bool)
	for _, d := range devs {
		d.DeviceID = strings.TrimSpace(d.DeviceID)
		if d.DeviceID == "" {
			continue
		}
		d.Meta.DeviceID = d.DeviceID
		existing, existed := e.devices[d.DeviceID]
		if existed && existing.Revision != 0 && sameTrackedRegistration(existing, d) {
			d.Revision = existing.Revision
			d.NextRun = existing.NextRun
		} else {
			d.Revision = e.nextRegistrationRevision()
			if existed {
				resetLifecycle[d.DeviceID] = true
			}
			role := d.Meta.Role
			rs, ok := prof.ByRole[role]
			if !ok {
				rs = prof.ByRole[RoleClient]
			}
			d.NextRun = now.Add(time.Duration(rs.IntervalSeconds) * time.Second)
		}
		e.devices[d.DeviceID] = d
	}

	// RegisterDevices is a legacy/additive path, but a changed registration is
	// still a new lifecycle. Do not allow its ring/health/availability state to
	// leak into the new revision.
	e.resetLifecycleStateLocked(nil, resetLifecycle)
}

func (e *Engine) nextRegistrationRevision() uint64 {
	rev := e.registrationSeq.Add(1)
	if rev == 0 { // practically impossible wraparound; reserve zero as invalid.
		rev = e.registrationSeq.Add(1)
	}
	return rev
}

func sameTrackedRegistration(a, b TrackedDevice) bool {
	return a.DeviceID == b.DeviceID && a.IP == b.IP && reflect.DeepEqual(a.Meta, b.Meta)
}

// withCurrentRegistration holds a read lock while fn runs. SyncDevices must take
// the write lock before removing/replacing a registration, so once this guard
// succeeds the protected write cannot land after that registration is removed.
func (e *Engine) withCurrentRegistration(d TrackedDevice, fn func()) bool {
	if d.DeviceID == "" || d.Revision == 0 {
		return false
	}
	e.devMu.RLock()
	cur, ok := e.devices[d.DeviceID]
	if !ok || cur.Revision != d.Revision {
		e.devMu.RUnlock()
		return false
	}
	fn()
	e.devMu.RUnlock()
	return true
}

func (e *Engine) isCurrentRegistration(d TrackedDevice) bool {
	if d.DeviceID == "" || d.Revision == 0 {
		return false
	}
	e.devMu.RLock()
	cur, ok := e.devices[d.DeviceID]
	current := ok && cur.Revision == d.Revision
	e.devMu.RUnlock()
	return current
}

func (e *Engine) updateNextRunIfCurrent(d TrackedDevice, next time.Time) bool {
	e.devMu.Lock()
	defer e.devMu.Unlock()
	cur, ok := e.devices[d.DeviceID]
	if !ok || d.Revision == 0 || cur.Revision != d.Revision {
		return false
	}
	cur.NextRun = next
	e.devices[d.DeviceID] = cur
	return true
}

// SyncDevices replaces the managed-device registry with the supplied snapshot.
// It is used by refreshFromTrusted so deleted devices stop being probed
// immediately instead of surviving forever in the in-memory registry.
func (e *Engine) SyncDevices(devs []TrackedDevice) {
	now := time.Now()
	e.settingsMu.RLock()
	prof := e.profile
	e.settingsMu.RUnlock()

	next := make(map[string]TrackedDevice, len(devs))
	resetLifecycle := make(map[string]bool)
	e.devMu.Lock()
	defer e.devMu.Unlock()
	for _, d := range devs {
		d.DeviceID = strings.TrimSpace(d.DeviceID)
		if d.DeviceID == "" {
			continue
		}
		d.Meta.DeviceID = d.DeviceID
		existing, existed := e.devices[d.DeviceID]
		if existed && existing.Revision != 0 && sameTrackedRegistration(existing, d) {
			d.Revision = existing.Revision
			if !existing.NextRun.IsZero() {
				d.NextRun = existing.NextRun
			}
		} else {
			d.Revision = e.nextRegistrationRevision()
			if existed {
				resetLifecycle[d.DeviceID] = true
			}
		}
		if d.NextRun.IsZero() {
			rs, ok := prof.ByRole[d.Meta.Role]
			if !ok {
				rs = prof.ByRole[RoleClient]
			}
			d.NextRun = now.Add(time.Duration(rs.IntervalSeconds) * time.Second)
		}
		next[d.DeviceID] = d
	}
	e.devices = next

	// Keep publication of the authoritative registry and lifecycle pruning in
	// the same write-side critical section. A worker cannot observe a new
	// revision while still seeing ring/health/availability from the old one.
	e.resetLifecycleStateLocked(next, resetLifecycle)
}

// InvalidateDevice synchronously retires one monitoring lifecycle. Once it
// returns, a worker that holds the retired revision cannot pass a guarded write.
// This is used before destructive Managed-device DB cascades so an in-flight
// probe cannot recreate monitoring rows after cleanup.
func (e *Engine) InvalidateDevice(deviceID string) bool {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false
	}
	e.devMu.Lock()
	defer e.devMu.Unlock()
	if _, ok := e.devices[deviceID]; !ok {
		return false
	}
	delete(e.devices, deviceID)
	e.resetLifecycleStateLocked(e.devices, map[string]bool{deviceID: true})
	return true
}

// resetLifecycleStateLocked requires devMu to be held for writing. keep==nil
// means only explicit reset IDs are cleared; otherwise IDs missing from keep
// are pruned as well.
func (e *Engine) resetLifecycleStateLocked(keep map[string]TrackedDevice, reset map[string]bool) {
	shouldReset := func(id string) bool {
		if reset[id] {
			return true
		}
		if keep != nil {
			_, ok := keep[id]
			return !ok
		}
		return false
	}

	e.ringsMu.Lock()
	for id := range e.rings {
		if shouldReset(id) {
			delete(e.rings, id)
		}
	}
	e.ringsMu.Unlock()

	e.healthMu.Lock()
	for id := range e.healthState {
		if shouldReset(id) {
			delete(e.healthState, id)
		}
	}
	e.healthMu.Unlock()

	e.availabilityMu.Lock()
	for id := range e.availability {
		if shouldReset(id) {
			delete(e.availability, id)
		}
	}
	e.availabilityMu.Unlock()
}

func (e *Engine) loop(ctx context.Context) {
	// Simple core loop: pick due devices, run probes with worker pool (MVP core).
	// Priority scheduler & dependency logic will be added next phase.
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		due := e.collectDue(128)
		if len(due) == 0 {
			time.Sleep(150 * time.Millisecond)
			continue
		}
		e.runBatch(ctx, due)
	}
}

func (e *Engine) collectDue(max int) []TrackedDevice {
	now := time.Now()
	e.devMu.RLock()
	defer e.devMu.RUnlock()
	out := make([]TrackedDevice, 0, max)
	for _, d := range e.devices {
		if len(out) >= max {
			break
		}
		if d.NextRun.Before(now) || d.NextRun.Equal(now) {
			out = append(out, d)
		}
	}
	return out
}

func (e *Engine) runBatch(ctx context.Context, batch []TrackedDevice) {
	e.settingsMu.RLock()
	prof := e.profile
	timeout := time.Duration(prof.Global.TimeoutMs) * time.Millisecond
	e.settingsMu.RUnlock()

	sem := make(chan struct{}, prof.Global.MaxConcurrency)
	var wg sync.WaitGroup

	for _, dev := range batch {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)

		go func(d TrackedDevice) {
			defer func() { <-sem; wg.Done() }()
			e.runOne(ctx, d, timeout)
		}(dev)
	}
	wg.Wait()
}

func (e *Engine) runOne(ctx context.Context, d TrackedDevice, timeout time.Duration) {
	// collectDue returns a registration snapshot. If SyncDevices removed or
	// replaced it before this worker starts, discard the worker immediately.
	if !e.isCurrentRegistration(d) {
		return
	}

	e.settingsMu.RLock()
	rs, ok := e.profile.ByRole[d.Meta.Role]
	e.settingsMu.RUnlock()
	if !ok {
		rs = normalizeRoleSettings(RolePingSettings{})
	} else {
		rs = normalizeRoleSettings(rs)
	}

	probes := rs.ProbesPerCycle
	if probes < 1 {
		probes = 1
	}
	if probes > 10 {
		probes = 10
	}

	var r *Ring
	if !e.withCurrentRegistration(d, func() {
		e.ringsMu.Lock()
		defer e.ringsMu.Unlock()
		r = e.rings[d.DeviceID]
		if r == nil {
			r = &Ring{Max: 60}
			e.rings[d.DeviceID] = r
		}
	}) {
		return
	}

	cycleSuccess := false
	cycleFailed := false
	runProbe := func() (success bool, current bool) {
		probeType, success, lat, errStr := e.executeRegisteredProbe(ctx, d, false)
		if ctx.Err() != nil || !e.isCurrentRegistration(d) {
			return false, false
		}
		sample := PingSample{DeviceID: d.DeviceID, ProbeType: probeType, Success: success, LatencyMs: lat, Error: errStr, At: time.Now()}
		written := e.withCurrentRegistration(d, func() {
			_ = e.db.InsertSample(sample)
			e.ringsMu.Lock()
			r.Add(sample)
			e.ringsMu.Unlock()
		})
		if !written {
			return false, false
		}
		if success {
			cycleSuccess = true
		} else {
			cycleFailed = true
		}
		return success, true
	}

	for i := 0; i < probes; i++ {
		if ctx.Err() != nil || !e.isCurrentRegistration(d) {
			return
		}
		_, current := runProbe()
		if !current {
			return
		}
	}
	// BurstOnFail is a confirmation burst for a failed monitoring cycle. It is
	// capped and globally rate-limited, and stops early on first success.
	if cycleFailed && !cycleSuccess && rs.BurstOnFail && rs.BurstCount > 0 {
		for i := 0; i < rs.BurstCount; i++ {
			if ctx.Err() != nil || !e.isCurrentRegistration(d) {
				return
			}
			success, current := runProbe()
			if !current {
				return
			}
			if success {
				break
			}
		}
	}

	var st WindowStats
	var avail AvailabilityCounters
	if !e.withCurrentRegistration(d, func() {
		e.ringsMu.Lock()
		st = r.Stats(d.DeviceID)
		e.ringsMu.Unlock()
		avail = e.recordAvailabilityCycle(d.DeviceID, cycleSuccess)
	}) {
		return
	}
	score, qualityState := ConfidenceFromStats(rs, st)

	now := time.Now()
	prevSince, prevLastChange := now, now
	var prevState, sinceS, lastChangeS string
	if !e.withCurrentRegistration(d, func() {
		row := e.db.SQL.QueryRow(`SELECT state, since, last_change FROM device_health WHERE device_id=?`, d.DeviceID)
		if err := row.Scan(&prevState, &sinceS, &lastChangeS); err == nil {
			if t, err := time.Parse(time.RFC3339Nano, sinceS); err == nil {
				prevSince = t
			}
			if t, err := time.Parse(time.RFC3339Nano, lastChangeS); err == nil {
				prevLastChange = t
			}
		}
	}) {
		return
	}

	state := ResolveHealthStateByCycle(rs, avail, HealthState(prevState), qualityState)
	since, lastChange := prevSince, prevLastChange
	if prevState == "" || HealthState(prevState) != state {
		since, lastChange = now, now
	}
	h := DeviceHealth{DeviceID: d.DeviceID, State: state, Confidence: score, Since: since, LastChange: lastChange, AvgLatencyMs: st.AvgLatency, LossRate: st.LossRate, UpdatedAt: now}
	bucket := now.UTC().Truncate(time.Minute)
	if !e.withCurrentRegistration(d, func() {
		_ = e.db.UpsertHealth(h)
		e.setHealthState(d.DeviceID, state)
		_ = e.db.InsertSnapshot(d.DeviceID, score, state, st.AvgLatency, st.LossRate, bucket)
	}) {
		return
	}

	now = time.Now()
	delay := e.scheduler.Next(&d, h.State, now)
	_ = e.updateNextRunIfCurrent(d, now.Add(delay))
}

func (e *Engine) recordAvailabilityCycle(deviceID string, success bool) AvailabilityCounters {
	e.availabilityMu.Lock()
	defer e.availabilityMu.Unlock()
	c := e.availability[deviceID]
	if success {
		c.ConsecutiveSuccessfulCycles++
		c.ConsecutiveFailedCycles = 0
	} else {
		c.ConsecutiveFailedCycles++
		c.ConsecutiveSuccessfulCycles = 0
	}
	e.availability[deviceID] = c
	return c
}

func (e *Engine) waitProbeSlot(ctx context.Context, groupID string) bool {
	e.settingsMu.RLock()
	prof := e.profile
	globalRate := normalizeGlobalLimits(prof.Global).MaxProbesPerSecond
	groupRate := 0
	if gs, ok := prof.Groups[groupID]; ok && gs.CapRPS > 0 {
		groupRate = gs.CapRPS
	}
	e.settingsMu.RUnlock()

	// Wait for the per-group cap first. Do not pre-reserve a far-future global
	// slot while this group is throttled, otherwise one slow group can block all
	// other groups from using the global budget.
	if groupRate > 0 && groupID != "" {
		if !e.waitNamedRateSlot(ctx, groupID, groupRate) {
			return false
		}
	}
	return e.waitGlobalRateSlot(ctx, globalRate)
}

func (e *Engine) waitNamedRateSlot(ctx context.Context, groupID string, rate int) bool {
	if rate <= 0 {
		return ctx.Err() == nil
	}
	e.rateMu.Lock()
	if e.groupProbeSlot == nil {
		e.groupProbeSlot = make(map[string]time.Time)
	}
	now := time.Now()
	slot := now
	if next := e.groupProbeSlot[groupID]; next.After(now) {
		slot = next
	}
	e.groupProbeSlot[groupID] = slot.Add(time.Second / time.Duration(rate))
	e.rateMu.Unlock()
	return waitUntilContext(ctx, slot)
}

func (e *Engine) waitGlobalRateSlot(ctx context.Context, rate int) bool {
	if rate <= 0 {
		return ctx.Err() == nil
	}
	e.rateMu.Lock()
	now := time.Now()
	slot := now
	if e.nextProbeSlot.After(now) {
		slot = e.nextProbeSlot
	}
	e.nextProbeSlot = slot.Add(time.Second / time.Duration(rate))
	e.rateMu.Unlock()
	return waitUntilContext(ctx, slot)
}

func waitUntilContext(ctx context.Context, slot time.Time) bool {
	if wait := time.Until(slot); wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
		}
	}
	return ctx.Err() == nil
}

// ExecuteManagedProbe applies the same global rate limit used by scheduled monitoring.
func (e *Engine) ExecuteManagedProbe(ctx context.Context, d TrackedDevice) (ProbeType, bool, int, string) {
	return e.executeRegisteredProbe(ctx, d, false)
}
func (e *Engine) ExecuteManagedICMPProbe(ctx context.Context, d TrackedDevice) (ProbeType, bool, int, string) {
	return e.executeRegisteredProbe(ctx, d, true)
}
func (e *Engine) executeRegisteredProbe(ctx context.Context, d TrackedDevice, icmpOnly bool) (ProbeType, bool, int, string) {
	if !e.isCurrentRegistration(d) {
		return ProbeICMP, false, 0, "registration changed"
	}
	for {
		e.settingsMu.RLock()
		limit := e.profile.Global.MaxConcurrency
		e.settingsMu.RUnlock()
		if limit < 1 {
			limit = 1
		}
		e.probeBudgetMu.Lock()
		if e.probeDevices == nil {
			e.probeDevices = map[string]bool{}
		}
		if e.probeActive < limit && !e.probeDevices[d.DeviceID] {
			e.probeActive++
			e.probeDevices[d.DeviceID] = true
			e.probeBudgetMu.Unlock()
			break
		}
		e.probeBudgetMu.Unlock()
		select {
		case <-ctx.Done():
			return ProbeICMP, false, 0, "probe budget cancelled"
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer func() {
		e.probeBudgetMu.Lock()
		e.probeActive--
		delete(e.probeDevices, d.DeviceID)
		e.probeBudgetMu.Unlock()
	}()
	policy := d.Meta.Policy
	if icmpOnly {
		policy = ProbePolicy{ICMPEnabled: true}
	}
	typ, ok, lat, detail := ExecuteProbePolicyWithGate(d.IP, policy, e.Timeout(), func() bool { return e.isCurrentRegistration(d) && e.waitProbeSlot(ctx, d.Meta.GroupID) })
	if !e.isCurrentRegistration(d) {
		return typ, false, 0, "registration changed"
	}
	if ctx.Err() != nil {
		return typ, false, 0, "probe cancelled"
	}
	return typ, ok, lat, detail
}

func (e *Engine) setHealthState(deviceID string, st HealthState) {
	e.healthMu.Lock()
	e.healthState[deviceID] = st
	e.healthMu.Unlock()
}

func (e *Engine) getHealthState(deviceID string) (HealthState, bool) {
	e.healthMu.RLock()
	st, ok := e.healthState[deviceID]
	e.healthMu.RUnlock()
	return st, ok
}

func (e *Engine) getParentID(deviceID string) *string {
	e.devMu.RLock()
	d, ok := e.devices[deviceID]
	e.devMu.RUnlock()
	if !ok {
		return nil
	}
	return d.Meta.ParentID
}
func (e *Engine) DebugScheduler() []SchedulerDebugInfo {
	now := time.Now()

	e.devMu.RLock()
	defer e.devMu.RUnlock()

	out := make([]SchedulerDebugInfo, 0, len(e.devices))

	for _, d := range e.devices {
		// health
		health := HealthOnline
		if st, ok := e.getHealthState(d.DeviceID); ok {
			health = st
		}

		// interval
		delay := e.scheduler.Next(&d, health, now)

		// reasons (best-effort تفسير)
		reasons := []string{
			"role:" + string(d.Meta.Role),
		}

		if d.Meta.Priority != nil {
			reasons = append(reasons, "priority:"+itoa(*d.Meta.Priority))
		}

		if d.Meta.ParentID != nil {
			if pst, ok := e.getHealthState(*d.Meta.ParentID); ok && pst == HealthOffline {
				reasons = append(reasons, "parent:offline -> throttle")
			}
		}

		if health == HealthOffline {
			reasons = append(reasons, "health:offline -> boost")
		} else if health == HealthDegraded {
			reasons = append(reasons, "health:degraded -> boost")
		}

		out = append(out, SchedulerDebugInfo{
			DeviceID:       d.DeviceID,
			Role:           d.Meta.Role,
			GroupID:        d.Meta.GroupID,
			ParentID:       d.Meta.ParentID,
			Priority:       d.Meta.Priority,
			Health:         health,
			NextIntervalMs: delay.Milliseconds(),
			Reasons:        reasons,
			NextRunAt:      d.NextRun,
		})
	}

	return out
}

// Profile returns a read-only copy of the active Smart Ping Profile
func (e *Engine) Profile() SmartPingProfile {
	e.settingsMu.RLock()
	defer e.settingsMu.RUnlock()
	return e.profile
}

// priorityFromEffective
func priorityFromEffective(p string) *int {
	switch p {
	case "HIGH":
		v := 1
		return &v
	case "NORMAL":
		v := 3
		return &v
	case "LOW":
		v := 5
		return &v
	default:
		return nil
	}
}
