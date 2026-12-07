package pingx

// DefaultRolesProfile defines the canonical default ping roles.
// This is the ONLY source of truth for default roles in Ping.
func DefaultRolesProfile() map[DeviceRole]RolePingSettings {
	// NOTE: RTT thresholds are user-tunable and intentionally conservative by default.
	// Values are milliseconds and match Windows CMD ping "time=XXms".
	return map[DeviceRole]RolePingSettings{
		DeviceRole("ap_main"): {
			IntervalSeconds:    10,
			OfflineAfter:       3,
			RecoverAfter:       1,
			BurstOnFail:        true,
			BurstCount:         5,
			ProbesPerCycle:     1,
			LatencyGoodMaxMs:   50,
			LatencyWarnMaxMs:   150,
			LatencyDangerMaxMs: 500,
			LossGoodMaxPct:     5,
			LossWarnMaxPct:     15,
			LossDangerMaxPct:   40,
		},
		DeviceRole("ap_secondary"): {
			IntervalSeconds:    20,
			OfflineAfter:       3,
			RecoverAfter:       1,
			BurstOnFail:        true,
			BurstCount:         3,
			ProbesPerCycle:     1,
			LatencyGoodMaxMs:   50,
			LatencyWarnMaxMs:   150,
			LatencyDangerMaxMs: 500,
			LossGoodMaxPct:     5,
			LossWarnMaxPct:     15,
			LossDangerMaxPct:   40,
		},
		DeviceRole("server"): {
			IntervalSeconds:    5,
			OfflineAfter:       2,
			RecoverAfter:       1,
			BurstOnFail:        true,
			BurstCount:         10,
			ProbesPerCycle:     1,
			LatencyGoodMaxMs:   50,
			LatencyWarnMaxMs:   150,
			LatencyDangerMaxMs: 500,
			LossGoodMaxPct:     5,
			LossWarnMaxPct:     15,
			LossDangerMaxPct:   40,
		},
		DeviceRole("st_main"): {
			IntervalSeconds:    10,
			OfflineAfter:       3,
			RecoverAfter:       1,
			BurstOnFail:        false,
			BurstCount:         0,
			ProbesPerCycle:     1,
			LatencyGoodMaxMs:   50,
			LatencyWarnMaxMs:   150,
			LatencyDangerMaxMs: 500,
			LossGoodMaxPct:     5,
			LossWarnMaxPct:     15,
			LossDangerMaxPct:   40,
		},
		DeviceRole("st_secondary"): {
			IntervalSeconds:    20,
			OfflineAfter:       4,
			RecoverAfter:       1,
			BurstOnFail:        false,
			BurstCount:         0,
			ProbesPerCycle:     1,
			LatencyGoodMaxMs:   50,
			LatencyWarnMaxMs:   150,
			LatencyDangerMaxMs: 500,
			LossGoodMaxPct:     5,
			LossWarnMaxPct:     15,
			LossDangerMaxPct:   40,
		},
		DeviceRole("client"): {
			IntervalSeconds:    30,
			OfflineAfter:       5,
			RecoverAfter:       2,
			BurstOnFail:        false,
			BurstCount:         0,
			ProbesPerCycle:     1,
			LatencyGoodMaxMs:   50,
			LatencyWarnMaxMs:   150,
			LatencyDangerMaxMs: 500,
			LossGoodMaxPct:     5,
			LossWarnMaxPct:     15,
			LossDangerMaxPct:   40,
		},
	}
}

// IsDefaultRole reports whether the role is part of the canonical defaults.
func IsDefaultRole(role DeviceRole) bool {
	_, ok := DefaultRolesProfile()[role]
	return ok
}
