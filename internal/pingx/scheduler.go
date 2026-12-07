package pingx

import "time"

type Scheduler interface {
	Next(d *TrackedDevice, health HealthState, now time.Time) time.Duration
}
