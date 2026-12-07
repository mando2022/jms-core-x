package pingx

import "time"

type PingMode string

const (
	PingModeSmart  PingMode = "smart"
	PingModeManual PingMode = "manual"
)

type DeviceRole string

const (
	RoleInternetRouter DeviceRole = "internet_router"
	RoleBroadcast      DeviceRole = "broadcast"
	RoleReceiver       DeviceRole = "receiver"
	RoleServer         DeviceRole = "server"
	RoleClient         DeviceRole = "client"
)

type ProbeType string

const (
	ProbeICMP ProbeType = "icmp"
	ProbeTCP  ProbeType = "tcp"
	ProbeHTTP ProbeType = "http"
)

type HealthState string

const (
	HealthOnline        HealthState = "online"
	HealthOnlineWarning HealthState = "online_warning"
	HealthDegraded      HealthState = "degraded"
	HealthLikelyOffline HealthState = "likely_offline"
	HealthOffline       HealthState = "offline"
)

type ProbePolicy struct {
	ICMPEnabled   bool
	TCPEnabled    bool
	TCPPorts      []int
	HTTPEnabled   bool
	HTTPURL       string
	HTTPTimeoutMs int
}

type DevicePingMeta struct {
	DeviceID string
	Role     DeviceRole
	GroupID  string
	ParentID *string
	Policy   ProbePolicy
	Priority *int
}

type PingSample struct {
	DeviceID  string
	ProbeType ProbeType
	Success   bool
	LatencyMs int
	Error     string
	At        time.Time
}

type WindowStats struct {
	DeviceID             string
	SampleCount          int
	SuccessRate          float64
	LossRate             float64
	AvgLatency           float64
	MaxLatency           int
	Jitter               float64
	ConsecutiveFailures  int
	ConsecutiveSuccesses int
	LastSuccessAt        *time.Time
}

type DeviceHealth struct {
	DeviceID     string
	State        HealthState
	Confidence   int
	Since        time.Time
	LastChange   time.Time
	AvgLatencyMs float64
	LossRate     float64
	UpdatedAt    time.Time
}

type GlobalPingLimits struct {
	MaxProbesPerSecond int
	MaxConcurrency     int
	TimeoutMs          int
}

type RolePingSettings struct {
	IntervalSeconds int
	OfflineAfter    int
	RecoverAfter    int
	BurstOnFail     bool
	BurstCount      int
	// ProbesPerCycle controls how many ICMP probes are executed within a single cycle.
	// 1 means "one ping per interval" (legacy behavior).
	ProbesPerCycle int
	// Latency thresholds in milliseconds, aligned with Windows CMD ping "time=XXms".
	// These thresholds are used by the UI to color-code RTT (evaluation uses AvgLatencyMs).
	LatencyGoodMaxMs   int
	LatencyWarnMaxMs   int
	LatencyDangerMaxMs int
	// Loss thresholds in percent (0..100), evaluated against LossRate*100.
	LossGoodMaxPct   int
	LossWarnMaxPct   int
	LossDangerMaxPct int
}

type GroupPingSettings struct {
	Priority string
	CapRPS   int
}

type SmartPingProfile struct {
	Mode      PingMode
	Global    GlobalPingLimits
	ByRole    map[DeviceRole]RolePingSettings
	Groups    map[string]GroupPingSettings
	UpdatedAt time.Time
}
type HealthSnapshot struct {
	DeviceID   string
	Confidence int
	State      HealthState
	AvgLatency float64
	LossRate   float64
	At         time.Time
}

// RoleIntervalMap holds interval per role (ms), loaded from ping_policies.
type RoleIntervalMap map[string]int
