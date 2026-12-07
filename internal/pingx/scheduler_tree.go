package pingx

import (
	"log"
	"time"
)

// TreeScheduler: role + health + tree(parent/child throttling) + manual priority.
// - Does NOT read DB.
// - Uses Engine-provided callbacks for cached health + parent links.
type TreeScheduler struct {
	base      *SmartScheduler
	getHealth func(id string) (HealthState, bool)
	getParent func(id string) *string
}

func NewTreeScheduler(
	profile SmartPingProfile,
	getHealth func(id string) (HealthState, bool),
	getParent func(id string) *string,
) *TreeScheduler {
	return &TreeScheduler{
		base:      NewSmartScheduler(profile),
		getHealth: getHealth,
		getParent: getParent,
	}
}

// Next decides the next ping interval based on role, health, tree state, and priority.
func (s *TreeScheduler) Next(d *TrackedDevice, health HealthState, now time.Time) time.Duration {
	// --------------------------------------------------
	// 1) Base interval (role-based)
	// --------------------------------------------------
	interval := s.base.Next(d, health, now)

	// --------------------------------------------------
	// 2) Health-based boost (self)
	// --------------------------------------------------
	old := interval
	interval = applyHealthBoost(interval, health)

	if interval != old {
		log.Printf(
			"[Scheduler][Health] boost device=%s state=%s from=%s to=%s",
			d.DeviceID, health, old, interval,
		)
	}

	// --------------------------------------------------
	// 3) Manual priority override
	// Convention: smaller number = higher priority
	// --------------------------------------------------
	if d.Meta.Priority != nil {
		p := *d.Meta.Priority

		switch {
		case p <= 1:
			newI := maxDur(time.Second, interval/3)
			if newI != interval {
				log.Printf(
					"[Scheduler][Priority] boost device=%s priority=%d from=%s to=%s",
					d.DeviceID, p, interval, newI,
				)
			}
			interval = newI

		case p == 2:
			newI := maxDur(time.Second, interval/2)
			if newI != interval {
				log.Printf(
					"[Scheduler][Priority] boost device=%s priority=%d from=%s to=%s",
					d.DeviceID, p, interval, newI,
				)
			}
			interval = newI

		case p >= 5:
			interval = interval * 2
		}
	}

	// --------------------------------------------------
	// 4) Tree rule: parent offline → throttle children
	// --------------------------------------------------
	if d.Meta.ParentID != nil && *d.Meta.ParentID != "" {
		parentID := *d.Meta.ParentID
		if pst, ok := s.getHealth(parentID); ok && pst == HealthOffline {
			depth := s.depthOf(d.DeviceID, 16)
			minDelay := time.Duration(10+depth*5) * time.Second

			if interval < minDelay {
				log.Printf(
					"[Scheduler][Tree] throttle device=%s parent=%s depth=%d from=%s to=%s",
					d.DeviceID, parentID, depth, interval, minDelay,
				)
				interval = minDelay
			}
		}
	}

	// --------------------------------------------------
	// 5) Safety floor
	// --------------------------------------------------
	if interval < time.Second {
		interval = time.Second
	}

	return interval
}

// depthOf calculates depth in tree (cycle-safe).
func (s *TreeScheduler) depthOf(deviceID string, maxDepth int) int {
	visited := map[string]bool{}
	cur := deviceID
	depth := 0

	for depth < maxDepth {
		if visited[cur] {
			break // cycle protection
		}
		visited[cur] = true

		p := s.getParent(cur)
		if p == nil || *p == "" {
			break
		}
		cur = *p
		depth++
	}
	return depth
}

// applyHealthBoost adjusts interval based on health state.
func applyHealthBoost(interval time.Duration, st HealthState) time.Duration {
	switch st {
	case HealthOffline:
		return interval / 4
	case HealthDegraded:
		return interval / 2
	default:
		return interval
	}
}

// maxDur returns the max of two durations.
func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
