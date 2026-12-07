package traffic

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	_ "time/tzdata"
)

const CairoTZ = "Africa/Cairo"

var cairoLocation = func() *time.Location {
	loc, err := time.LoadLocation(CairoTZ)
	if err != nil {
		panic(err) // Africa/Cairo is supplied by the embedded timezone database.
	}
	return loc
}()

type DeviceProfile struct {
	MAC         string `json:"mac"`
	Role        string `json:"role"`
	Collector   string `json:"collector"`
	APIPort     int    `json:"api_port"`
	Enabled     bool   `json:"enabled"`
	PollSeconds int    `json:"poll_seconds"`
	LastPollAt  string `json:"last_poll_at,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

type InterfaceConfig struct {
	MAC                      string `json:"mac"`
	InterfaceName            string `json:"interface_name"`
	Label                    string `json:"label"`
	Purpose                  string `json:"purpose"`
	Enabled                  bool   `json:"enabled"`
	Provider                 string `json:"provider,omitempty"`
	QuotaBytes               int64  `json:"quota_bytes,omitempty"`
	QuotaMeter               string `json:"quota_meter"`
	CommittedBPS             int64  `json:"committed_bps,omitempty"`
	ProviderRemainingBytes   *int64 `json:"provider_remaining_bytes,omitempty"`
	ProviderBalanceUpdatedAt string `json:"provider_balance_updated_at,omitempty"`
	RenewalDay               int    `json:"renewal_day,omitempty"`
	Alert10                  bool   `json:"alert_10"`
	Alert5                   bool   `json:"alert_5"`
	UpdatedAt                string `json:"updated_at,omitempty"`
}

type Counter struct {
	Name    string `json:"name"`
	Type    string `json:"type,omitempty"`
	Running bool   `json:"running"`
	RXBytes uint64 `json:"rx_bytes"`
	TXBytes uint64 `json:"tx_bytes"`
}

type InterfaceSummary struct {
	InterfaceConfig
	Type                            string  `json:"type,omitempty"`
	Running                         bool    `json:"running"`
	RXBytes                         uint64  `json:"rx_bytes"`
	TXBytes                         uint64  `json:"tx_bytes"`
	TotalBytes                      uint64  `json:"total_bytes"`
	AverageBPS                      float64 `json:"average_bps"`
	AverageRXBPS                    float64 `json:"average_rx_bps"`
	AverageTXBPS                    float64 `json:"average_tx_bps"`
	CurrentBPS                      float64 `json:"current_bps"`
	CurrentRXBPS                    float64 `json:"current_rx_bps"`
	CurrentTXBPS                    float64 `json:"current_tx_bps"`
	PeakBPS                         float64 `json:"peak_bps"`
	PeakRXBPS                       float64 `json:"peak_rx_bps"`
	PeakTXBPS                       float64 `json:"peak_tx_bps"`
	UtilizationPct                  float64 `json:"utilization_pct,omitempty"`
	SampleCount                     int     `json:"sample_count"`
	CounterResets                   int     `json:"counter_resets"`
	CycleStart                      string  `json:"cycle_start,omitempty"`
	CycleEnd                        string  `json:"cycle_end,omitempty"`
	CycleUsedBytes                  uint64  `json:"cycle_used_bytes,omitempty"`
	RemainingBytes                  int64   `json:"remaining_bytes,omitempty"`
	RemainingPct                    float64 `json:"remaining_pct,omitempty"`
	ProviderEstimatedRemainingBytes *int64  `json:"provider_estimated_remaining_bytes,omitempty"`
	EffectiveRemainingBytes         int64   `json:"effective_remaining_bytes,omitempty"`
	EffectiveRemainingPct           float64 `json:"effective_remaining_pct,omitempty"`
	EffectiveRemainingSource        string  `json:"effective_remaining_source,omitempty"`
	PlanState                       string  `json:"plan_state,omitempty"`
	AverageDailyBytes               float64 `json:"average_daily_bytes,omitempty"`
	DailyBudgetBytes                float64 `json:"daily_budget_bytes,omitempty"`
	ProjectedExhaustionAt           string  `json:"projected_exhaustion_at,omitempty"`
	ForecastState                   string  `json:"forecast_state,omitempty"`
	ObservedHours                   float64 `json:"observed_hours,omitempty"`
	BalanceVarianceBytes            *int64  `json:"balance_variance_bytes,omitempty"`
	BalanceReconciliation           string  `json:"balance_reconciliation,omitempty"`
}

type sample struct {
	At      time.Time
	RX, TX  uint64
	Type    string
	Running bool
}

func EnsureSchema(db *sql.DB) error {
	if db == nil {
		return errors.New("traffic database unavailable")
	}
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS traffic_device_profiles(
 mac TEXT PRIMARY KEY, role TEXT NOT NULL, collector TEXT NOT NULL DEFAULT 'routeros-api', api_port INTEGER NOT NULL DEFAULT 8728, enabled INTEGER NOT NULL DEFAULT 1,
 poll_seconds INTEGER NOT NULL DEFAULT 60, last_poll_at TEXT, last_error TEXT, updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS traffic_interface_configs(
 mac TEXT NOT NULL, interface_name TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', purpose TEXT NOT NULL DEFAULT 'observe', enabled INTEGER NOT NULL DEFAULT 0,
 provider TEXT NOT NULL DEFAULT '', quota_bytes INTEGER NOT NULL DEFAULT 0, quota_meter TEXT NOT NULL DEFAULT 'total', committed_bps INTEGER NOT NULL DEFAULT 0,
 provider_remaining_bytes INTEGER, provider_balance_updated_at TEXT NOT NULL DEFAULT '', renewal_day INTEGER NOT NULL DEFAULT 1, alert_10 INTEGER NOT NULL DEFAULT 1, alert_5 INTEGER NOT NULL DEFAULT 1, updated_at TEXT NOT NULL,
 PRIMARY KEY(mac,interface_name)
);
CREATE TABLE IF NOT EXISTS traffic_samples(
 id INTEGER PRIMARY KEY AUTOINCREMENT, mac TEXT NOT NULL, interface_name TEXT NOT NULL, interface_type TEXT NOT NULL DEFAULT '', running INTEGER NOT NULL DEFAULT 0,
 rx_bytes INTEGER NOT NULL, tx_bytes INTEGER NOT NULL, sampled_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_traffic_samples_lookup ON traffic_samples(mac,interface_name,sampled_at);
CREATE TABLE IF NOT EXISTS traffic_alert_state(
 mac TEXT NOT NULL, interface_name TEXT NOT NULL, cycle_start TEXT NOT NULL, level INTEGER NOT NULL, emitted_at TEXT NOT NULL,
 PRIMARY KEY(mac,interface_name,cycle_start,level)
);`)
	if err != nil {
		return err
	}
	// Forward-only compatibility for prior Traffic Monitoring revisions. Existing
	// databases migrate API-SSL profiles to the plain native RouterOS API default
	// without rebuilding trusted.db or touching unrelated Core-X tables.
	_, _ = db.Exec(`ALTER TABLE traffic_device_profiles ADD COLUMN api_port INTEGER NOT NULL DEFAULT 8728`)
	_, _ = db.Exec(`UPDATE traffic_device_profiles SET collector='routeros-api',api_port=CASE WHEN collector='routeros-api-ssl' OR api_port=8729 THEN 8728 ELSE api_port END WHERE collector='' OR collector='routeros' OR collector='routeros-api-ssl'`)
	_, _ = db.Exec(`DROP TABLE IF EXISTS traffic_routeros_api_tls_pins`)
	return nil
}

func normalizeMAC(v string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(v), "-", ":"))
}

func SaveProfile(db *sql.DB, p DeviceProfile) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	p.MAC = normalizeMAC(p.MAC)
	p.Role = strings.ToLower(strings.TrimSpace(p.Role))
	p.Collector = strings.ToLower(strings.TrimSpace(p.Collector))
	if p.MAC == "" {
		return errors.New("mac required")
	}
	if p.Role != "aggregation" && p.Role != "server" && p.Role != "switch" {
		return errors.New("role must be aggregation, server or switch")
	}
	if p.Collector == "" || p.Collector == "routeros" {
		p.Collector = "routeros-api"
	}
	if p.Collector != "routeros-api" {
		return errors.New("collector must be routeros-api")
	}
	if p.APIPort == 0 {
		p.APIPort = 8728
	}
	if p.APIPort < 1 || p.APIPort > 65535 {
		return errors.New("api_port must be 1..65535")
	}
	if p.PollSeconds == 0 {
		p.PollSeconds = 60
	}
	if p.PollSeconds < 30 || p.PollSeconds > 3600 {
		return errors.New("poll_seconds must be 30..3600")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`INSERT INTO traffic_device_profiles(mac,role,collector,api_port,enabled,poll_seconds,updated_at) VALUES(?,?,?,?,?,?,?)
      ON CONFLICT(mac) DO UPDATE SET role=excluded.role,collector=excluded.collector,api_port=excluded.api_port,enabled=excluded.enabled,poll_seconds=excluded.poll_seconds,updated_at=excluded.updated_at`, p.MAC, p.Role, p.Collector, p.APIPort, boolInt(p.Enabled), p.PollSeconds, now)
	return err
}

// NormalizeInterfaceConfigsForRole prevents stale role-specific semantics when an
// operator changes a monitored device between aggregation/gateway and switch.
func NormalizeInterfaceConfigsForRole(db *sql.DB, mac, role string) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	mac = normalizeMAC(mac)
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "aggregation":
		_, err := db.Exec(`UPDATE traffic_interface_configs SET purpose='observe',updated_at=? WHERE mac=? AND purpose='switch_port'`, time.Now().UTC().Format(time.RFC3339), mac)
		return err
	case "server":
		_, err := db.Exec(`UPDATE traffic_interface_configs SET purpose=CASE WHEN purpose='switch_port' THEN 'observe' ELSE purpose END,provider='',quota_bytes=0,quota_meter='total',provider_remaining_bytes=NULL,provider_balance_updated_at='',renewal_day=1,updated_at=? WHERE mac=?`, time.Now().UTC().Format(time.RFC3339), mac)
		return err
	case "switch":
		_, err := db.Exec(`UPDATE traffic_interface_configs SET purpose=CASE WHEN purpose='egress' THEN 'observe' ELSE purpose END,provider='',quota_bytes=0,quota_meter='total',provider_remaining_bytes=NULL,provider_balance_updated_at='',renewal_day=1,updated_at=? WHERE mac=?`, time.Now().UTC().Format(time.RFC3339), mac)
		return err
	default:
		return errors.New("invalid traffic monitoring role")
	}
}

func GetProfile(db *sql.DB, mac string) (DeviceProfile, error) {
	if err := EnsureSchema(db); err != nil {
		return DeviceProfile{}, err
	}
	var p DeviceProfile
	var enabled int
	err := db.QueryRow(`SELECT mac,role,collector,api_port,enabled,poll_seconds,COALESCE(last_poll_at,''),COALESCE(last_error,''),updated_at FROM traffic_device_profiles WHERE mac=?`, normalizeMAC(mac)).Scan(&p.MAC, &p.Role, &p.Collector, &p.APIPort, &enabled, &p.PollSeconds, &p.LastPollAt, &p.LastError, &p.UpdatedAt)
	p.Enabled = enabled != 0
	return p, err
}

func ListProfiles(db *sql.DB) ([]DeviceProfile, error) {
	if err := EnsureSchema(db); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT mac,role,collector,api_port,enabled,poll_seconds,COALESCE(last_poll_at,''),COALESCE(last_error,''),updated_at FROM traffic_device_profiles ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeviceProfile{}
	for rows.Next() {
		var p DeviceProfile
		var e int
		if err := rows.Scan(&p.MAC, &p.Role, &p.Collector, &p.APIPort, &e, &p.PollSeconds, &p.LastPollAt, &p.LastError, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Enabled = e != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func MarkPoll(db *sql.DB, mac string, at time.Time, pollErr error) error {
	msg := ""
	if pollErr != nil {
		msg = pollErr.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
	}
	_, err := db.Exec(`UPDATE traffic_device_profiles SET last_poll_at=?,last_error=?,updated_at=? WHERE mac=?`, at.UTC().Format(time.RFC3339), msg, time.Now().UTC().Format(time.RFC3339), normalizeMAC(mac))
	return err
}

func SaveInterfaceConfig(db *sql.DB, c InterfaceConfig) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	c.MAC = normalizeMAC(c.MAC)
	c.InterfaceName = strings.TrimSpace(c.InterfaceName)
	c.Purpose = strings.ToLower(strings.TrimSpace(c.Purpose))
	c.QuotaMeter = strings.ToLower(strings.TrimSpace(c.QuotaMeter))
	if c.MAC == "" || c.InterfaceName == "" {
		return errors.New("mac and interface_name required")
	}
	switch c.Purpose {
	case "uplink", "egress", "switch_port", "observe":
	default:
		return errors.New("invalid interface purpose")
	}
	if c.QuotaMeter == "" {
		c.QuotaMeter = "total"
	}
	switch c.QuotaMeter {
	case "total", "rx", "tx":
	default:
		return errors.New("invalid quota_meter")
	}
	if c.RenewalDay == 0 {
		c.RenewalDay = 1
	}
	if c.RenewalDay < 1 || c.RenewalDay > 31 {
		return errors.New("renewal_day must be 1..31")
	}
	var providerRemaining any
	providerUpdatedAt := ""
	if c.ProviderRemainingBytes != nil {
		v := max64(*c.ProviderRemainingBytes, 0)
		providerRemaining = v
		var oldValue sql.NullInt64
		var oldUpdatedAt string
		err := db.QueryRow(`SELECT provider_remaining_bytes,COALESCE(provider_balance_updated_at,'') FROM traffic_interface_configs WHERE mac=? AND interface_name=?`, c.MAC, c.InterfaceName).Scan(&oldValue, &oldUpdatedAt)
		if err == nil && oldValue.Valid && oldValue.Int64 == v && strings.TrimSpace(oldUpdatedAt) != "" {
			providerUpdatedAt = oldUpdatedAt
		} else {
			providerUpdatedAt = time.Now().UTC().Format(time.RFC3339)
		}
	}
	_, err := db.Exec(`INSERT INTO traffic_interface_configs(mac,interface_name,label,purpose,enabled,provider,quota_bytes,quota_meter,committed_bps,provider_remaining_bytes,provider_balance_updated_at,renewal_day,alert_10,alert_5,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
      ON CONFLICT(mac,interface_name) DO UPDATE SET label=excluded.label,purpose=excluded.purpose,enabled=excluded.enabled,provider=excluded.provider,quota_bytes=excluded.quota_bytes,quota_meter=excluded.quota_meter,committed_bps=excluded.committed_bps,provider_remaining_bytes=excluded.provider_remaining_bytes,provider_balance_updated_at=excluded.provider_balance_updated_at,renewal_day=excluded.renewal_day,alert_10=excluded.alert_10,alert_5=excluded.alert_5,updated_at=excluded.updated_at`, c.MAC, c.InterfaceName, strings.TrimSpace(c.Label), c.Purpose, boolInt(c.Enabled), strings.TrimSpace(c.Provider), max64(c.QuotaBytes, 0), c.QuotaMeter, max64(c.CommittedBPS, 0), providerRemaining, providerUpdatedAt, c.RenewalDay, boolInt(c.Alert10), boolInt(c.Alert5), time.Now().UTC().Format(time.RFC3339))
	return err
}

func ListInterfaceConfigs(db *sql.DB, mac string) ([]InterfaceConfig, error) {
	if err := EnsureSchema(db); err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT mac,interface_name,label,purpose,enabled,provider,quota_bytes,quota_meter,committed_bps,provider_remaining_bytes,COALESCE(provider_balance_updated_at,''),renewal_day,alert_10,alert_5,updated_at FROM traffic_interface_configs WHERE mac=? ORDER BY interface_name`, normalizeMAC(mac))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InterfaceConfig{}
	for rows.Next() {
		var c InterfaceConfig
		var e, a10, a5 int
		var providerRemaining sql.NullInt64
		if err := rows.Scan(&c.MAC, &c.InterfaceName, &c.Label, &c.Purpose, &e, &c.Provider, &c.QuotaBytes, &c.QuotaMeter, &c.CommittedBPS, &providerRemaining, &c.ProviderBalanceUpdatedAt, &c.RenewalDay, &a10, &a5, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.Enabled = e != 0
		if providerRemaining.Valid {
			v := providerRemaining.Int64
			c.ProviderRemainingBytes = &v
		}
		c.Alert10 = a10 != 0
		c.Alert5 = a5 != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

func InsertCounters(db *sql.DB, mac string, at time.Time, counters []Counter) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	cfgs, err := ListInterfaceConfigs(db, mac)
	if err != nil {
		return err
	}
	enabled := make(map[string]bool, len(cfgs))
	for _, cfg := range cfgs {
		if cfg.Enabled {
			enabled[cfg.InterfaceName] = true
		}
	}
	if len(enabled) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO traffic_samples(mac,interface_name,interface_type,running,rx_bytes,tx_bytes,sampled_at) VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range counters {
		if strings.TrimSpace(c.Name) == "" || !enabled[strings.TrimSpace(c.Name)] {
			continue
		}
		if _, err := stmt.Exec(normalizeMAC(mac), strings.TrimSpace(c.Name), strings.TrimSpace(c.Type), boolInt(c.Running), int64(c.RXBytes), int64(c.TXBytes), at.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func intervalDelta(prev, cur uint64) (uint64, bool) {
	if cur >= prev {
		return cur - prev, false
	}
	return cur, true
}

func scanSample(row interface{ Scan(...any) error }) (sample, error) {
	var ts string
	var rx, tx int64
	var s sample
	var run int
	if err := row.Scan(&ts, &rx, &tx, &s.Type, &run); err != nil {
		return s, err
	}
	s.At, _ = time.Parse(time.RFC3339, ts)
	if rx > 0 {
		s.RX = uint64(rx)
	}
	if tx > 0 {
		s.TX = uint64(tx)
	}
	s.Running = run != 0
	return s, nil
}

// loadSamples includes one sample immediately before the reporting window when
// available. That baseline prevents every report from silently losing one poll
// interval at its left boundary.
func loadSamples(db *sql.DB, mac, iface string, from, to time.Time) ([]sample, error) {
	out := []sample{}
	baseRow := db.QueryRow(`SELECT sampled_at,rx_bytes,tx_bytes,interface_type,running FROM traffic_samples WHERE mac=? AND interface_name=? AND sampled_at<? ORDER BY sampled_at DESC LIMIT 1`, normalizeMAC(mac), iface, from.UTC().Format(time.RFC3339))
	if base, err := scanSample(baseRow); err == nil {
		out = append(out, base)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := db.Query(`SELECT sampled_at,rx_bytes,tx_bytes,interface_type,running FROM traffic_samples WHERE mac=? AND interface_name=? AND sampled_at>=? AND sampled_at<=? ORDER BY sampled_at`, normalizeMAC(mac), iface, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		s, err := scanSample(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func accumulate(ss []sample) (rx, tx uint64, avg, avgRX, avgTX, current, currentRX, currentTX, peak, peakRX, peakTX float64, resets int) {
	if len(ss) < 2 {
		return
	}
	var totalSec float64
	for i := 1; i < len(ss); i++ {
		dt := ss[i].At.Sub(ss[i-1].At).Seconds()
		if dt <= 0 {
			continue
		}
		dr, rr := intervalDelta(ss[i-1].RX, ss[i].RX)
		dtb, tr := intervalDelta(ss[i-1].TX, ss[i].TX)
		if rr || tr {
			resets++
		}
		rx += dr
		tx += dtb
		rxBPS := float64(dr) * 8 / dt
		txBPS := float64(dtb) * 8 / dt
		combinedBPS := rxBPS + txBPS
		if rxBPS > peakRX {
			peakRX = rxBPS
		}
		if txBPS > peakTX {
			peakTX = txBPS
		}
		if combinedBPS > peak {
			peak = combinedBPS
		}
		currentRX = rxBPS
		currentTX = txBPS
		current = combinedBPS
		totalSec += dt
	}
	if totalSec > 0 {
		avgRX = float64(rx) * 8 / totalSec
		avgTX = float64(tx) * 8 / totalSec
		avg = avgRX + avgTX
	}
	return
}

func samplesInWindow(ss []sample, from time.Time) int {
	n := 0
	for _, s := range ss {
		if !s.At.Before(from) {
			n++
		}
	}
	return n
}

func observedSeconds(ss []sample, from time.Time) float64 {
	var first, last time.Time
	for _, s := range ss {
		if s.At.Before(from) {
			continue
		}
		if first.IsZero() {
			first = s.At
		}
		last = s.At
	}
	if first.IsZero() || last.IsZero() || !last.After(first) {
		return 0
	}
	return last.Sub(first).Seconds()
}

func cycleBounds(now time.Time, day int) (time.Time, time.Time) {
	loc := cairoLocation
	n := now.In(loc)
	if day < 1 {
		day = 1
	}
	mk := func(y int, m time.Month, d int) time.Time {
		last := time.Date(y, m+1, 0, 0, 0, 0, 0, loc).Day()
		if d > last {
			d = last
		}
		return time.Date(y, m, d, 0, 0, 0, 0, loc)
	}
	anchor := time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, loc)
	start := mk(anchor.Year(), anchor.Month(), day)
	if n.Before(start) {
		anchor = anchor.AddDate(0, -1, 0)
		start = mk(anchor.Year(), anchor.Month(), day)
	}
	next := anchor.AddDate(0, 1, 0)
	next = mk(next.Year(), next.Month(), day)
	return start, next
}

func quotaUsed(meter string, rx, tx uint64) uint64 {
	switch meter {
	case "rx":
		return rx
	case "tx":
		return tx
	default:
		return rx + tx
	}
}

func Summary(db *sql.DB, mac string, from, to time.Time) ([]InterfaceSummary, error) {
	cfgs, err := ListInterfaceConfigs(db, mac)
	if err != nil {
		return nil, err
	}
	out := make([]InterfaceSummary, 0, len(cfgs))
	for _, c := range cfgs {
		if !c.Enabled {
			continue
		}
		ss, err := loadSamples(db, mac, c.InterfaceName, from, to)
		if err != nil {
			return nil, err
		}
		rx, tx, avg, avgRX, avgTX, cur, curRX, curTX, peak, peakRX, peakTX, resets := accumulate(ss)
		s := InterfaceSummary{InterfaceConfig: c, RXBytes: rx, TXBytes: tx, TotalBytes: rx + tx, AverageBPS: avg, AverageRXBPS: avgRX, AverageTXBPS: avgTX, CurrentBPS: cur, CurrentRXBPS: curRX, CurrentTXBPS: curTX, PeakBPS: peak, PeakRXBPS: peakRX, PeakTXBPS: peakTX, SampleCount: samplesInWindow(ss, from), CounterResets: resets}
		if len(ss) > 0 {
			s.Type = ss[len(ss)-1].Type
			s.Running = ss[len(ss)-1].Running
		}
		if c.CommittedBPS > 0 {
			s.UtilizationPct = math.Min(999, math.Max(curRX, curTX)*100/float64(c.CommittedBPS))
		}
		if c.QuotaBytes > 0 && c.Purpose == "uplink" {
			now := time.Now()
			cs, ce := cycleBounds(now, c.RenewalDay)
			css, _ := loadSamples(db, mac, c.InterfaceName, cs, ce)
			crx, ctx, _, _, _, _, _, _, _, _, _, _ := accumulate(css)
			observedUsed := quotaUsed(c.QuotaMeter, crx, ctx)
			s.CycleStart = cs.Format(time.RFC3339)
			s.CycleEnd = ce.Format(time.RFC3339)
			s.RemainingBytes = c.QuotaBytes - int64(observedUsed)
			s.RemainingPct = math.Max(0, float64(s.RemainingBytes)*100/float64(c.QuotaBytes))
			effectiveRemaining := s.RemainingBytes
			effectiveSource := "calculated"
			if c.ProviderRemainingBytes != nil {
				providerEstimate := max64(*c.ProviderRemainingBytes, 0)
				if anchorAt, parseErr := time.Parse(time.RFC3339, c.ProviderBalanceUpdatedAt); parseErr == nil && !anchorAt.Before(cs) && anchorAt.Before(now) {
					anchorSamples, loadErr := loadSamples(db, mac, c.InterfaceName, anchorAt, now)
					if loadErr == nil {
						// The provider balance is an exact point-in-time anchor. Drop the
						// pre-window baseline so we never subtract traffic that occurred
						// before the operator recorded the provider balance.
						for len(anchorSamples) > 0 && anchorSamples[0].At.Before(anchorAt) {
							anchorSamples = anchorSamples[1:]
						}
						arx, atx, _, _, _, _, _, _, _, _, _, _ := accumulate(anchorSamples)
						usedSinceAnchor := quotaUsed(c.QuotaMeter, arx, atx)
						providerEstimate = max64(providerEstimate-int64(usedSinceAnchor), 0)
					}
				}
				s.ProviderEstimatedRemainingBytes = &providerEstimate
				variance := providerEstimate - s.RemainingBytes
				s.BalanceVarianceBytes = &variance
				tolerance := int64(math.Max(float64(1024*1024*1024), float64(c.QuotaBytes)*0.01))
				if variance >= -tolerance && variance <= tolerance {
					s.BalanceReconciliation = "matched"
				} else {
					s.BalanceReconciliation = "difference"
				}
				if providerEstimate < effectiveRemaining {
					effectiveRemaining = providerEstimate
					effectiveSource = "provider_anchor"
				}
			}
			s.EffectiveRemainingBytes = effectiveRemaining
			s.EffectiveRemainingPct = math.Max(0, float64(effectiveRemaining)*100/float64(c.QuotaBytes))
			s.EffectiveRemainingSource = effectiveSource
			s.CycleUsedBytes = uint64(max64(c.QuotaBytes-effectiveRemaining, 0))

			obsSec := observedSeconds(css, cs)
			s.ObservedHours = obsSec / 3600
			if obsSec > 0 && observedUsed > 0 {
				bytesPerSec := float64(observedUsed) / obsSec
				s.AverageDailyBytes = bytesPerSec * 86400
				remainingSec := math.Max(0, ce.Sub(now).Seconds())
				if remainingSec > 0 {
					s.DailyBudgetBytes = math.Max(0, float64(effectiveRemaining)) / (remainingSec / 86400)
				}
				if obsSec < 6*3600 {
					s.ForecastState = "insufficient_data"
				}
				if effectiveRemaining > 0 && bytesPerSec > 0 {
					secondsToExhaust := float64(effectiveRemaining) / bytesPerSec
					if secondsToExhaust <= 365*24*3600 {
						projected := now.Add(time.Duration(secondsToExhaust * float64(time.Second)))
						s.ProjectedExhaustionAt = projected.Format(time.RFC3339)
						if obsSec >= 6*3600 {
							if projected.Before(ce) {
								s.ForecastState = "at_risk"
							} else {
								s.ForecastState = "on_track"
							}
						}
					}
				}
			}
			switch {
			case effectiveRemaining <= 0:
				s.PlanState = "exhausted"
			case s.EffectiveRemainingPct <= 5:
				s.PlanState = "critical"
			case s.EffectiveRemainingPct <= 10:
				s.PlanState = "warning"
			default:
				s.PlanState = "healthy"
			}
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InterfaceName < out[j].InterfaceName })
	return out, nil
}

func AlertAlreadyEmitted(db *sql.DB, mac, iface, cycle string, level int) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(1) FROM traffic_alert_state WHERE mac=? AND interface_name=? AND cycle_start=? AND level=?`, normalizeMAC(mac), iface, cycle, level).Scan(&n)
	return n > 0, err
}
func MarkAlertEmitted(db *sql.DB, mac, iface, cycle string, level int) error {
	_, err := db.Exec(`INSERT OR IGNORE INTO traffic_alert_state(mac,interface_name,cycle_start,level,emitted_at) VALUES(?,?,?,?,?)`, normalizeMAC(mac), iface, cycle, level, time.Now().UTC().Format(time.RFC3339))
	return err
}

// PurgeSamplesBefore bounds raw counter growth. The current UI reports at most
// 45 days, matching the maximum custom report window while keeping raw growth bounded.
// Longer-range history should use rollups rather than unbounded raw samples.
func PurgeSamplesBefore(db *sql.DB, before time.Time) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM traffic_samples WHERE sampled_at<?`, before.UTC().Format(time.RFC3339))
	return err
}

func DeleteDevice(db *sql.DB, mac string) error {
	if err := EnsureSchema(db); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM traffic_alert_state WHERE mac=?`, `DELETE FROM traffic_samples WHERE mac=?`, `DELETE FROM traffic_interface_configs WHERE mac=?`, `DELETE FROM traffic_device_profiles WHERE mac=?`} {
		if _, err := tx.Exec(q, normalizeMAC(mac)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
func max64(v, m int64) int64 {
	if v < m {
		return m
	}
	return v
}
func ParsePeriod(raw string, now time.Time) (time.Time, time.Time, error) {
	to := now
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "24h", "":
		return to.Add(-24 * time.Hour), to, nil
	case "7d":
		return to.Add(-7 * 24 * time.Hour), to, nil
	case "30d":
		return to.Add(-30 * 24 * time.Hour), to, nil
	case "today":
		loc := cairoLocation
		n := now.In(loc)
		return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc), to, nil
	case "month":
		loc := cairoLocation
		n := now.In(loc)
		return time.Date(n.Year(), n.Month(), 1, 0, 0, 0, 0, loc), to, nil
	default:
		return time.Time{}, time.Time{}, fmt.Errorf("unsupported period")
	}
}
