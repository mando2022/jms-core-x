package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/deviceactions"
	"discoverypro/internal/pingx"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

var managementReadBudget = make(chan struct{}, 8)

// OpenWrt uses the ordinary SSH engine first whenever its approved capability
// includes SSH. Other families keep their declared order.
func orderedRebootMethods(cap deviceactions.GroupActionCapability) []deviceactions.ActionMethod {
	openwrt := false
	for _, m := range cap.Methods {
		if m.Type == deviceactions.MethodAdapter && m.Adapter == string(deviceactions.ProfileOpenWrtUBUS) {
			openwrt = true
		}
	}
	out := append([]deviceactions.ActionMethod(nil), cap.Methods...)
	if !openwrt {
		return out
	}
	out = nil
	for _, m := range cap.Methods {
		if m.Type == deviceactions.MethodSSH {
			out = append(out, m)
		}
	}
	for _, m := range cap.Methods {
		if m.Type != deviceactions.MethodSSH {
			out = append(out, m)
		}
	}
	return out
}

func uptimeReset(before, after, elapsed int64) bool {
	return before >= 0 && after >= 0 && after+20 < before+max(int64(0), elapsed)
}

func freshMonitoringOnline(mac, ip string) bool {
	if PingV2Global == nil || PingV2Global.DB == nil || PingV2Global.Engine == nil {
		return false
	}
	d, ok := PingV2Global.Engine.LookupDevice(mac)
	if !ok || d.IP != ip {
		return false
	}
	var state, at string
	if e := PingV2Global.DB.SQL.QueryRow(`SELECT state,updated_at FROM device_health WHERE device_id=?`, d.DeviceID).Scan(&state, &at); e != nil {
		return false
	}
	t, e := time.Parse(time.RFC3339Nano, at)
	if e != nil {
		return false
	}
	age := time.Since(t)
	var success int
	var sampleAt string
	if e := PingV2Global.DB.SQL.QueryRow(`SELECT success,at FROM ping_samples WHERE device_id=? ORDER BY at DESC,rowid DESC LIMIT 1`, d.DeviceID).Scan(&success, &sampleAt); e != nil || success != 1 {
		return false
	}
	sampleTime, e := time.Parse(time.RFC3339Nano, sampleAt)
	if e != nil || time.Since(sampleTime) < 0 || time.Since(sampleTime) > 90*time.Second {
		return false
	}
	return age >= 0 && age <= 90*time.Second && (state == "online" || state == "online_warning" || state == "degraded")
}

// One ICMP attempt for an offline/stale device. No management request is issued
// after a missing response. A new schedule occurrence gets a new decision.
func rebootOnlineEligible(mac, ip string) (bool, string) {
	return rebootOnlineEligibleWithProbe(mac, ip, func(ctx context.Context, d pingx.TrackedDevice) (bool, string) {
		_, success, _, detail := PingV2Global.Engine.ExecuteManagedICMPProbe(ctx, d)
		return success, detail
	})
}

func rebootOnlineEligibleWithProbe(mac, ip string, probe func(context.Context, pingx.TrackedDevice) (bool, string)) (bool, string) {
	if freshMonitoringOnline(mac, ip) {
		return true, "fresh monitoring response"
	}
	if PingV2Global == nil || PingV2Global.Engine == nil {
		return false, "monitoring engine unavailable"
	}
	d, ok := PingV2Global.Engine.LookupDevice(mac)
	if !ok || d.IP != ip {
		var err error
		d, err = PingV2Global.reconcileRebootRegistration(mac, ip)
		if err != nil {
			return false, "monitoring registration reconciliation failed: " + err.Error()
		}
		// Do not reuse old health: continue to one revision-guarded ICMP probe.
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	success, detail := probe(ctx, d)
	if success {
		return true, "ICMP response"
	}
	lower := strings.ToLower(detail)
	for _, v := range []string{"registration", "cancel", "rate", "no probe"} {
		if strings.Contains(lower, v) {
			return false, "ICMP check unavailable: " + v
		}
	}
	return false, "no ICMP response"
}

// Revision trigger avoids rebuilding an N-device topology plan for every item.
type rebootTopologyCache struct {
	revision int64
	steps    map[string]topology.DeviceExecutionStep
}

func newRebootTopologyCache() *rebootTopologyCache { return &rebootTopologyCache{revision: -1} }
func initRebootOperationsSchema() error {
	_, e := trusted.DB().Exec(`CREATE TABLE IF NOT EXISTS device_uptime_observations(mac TEXT PRIMARY KEY,revision TEXT NOT NULL,payload TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS device_action_topology_revision(id INTEGER PRIMARY KEY,revision INTEGER NOT NULL);
 INSERT OR IGNORE INTO device_action_topology_revision VALUES(1,0);
 CREATE TRIGGER IF NOT EXISTS action_topology_insert AFTER INSERT ON device_topology_links BEGIN UPDATE device_action_topology_revision SET revision=revision+1 WHERE id=1;END;
 CREATE TRIGGER IF NOT EXISTS action_topology_update AFTER UPDATE ON device_topology_links BEGIN UPDATE device_action_topology_revision SET revision=revision+1 WHERE id=1;END;
 CREATE TRIGGER IF NOT EXISTS action_topology_delete AFTER DELETE ON device_topology_links BEGIN UPDATE device_action_topology_revision SET revision=revision+1 WHERE id=1;END;`)
	return e
}
func (c *rebootTopologyCache) validate(item rebootPreflightItem, all []string, mode topology.DeviceOrderMode) error {
	var revision int64
	if e := trusted.DB().QueryRow(`SELECT revision FROM device_action_topology_revision WHERE id=1`).Scan(&revision); e != nil {
		return e
	}
	if revision != c.revision {
		p, e := topology.PlanDeviceExecution(trusted.DB(), all, mode)
		if e != nil {
			return e
		}
		c.steps = map[string]topology.DeviceExecutionStep{}
		for _, v := range p.Steps {
			c.steps[deviceactions.CanonicalMAC(v.MAC)] = v
		}
		c.revision = revision
	}
	st, ok := c.steps[deviceactions.CanonicalMAC(item.MAC)]
	if !ok || deviceactions.CanonicalMAC(st.ParentMAC) != deviceactions.CanonicalMAC(item.ParentMAC) || st.Depth != item.Depth || !sameStringSlice(st.Ancestors, item.Ancestors) {
		return errors.New("configuration_changed: topology path changed")
	}
	return nil
}

type uptimeObservation struct {
	MAC              string    `json:"mac"`
	Name             string    `json:"name"`
	IP               string    `json:"ip"`
	Status           string    `json:"status"`
	Reason           string    `json:"reason,omitempty"`
	CheckedAt        time.Time `json:"checked_at"`
	ObservedAt       time.Time `json:"observed_at"`
	Seconds          *int64    `json:"seconds,omitempty"`
	EstimatedSeconds *int64    `json:"estimated_seconds,omitempty"`
	Online           bool      `json:"online"`
	RecoveryToken    string    `json:"-"`
	RecoveryResult   string    `json:"recovery_result,omitempty"`
	Revision         string    `json:"-"`
}

func observationRevision(mac string) (string, error) {
	d, e := managedByMAC(mac)
	if e != nil {
		return "", e
	}
	return observationRevisionForDevice(d)
}
func observationRevisionForDevice(d trusted.DeviceInfo) (string, error) {
	mac := d.MAC
	cap, e := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), mac, deviceactions.ActionReboot)
	if e != nil {
		return "", e
	}
	_, summary, e := deviceactions.ResolveEffectiveCredential(trusted.DB(), mac, cap.GroupID, deviceactions.ActionReboot)
	if e != nil {
		return "", e
	}
	if !cap.Enabled {
		return "", errors.New("firmware reboot capability disabled")
	}
	cred, _, e := deviceactions.ResolveEffectiveCredential(trusted.DB(), mac, cap.GroupID, deviceactions.ActionReboot)
	if e != nil {
		return "", errors.New("effective credentials unavailable")
	}
	if _, why, ok := firstReadyMethod(cap, cred); !ok {
		return "", fmt.Errorf("no ready management method: %s", why)
	}
	raw := fmt.Sprintf("%s|%s|%s|%s|%s", d.IPv4, cap.GroupID, cap.UpdatedAt, summary.UpdatedAt, summary.GroupRevision)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))), nil
}
func loadObservation(mac string) (uptimeObservation, bool) {
	var raw, revision string
	var o uptimeObservation
	e := trusted.DB().QueryRow(`SELECT revision,payload FROM device_uptime_observations WHERE mac=?`, deviceactions.CanonicalMAC(mac)).Scan(&revision, &raw)
	if e != nil || json.Unmarshal([]byte(raw), &o) != nil {
		return o, false
	}
	o.Revision = revision
	// RecoveryToken is internal, stored separately in the payload without exposing it.
	var internal struct {
		Token string `json:"recovery_token"`
	}
	_ = json.Unmarshal([]byte(raw), &internal)
	o.RecoveryToken = internal.Token
	return o, true
}
func saveObservation(o uptimeObservation) error {
	raw, _ := json.Marshal(o)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["recovery_token"] = o.RecoveryToken
	raw, _ = json.Marshal(m)
	_, e := trusted.DB().Exec(`INSERT INTO device_uptime_observations(mac,revision,payload)VALUES(?,?,?) ON CONFLICT(mac)DO UPDATE SET revision=excluded.revision,payload=excluded.payload`, deviceactions.CanonicalMAC(o.MAC), o.Revision, string(raw))
	return e
}

var accessChecks = struct {
	sync.Mutex
	active map[string]bool
}{active: map[string]bool{}}
var accessCheckSlots = make(chan struct{}, 4)

func (s *Server) queueAccessCheck(mac, token string) bool {
	if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed {
		return false
	}
	mac = deviceactions.CanonicalMAC(mac)
	if _, e := deviceactions.ReservationForMAC(trusted.DB(), mac); e == nil {
		return false
	}
	accessChecks.Lock()
	if accessChecks.active[mac] {
		accessChecks.Unlock()
		return false
	}
	select {
	case accessCheckSlots <- struct{}{}:
	default:
		accessChecks.Unlock()
		return false
	}
	accessChecks.active[mac] = true
	accessChecks.Unlock()
	go func() {
		defer func() {
			<-accessCheckSlots
			accessChecks.Lock()
			delete(accessChecks.active, mac)
			accessChecks.Unlock()
		}()
		s.controlPlane.withNetworkRead(context.Background(), 20*time.Second, func(ctx context.Context) {
			if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed {
				return
			}
			d, e := managedByMAC(mac)
			if e != nil {
				return
			}
			rev, e := observationRevision(mac)
			if e != nil {
				return
			}
			observationDB := trusted.DB()
			previous, _ := loadObservation(mac)
			o := uptimeObservation{MAC: mac, Name: d.Name, IP: d.IPv4, Revision: rev, Status: "checking", CheckedAt: time.Now().UTC(), RecoveryToken: token}
			if previous.Revision == rev {
				o.Seconds = previous.Seconds
				o.ObservedAt = previous.ObservedAt
				o.RecoveryResult = previous.RecoveryResult
			}
			if e := saveObservation(o); e != nil {
				return
			}
			if online, why := rebootOnlineEligible(mac, d.IPv4); !online {
				o.Status = "offline"
				o.Reason = why
			} else {
				cap, e := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), mac, deviceactions.ActionReboot)
				if e != nil {
					o.Status = "configuration_error"
					o.Reason = "Reboot capability unavailable"
				} else {
					cred, _, e := deviceactions.ResolveEffectiveCredential(trusted.DB(), mac, cap.GroupID, deviceactions.ActionReboot)
					if e != nil {
						o.Status = "configuration_error"
						o.Reason = "Effective credentials unavailable"
					} else {
						up, ok, _, e := uptimeAcrossMethodsContext(ctx, mac, d.IPv4, cap, cred)
						switch {
						case e != nil && deviceactions.IsAuthError(e):
							o.Status = "authentication_failed"
							o.Reason = "Device rejected the current login or command"
						case e != nil && deviceactions.IsSecurityError(e):
							o.Status = "ssh_key_changed"
							o.Reason = "SSH host key approval required"
						case e != nil:
							o.Status = "connection_failed"
							o.Reason = "Management connection or uptime read failed"
						case !ok:
							o.Status = "uptime_unsupported"
							o.Reason = "No enabled method returned supported uptime"
						default:
							o.Status = "ready"
							o.Seconds = &up
							o.ObservedAt = time.Now().UTC()
							if previous.Seconds != nil && previous.Revision == rev {
								elapsed := int64(o.ObservedAt.Sub(previous.ObservedAt).Seconds())
								if uptimeReset(*previous.Seconds, up, elapsed) {
									o.RecoveryResult = "restart_observed"
								} else {
									o.RecoveryResult = "uptime_continued"
								}
							}
						}
					}
				}
			}
			o.CheckedAt = time.Now().UTC()
			if ctx.Err() != nil {
				// Allow the scheduler to resume the read after the maintenance
				// window or time budget without leaving a stale checking state.
				o.Status, o.Reason = "unverified", "Management check was interrupted"
				o.RecoveryToken = ""
			}
			current, e := observationRevision(mac)
			if e != nil || current != rev || trusted.DB() != observationDB {
				return
			}
			_ = saveObservation(o)
		})
	}()
	return true
}

func recoveryToken(mac string) string {
	if PingV2Global == nil || PingV2Global.DB == nil {
		return ""
	}
	var state, since string
	if e := PingV2Global.DB.SQL.QueryRow(`SELECT state,since FROM device_health WHERE device_id=?`, mac).Scan(&state, &since); e != nil {
		return ""
	}
	// State transitions to degraded do not imply a restart. Re-read only after a
	// monitored offline interval, or when no durable observation exists.
	if state == "offline" || state == "likely_offline" {
		return "offline:" + since
	}
	var recovered string
	if e := PingV2Global.DB.SQL.QueryRow(`SELECT recovered_at FROM device_recoveries WHERE device_id=?`, mac).Scan(&recovered); e == nil {
		return "recovered:" + recovered
	}
	return ""
}
func (s *Server) startRebootOperations() {
	if e := initRebootOperationsSchema(); e != nil {
		log.Printf("reboot operations schema initialization failed: %v", e)
		return
	}
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			s.controlPlane.withRead(func() {
				if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed {
					return
				}
				devices, e := trusted.GetAll()
				if e != nil {
					return
				}
				for _, d := range devices {
					o, ok := loadObservation(d.MAC)
					rev, e := observationRevisionForDevice(d)
					if e != nil {
						continue
					}
					token := recoveryToken(d.MAC)
					if strings.HasPrefix(token, "offline:") {
						if ok && token != o.RecoveryToken {
							o.RecoveryToken = token
							_ = saveObservation(o)
						}
						continue
					}
					if !freshMonitoringOnline(d.MAC, d.IPv4) {
						continue
					}
					recoveredAt, _ := time.Parse(time.RFC3339Nano, strings.TrimPrefix(token, "recovered:"))
					if strings.HasPrefix(token, "recovered:") && time.Since(recoveredAt) < 20*time.Second {
						continue
					}
					stableRecovery := strings.HasPrefix(token, "recovered:") && recoveredAt.After(o.CheckedAt)
					if !ok || rev != o.Revision || stableRecovery || strings.HasPrefix(o.RecoveryToken, "offline:") {
						nextToken := "online"
						if strings.HasPrefix(token, "recovered:") {
							nextToken = token
						}
						s.queueAccessCheck(d.MAC, nextToken)
					}
				}
			})
		}
	}()
}
func (s *Server) handleAccessCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		MAC string `json:"mac"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	if _, e := managedByMAC(req.MAC); e != nil {
		http.Error(w, "device not found", 404)
		return
	}
	if !s.queueAccessCheck(req.MAC, "manual") {
		writeRebootJSON(w, 409, map[string]any{"error": "check already active or read queue full"})
		return
	}
	writeRebootJSON(w, 202, map[string]any{"status": "queued"})
}
func nextAutoOccurrence(c autoRebootSchedule, now time.Time) (time.Time, bool) {
	if !c.Enabled {
		return time.Time{}, false
	}
	loc, e := time.LoadLocation(autoRebootTimezone)
	if e != nil {
		return time.Time{}, false
	}
	local := now.In(loc)
	hhmm, e := time.Parse("15:04", c.Time)
	if e != nil {
		return time.Time{}, false
	}
	for n := 0; n < 8; n++ {
		day := local.AddDate(0, 0, n)
		candidate := time.Date(day.Year(), day.Month(), day.Day(), hhmm.Hour(), hhmm.Minute(), 0, 0, loc)
		if candidate.After(now) && (c.Cadence == "daily" || int(day.Weekday()) == c.Weekday) {
			return candidate.UTC(), true
		}
	}
	return time.Time{}, false
}
func (s *Server) handleRebootOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	// Select active IDs directly: a busy system must not hide an old active batch
	// behind a limit of recent finished batches.
	rows, e := trusted.DB().Query(`SELECT id FROM device_action_batches WHERE state IN ('pending','running','cancel_requested') ORDER BY requested_at`)
	if e != nil {
		http.Error(w, "operations unavailable", 500)
		return
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			rows.Close()
			http.Error(w, "operations unavailable", 500)
			return
		}
		ids = append(ids, id)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		http.Error(w, "operations unavailable", 500)
		return
	}
	active := []deviceactions.ActionBatch{}
	for _, id := range ids {
		b, e := deviceactions.GetBatch(trusted.DB(), id)
		if e != nil {
			http.Error(w, "operations unavailable", 500)
			return
		}
		active = append(active, b)
	}
	var next any
	var nextAt time.Time
	for _, c := range loadAutoRebootPolicy().Schedules {
		if at, ok := nextAutoOccurrence(c, time.Now()); ok && (nextAt.IsZero() || at.Before(nextAt)) {
			nextAt = at
			next = map[string]any{"id": c.ID, "name": c.Name, "at": at, "timezone": autoRebootTimezone}
		}
	}
	if r.URL.Query().Get("summary") == "1" {
		compact := make([]map[string]any, 0, len(active))
		for _, batch := range active {
			completed := 0
			for _, item := range batch.Items {
				switch item.State {
				case "pending", "running", "sending", "verifying":
				default:
					completed++
				}
			}
			compact = append(compact, map[string]any{"id": batch.ID, "source": batch.Source, "state": batch.State, "total_items": batch.TotalItems, "completed_items": completed, "options": map[string]any{"schedule_name": batch.Options["schedule_name"]}})
		}
		writeRebootJSON(w, 200, map[string]any{"active": compact, "next": next, "devices": []uptimeObservation{}, "server_time": time.Now().UTC()})
		return
	}
	devices, e := trusted.GetAll()
	if e != nil {
		http.Error(w, "devices unavailable", 500)
		return
	}
	obs := []uptimeObservation{}
	for _, d := range devices {
		if mac := r.URL.Query().Get("mac"); mac != "" && deviceactions.CanonicalMAC(mac) != deviceactions.CanonicalMAC(d.MAC) {
			continue
		}
		o, ok := loadObservation(d.MAC)
		rev, e := observationRevisionForDevice(d)
		if !ok || e != nil || rev != o.Revision {
			o = uptimeObservation{MAC: d.MAC, Name: d.Name, IP: d.IPv4, Status: "not_checked"}
			if e != nil {
				o.Status = "configuration_error"
				o.Reason = "Select a supported firmware capability and effective credentials"
				if strings.Contains(e.Error(), "no ready management method") || strings.Contains(e.Error(), "capability disabled") {
					o.Reason = e.Error()
				}
			}
		}
		accessChecks.Lock()
		checking := accessChecks.active[deviceactions.CanonicalMAC(d.MAC)]
		accessChecks.Unlock()
		if checking {
			o.Status = "checking"
		} else if o.Status == "checking" {
			o.Status = "interrupted"
			o.Reason = "Previous access check stopped; run Check access again"
		}
		o.Name = d.Name
		o.IP = d.IPv4
		o.Online = freshMonitoringOnline(d.MAC, d.IPv4)
		if o.Seconds != nil && o.Online {
			seconds := *o.Seconds + max(int64(0), int64(time.Since(o.ObservedAt).Seconds()))
			o.EstimatedSeconds = &seconds
		}
		obs = append(obs, o)
	}
	writeRebootJSON(w, 200, map[string]any{"active": active, "next": next, "devices": obs, "server_time": time.Now().UTC()})
}

func persistUptimeMeasurement(mac, ip string, seconds int64) {
	d, e := managedByMAC(mac)
	if e != nil || d.IPv4 != ip {
		return
	}
	rev, e := observationRevisionForDevice(d)
	if e != nil {
		return
	}
	o, _ := loadObservation(mac)
	o.MAC = mac
	o.Name = d.Name
	o.IP = ip
	o.Revision = rev
	o.Seconds = &seconds
	o.ObservedAt = time.Now().UTC()
	o.CheckedAt = o.ObservedAt
	o.Status = "ready"
	o.Reason = ""
	o.RecoveryToken = "online"
	_ = saveObservation(o)
}

func recordAccessFailure(mac string, actionErr error) {
	d, e := managedByMAC(mac)
	if e != nil {
		return
	}
	rev, e := observationRevisionForDevice(d)
	if e != nil {
		return
	}
	o, _ := loadObservation(mac)
	o.MAC = mac
	o.IP = d.IPv4
	o.Name = d.Name
	o.Revision = rev
	o.CheckedAt = time.Now().UTC()
	o.Status = "connection_failed"
	o.Reason = "Management connection or reboot command failed; check current access settings"
	if deviceactions.IsAuthError(actionErr) {
		o.Status = "authentication_failed"
		o.Reason = "Current login or command rejected by the device"
	}
	if deviceactions.IsSecurityError(actionErr) {
		o.Status = "ssh_key_changed"
		o.Reason = "SSH host key approval required"
	}
	_ = saveObservation(o)
}
