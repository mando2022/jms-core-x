package pingx

import "time"

// SmartScheduler decides interval based on role (Phase 1).
type SmartScheduler struct {
	profile SmartPingProfile
}

func NewSmartScheduler(profile SmartPingProfile) *SmartScheduler {
	return &SmartScheduler{profile: profile}
}

func (s *SmartScheduler) Next(d *TrackedDevice, health HealthState, now time.Time) time.Duration {
	// 1) Base interval from role
	rs, ok := s.profile.ByRole[d.Meta.Role]
	if !ok || rs.IntervalSeconds <= 0 {
		rs = s.profile.ByRole[RoleClient]
	}
	interval := time.Duration(rs.IntervalSeconds) * time.Second

	// safety
	if interval < time.Second {
		interval = time.Second
	}

	return interval
}
