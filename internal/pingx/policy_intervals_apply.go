package pingx

// ApplyRoleIntervalsToProfile updates prof.ByRole[role].IntervalSeconds using RoleIntervals (ms->sec).
// It ONLY updates roles that already exist in prof.ByRole (no new roles are created).
func ApplyRoleIntervalsToProfile(prof *SmartPingProfile, intervals RoleIntervalMap) int {
	if prof == nil || prof.ByRole == nil || len(intervals) == 0 {
		return 0
	}

	applied := 0

	for roleID, ms := range intervals {
		if ms <= 0 {
			continue
		}
		sec := ms / 1000
		if sec < 1 {
			sec = 1
		}

		r := DeviceRole(roleID)
		s, ok := prof.ByRole[r]
		if !ok {
			// C3 fallback: create role with safe defaults
			s = RolePingSettings{
				IntervalSeconds: sec,
			}
		}

		if s.IntervalSeconds != sec {
			s.IntervalSeconds = sec
			prof.ByRole[r] = s
			applied++
		}
	}

	return applied
}
