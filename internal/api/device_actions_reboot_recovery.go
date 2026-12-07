package api

import (
	"time"

	"discoverypro/internal/deviceactions"
)

// Reachability can recover before Boa is ready. Keep the job and its device
// reservation active for a bounded read-only uptime grace period. The caller's
// overall deadline remains authoritative, including repeated link flaps.
type rebootRecoveryGrace struct {
	firstRecovery time.Time
}

func (g *rebootRecoveryGrace) Wait(now time.Time, hasUptimeBaseline bool) bool {
	if !hasUptimeBaseline {
		return false
	}
	if g.firstRecovery.IsZero() {
		g.firstRecovery = now
	}
	return now.Before(g.firstRecovery.Add(60 * time.Second))
}

// Do not copy firmware bodies, credentials, cookies or request URLs into job
// messages. These fixed reasons distinguish delayed status from missing proof.
func rebootUptimeReason(ok bool, err error, baseline bool) string {
	if !baseline {
		return "uptime baseline unavailable"
	}
	if deviceactions.IsAuthError(err) {
		return "uptime authentication denied"
	}
	if deviceactions.IsSecurityError(err) {
		return "uptime connection identity check failed"
	}
	if err != nil {
		return "uptime read failed"
	}
	if !ok {
		return "supported uptime data not available yet"
	}
	return "uptime was read but has not proven a reset"
}

type rebootVerificationRuntime struct {
	now          func() time.Time
	pause        func(time.Duration)
	uptime       func() (int64, bool, error)
	reachability func() (bool, bool)
	finish       func(deviceactions.RebootJob)
}
