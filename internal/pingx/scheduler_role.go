package pingx

import "time"

type RoleBasedScheduler struct{}

func NewRoleBasedScheduler() *RoleBasedScheduler {
	return &RoleBasedScheduler{}
}

func (s *RoleBasedScheduler) Next(d *TrackedDevice, now time.Time) time.Duration {
	prof := DefaultSmartProfile()
	rs := prof.ByRole[d.Meta.Role]
	if rs.IntervalSeconds <= 0 {
		rs = prof.ByRole[RoleClient]
	}
	return time.Duration(rs.IntervalSeconds) * time.Second
}
