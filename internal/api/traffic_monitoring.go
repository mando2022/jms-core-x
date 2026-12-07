package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/deviceactions"
	"discoverypro/internal/traffic"
	"discoverypro/internal/trusted"
)

type trafficDeviceView struct {
	trusted.DeviceInfo
	Profile *traffic.DeviceProfile `json:"traffic_profile,omitempty"`
}

func isManagedMikroTik(d trusted.DeviceInfo) bool {
	identity := strings.ToLower(strings.TrimSpace(d.DType))
	if strings.Contains(identity, "mikrotik") || strings.Contains(identity, "routeros") {
		return true
	}
	for _, g := range d.Groups {
		if !strings.EqualFold(strings.TrimSpace(g.Kind), "firmware") {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(g.Name + " " + g.ID))
		if strings.Contains(v, "mikrotik") || strings.Contains(v, "routeros") {
			return true
		}
	}
	return false
}

func managedMikroTikByMAC(mac string) (trusted.DeviceInfo, error) {
	d, err := managedByMAC(mac)
	if err != nil {
		return d, err
	}
	if !isManagedMikroTik(d) {
		return trusted.DeviceInfo{}, errors.New("managed device is not identified as MikroTik/RouterOS")
	}
	return d, nil
}

func uniqueFirmwareGroupID(db *sql.DB, mac string) (string, error) {
	rows, err := db.Query(`SELECT g.id FROM device_group_memberships m JOIN groups g ON g.id=m.group_id WHERE lower(replace(m.mac,'-',':'))=? AND lower(g.group_type)='firmware' ORDER BY m.created_at DESC`, deviceactions.CanonicalMAC(mac))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(ids) > 1 {
		return "", errors.New("managed device has multiple Firmware groups")
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	return "", nil
}

func resolveTrafficCredential(db *sql.DB, mac string) (deviceactions.EffectiveCredential, error) {
	gid, err := uniqueFirmwareGroupID(db, mac)
	if err != nil {
		return deviceactions.EffectiveCredential{}, err
	}
	cred, _, err := deviceactions.ResolveManagementAccessCredential(db, mac, gid)
	if err != nil {
		return cred, err
	}
	if !cred.UsernameAvailable || strings.TrimSpace(cred.Username) == "" || !cred.PasswordAvailable {
		return cred, errors.New("Management Access credentials are not configured for this device")
	}
	return cred, nil
}

func collectRouterOSInterfaces(ctx context.Context, d trusted.DeviceInfo, apiPort int) ([]traffic.Counter, string, error) {
	db := trusted.DB()
	cred, err := resolveTrafficCredential(db, d.MAC)
	if err != nil {
		return nil, "", err
	}
	if apiPort == 0 {
		apiPort = deviceactions.DefaultRouterOSAPIPort
	}
	rows, err := deviceactions.MikroTikAPIInterfaceCounters(ctx, deviceactions.RouterOSAPIConfig{
		IP: d.IPv4, Port: apiPort, Username: cred.Username, Password: cred.Password,
	})
	if err != nil {
		return nil, "", err
	}
	out := make([]traffic.Counter, 0, len(rows))
	for _, r := range rows {
		out = append(out, traffic.Counter{Name: r.Name, Type: r.Type, Running: r.Running, RXBytes: r.RXBytes, TXBytes: r.TXBytes})
	}
	return out, "routeros-api", nil
}
func (s *Server) handleTrafficDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	devs, err := trusted.GetAll()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	profiles, _ := traffic.ListProfiles(trusted.DB())
	pm := map[string]traffic.DeviceProfile{}
	for _, p := range profiles {
		pm[deviceactions.CanonicalMAC(p.MAC)] = p
	}
	out := make([]trafficDeviceView, 0, len(devs))
	for _, d := range devs {
		if !isManagedMikroTik(d) {
			continue
		}
		v := trafficDeviceView{DeviceInfo: d}
		if p, ok := pm[deviceactions.CanonicalMAC(d.MAC)]; ok {
			cp := p
			v.Profile = &cp
		}
		out = append(out, v)
	}
	writeRebootJSON(w, 200, map[string]any{"devices": out})
}

func (s *Server) handleTrafficDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		mac := r.URL.Query().Get("mac")
		if _, err := managedMikroTikByMAC(mac); err != nil {
			http.Error(w, "managed device not found", 404)
			return
		}
		p, err := traffic.GetProfile(trusted.DB(), mac)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeRebootJSON(w, 200, map[string]any{"configured": false})
				return
			}
			http.Error(w, err.Error(), 500)
			return
		}
		writeRebootJSON(w, 200, map[string]any{"configured": true, "profile": p})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var p traffic.DeviceProfile
	if json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&p) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	if _, err := managedMikroTikByMAC(p.MAC); err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	if err := traffic.SaveProfile(trusted.DB(), p); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := traffic.NormalizeInterfaceConfigsForRole(trusted.DB(), p.MAC, p.Role); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "traffic_device", EntityID: deviceactions.CanonicalMAC(p.MAC), Action: "update", Meta: map[string]any{"actor": s.actorName(r), "role": p.Role, "collector": p.Collector}})
	writeRebootJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleTrafficInterfaces(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		mac := r.URL.Query().Get("mac")
		d, err := managedMikroTikByMAC(mac)
		if err != nil {
			http.Error(w, "managed device not found", http.StatusNotFound)
			return
		}
		cfgs, err := traffic.ListInterfaceConfigs(trusted.DB(), mac)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeRebootJSON(w, http.StatusOK, map[string]any{"device": d, "interfaces": cfgs})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var c traffic.InterfaceConfig
	if json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&c) != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	d, err := managedMikroTikByMAC(c.MAC)
	if err != nil {
		http.Error(w, "managed device not found", http.StatusNotFound)
		return
	}
	profile, err := traffic.GetProfile(trusted.DB(), d.MAC)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "configure traffic monitoring for this managed device first", http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.MAC = d.MAC
	switch profile.Role {
	case "aggregation":
		if c.Purpose != "uplink" && c.Purpose != "egress" && c.Purpose != "observe" {
			http.Error(w, "invalid interface purpose for aggregation/gateway monitoring", http.StatusBadRequest)
			return
		}
		if c.Purpose != "uplink" {
			c.Provider = ""
			c.QuotaBytes = 0
			c.ProviderRemainingBytes = nil
			c.QuotaMeter = "total"
			c.RenewalDay = 1
		}
	case "server":
		if c.Purpose != "uplink" && c.Purpose != "egress" && c.Purpose != "observe" {
			http.Error(w, "invalid interface purpose for server/router monitoring", http.StatusBadRequest)
			return
		}
		c.Provider = ""
		c.QuotaBytes = 0
		c.ProviderRemainingBytes = nil
		c.QuotaMeter = "total"
		c.RenewalDay = 1
	case "switch":
		if c.Purpose != "switch_port" && c.Purpose != "uplink" && c.Purpose != "observe" {
			http.Error(w, "invalid interface purpose for switch monitoring", http.StatusBadRequest)
			return
		}
		c.Provider = ""
		c.QuotaBytes = 0
		c.ProviderRemainingBytes = nil
		c.QuotaMeter = "total"
		c.RenewalDay = 1
	default:
		http.Error(w, "unsupported traffic monitoring role", http.StatusBadRequest)
		return
	}
	if err := traffic.SaveInterfaceConfig(trusted.DB(), c); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "traffic_interface", EntityID: deviceactions.CanonicalMAC(d.MAC) + "/" + c.InterfaceName, Action: "update", Meta: map[string]any{"actor": s.actorName(r), "purpose": c.Purpose, "enabled": c.Enabled}})
	writeRebootJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) pollTrafficDevice(ctx context.Context, mac string) ([]traffic.Counter, string, error) {
	if allowed, _, reason := s.licenseExecutionAllowed(time.Now()); !allowed {
		return nil, "", errors.New(reason)
	}
	d, err := managedMikroTikByMAC(mac)
	if err != nil {
		return nil, "", err
	}
	p, err := traffic.GetProfile(trusted.DB(), mac)
	if err != nil {
		return nil, "", err
	}
	if !p.Enabled {
		return nil, "", errors.New("traffic monitoring disabled")
	}
	if strings.TrimSpace(d.IPv4) == "" {
		return nil, "", errors.New("managed device has no IPv4 address")
	}
	counters, source, err := collectRouterOSInterfaces(ctx, d, p.APIPort)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	at := time.Now()
	_ = traffic.MarkPoll(trusted.DB(), mac, at, err)
	if err != nil {
		return nil, "", err
	}
	if err := traffic.InsertCounters(trusted.DB(), mac, at, counters); err != nil {
		return nil, "", err
	}
	s.emitTrafficPlanAlerts(d, at)
	return counters, source, nil
}

func (s *Server) handleTrafficPoll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		MAC string `json:"mac"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	rows, source, err := s.pollTrafficDevice(ctx, req.MAC)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	writeRebootJSON(w, 200, map[string]any{"ok": true, "source": source, "interfaces": rows, "sampled_at": time.Now().UTC().Format(time.RFC3339)})
}

func (s *Server) handleTrafficSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	mac := r.URL.Query().Get("mac")
	if _, err := managedMikroTikByMAC(mac); err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	now := time.Now()
	period := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("period")))
	var from, to time.Time
	var err error
	if period == "custom" {
		from, err = time.Parse(time.RFC3339, r.URL.Query().Get("from"))
		if err != nil {
			http.Error(w, "custom period requires a valid RFC3339 from value", http.StatusBadRequest)
			return
		}
		to, err = time.Parse(time.RFC3339, r.URL.Query().Get("to"))
		if err != nil {
			http.Error(w, "custom period requires a valid RFC3339 to value", http.StatusBadRequest)
			return
		}
	} else {
		from, to, err = traffic.ParsePeriod(period, now)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if !to.After(from) {
		http.Error(w, "report end must be after report start", http.StatusBadRequest)
		return
	}
	if to.Sub(from) > 45*24*time.Hour {
		http.Error(w, "report range exceeds the 45-day raw history window", http.StatusBadRequest)
		return
	}
	if to.After(now.Add(5 * time.Minute)) {
		http.Error(w, "report end cannot be in the future", http.StatusBadRequest)
		return
	}
	sum, err := traffic.Summary(trusted.DB(), mac, from, to)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, map[string]any{"from": from.UTC().Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339), "interfaces": sum})
}

func (s *Server) handleTrafficLiveInterfaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	mac := r.URL.Query().Get("mac")
	d, err := managedMikroTikByMAC(mac)
	if err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	apiPort := deviceactions.DefaultRouterOSAPIPort
	if p, e := traffic.GetProfile(trusted.DB(), d.MAC); e == nil && p.APIPort > 0 {
		apiPort = p.APIPort
	}
	if rawPort := strings.TrimSpace(r.URL.Query().Get("api_port")); rawPort != "" {
		if parsed, e := strconv.Atoi(rawPort); e == nil && parsed >= 1 && parsed <= 65535 {
			apiPort = parsed
		} else {
			http.Error(w, "invalid api_port", http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	rows, source, err := collectRouterOSInterfaces(ctx, d, apiPort)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	writeRebootJSON(w, 200, map[string]any{"source": source, "interfaces": rows})
}

func (s *Server) emitTrafficPlanAlerts(d trusted.DeviceInfo, now time.Time) {
	sum, err := traffic.Summary(trusted.DB(), d.MAC, now.Add(-24*time.Hour), now)
	if err != nil {
		return
	}
	for _, it := range sum {
		if it.QuotaBytes <= 0 || it.CycleStart == "" {
			continue
		}
		effectiveRemainingPct := it.EffectiveRemainingPct
		levels := []int{}
		if it.Alert5 && effectiveRemainingPct <= 5 {
			levels = append(levels, 5)
		} else if it.Alert10 && effectiveRemainingPct <= 10 {
			levels = append(levels, 10)
		}
		for _, lvl := range levels {
			seen, e := traffic.AlertAlreadyEmitted(trusted.DB(), d.MAC, it.InterfaceName, it.CycleStart, lvl)
			if e != nil || seen {
				continue
			}
			title := fmt.Sprintf("Traffic plan remaining %d%%", lvl)
			body := fmt.Sprintf("%s · %s has %.1f%% effective remaining in the current plan cycle.", firstNonEmpty(d.Name, d.MAC), firstNonEmpty(it.Label, it.InterfaceName), effectiveRemainingPct)
			severity := "warning"
			if lvl == 5 {
				severity = "critical"
			}
			// The marker is written only after durable acceptance. Repeating
			// after a crash or concurrent poll finds the same outbox event.
			dedupe := fmt.Sprintf("traffic_quota:%s:%q:%s:%d", deviceactions.CanonicalMAC(d.MAC), it.InterfaceName, it.CycleStart, lvl)
			id, err := notificationsEnqueueForDevice(trusted.DB(), "traffic_quota", dedupe, title, body, severity, "", "", d.MAC)
			if err != nil {
				log.Println("[traffic] quota event enqueue:", err)
				continue
			}
			if id != "" {
				if err := traffic.MarkAlertEmitted(trusted.DB(), d.MAC, it.InterfaceName, it.CycleStart, lvl); err != nil {
					log.Println("[traffic] quota marker:", err)
				}
			}
		}
	}
}
func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return "device"
}

func (s *Server) startTrafficMonitoringLoop() {
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		var lastPurge time.Time
		var inFlight sync.Map
		sem := make(chan struct{}, 8)
		for range ticker.C {
			var profiles []traffic.DeviceProfile
			s.controlPlane.withRead(func() {
				if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed || trusted.DB() == nil {
					return
				}
				if lastPurge.IsZero() || time.Since(lastPurge) >= 6*time.Hour {
					_ = traffic.PurgeSamplesBefore(trusted.DB(), time.Now().Add(-45*24*time.Hour))
					lastPurge = time.Now()
				}
				profiles, _ = traffic.ListProfiles(trusted.DB())
			})
			now := time.Now()
			for _, p := range profiles {
				if !p.Enabled {
					continue
				}
				if p.LastPollAt != "" {
					if last, e := time.Parse(time.RFC3339, p.LastPollAt); e == nil && now.Sub(last) < time.Duration(p.PollSeconds)*time.Second {
						continue
					}
				}
				select {
				case sem <- struct{}{}:
				default:
					continue
				}
				key := deviceactions.CanonicalMAC(p.MAC)
				if _, loaded := inFlight.LoadOrStore(key, struct{}{}); loaded {
					<-sem
					continue
				}
				go func(mac, inFlightKey string) {
					defer func() {
						inFlight.Delete(inFlightKey)
						<-sem
					}()
					s.controlPlane.withNetworkRead(context.Background(), 15*time.Second, func(ctx context.Context) {
						_, _, _ = s.pollTrafficDevice(ctx, mac)
					})
				}(p.MAC, key)
			}
		}
	}()
}
