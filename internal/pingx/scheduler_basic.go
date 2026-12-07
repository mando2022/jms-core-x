package pingx

import "time"

// BasicScheduler pings all devices with fixed interval.
type BasicScheduler struct {
	Interval time.Duration
}

func NewBasicScheduler(interval time.Duration) *BasicScheduler {
	return &BasicScheduler{Interval: interval}
}

func (s *BasicScheduler) Next(d *TrackedDevice, now time.Time) time.Duration {
	return s.Interval
}
