package pingx

import (
	"math"
	"time"
)

type Ring struct {
	Max     int
	Samples []PingSample
}

func (r *Ring) Add(s PingSample) {
	r.Samples = append(r.Samples, s)
	if len(r.Samples) > r.Max {
		r.Samples = r.Samples[len(r.Samples)-r.Max:]
	}
}

func (r *Ring) Stats(deviceID string) WindowStats {
	n := len(r.Samples)
	if n == 0 {
		return WindowStats{DeviceID: deviceID}
	}
	var ok int
	var latSum float64
	maxLat := 0
	var lastSuccess *time.Time

	// jitter via stddev on successful samples
	var vals []float64
	consFail := 0
	consSuccess := 0

	for _, s := range r.Samples {
		if s.Success {
			ok++
			latSum += float64(s.LatencyMs)
			if s.LatencyMs > maxLat {
				maxLat = s.LatencyMs
			}
			t := s.At
			lastSuccess = &t
			vals = append(vals, float64(s.LatencyMs))
			consFail = 0
			consSuccess++
		} else {
			consFail++
			consSuccess = 0
		}
	}

	successRate := float64(ok) / float64(n)
	lossRate := 1.0 - successRate

	avg := 0.0
	if ok > 0 {
		avg = latSum / float64(ok)
	}

	jitter := 0.0
	if len(vals) >= 2 {
		mean := avg
		var v float64
		for _, x := range vals {
			d := x - mean
			v += d * d
		}
		jitter = math.Sqrt(v / float64(len(vals)))
	}

	return WindowStats{
		DeviceID:             deviceID,
		SampleCount:          n,
		SuccessRate:          successRate,
		LossRate:             lossRate,
		AvgLatency:           avg,
		MaxLatency:           maxLat,
		Jitter:               jitter,
		ConsecutiveFailures:  consFail,
		ConsecutiveSuccesses: consSuccess,
		LastSuccessAt:        lastSuccess,
	}
}

func ConfidenceFromStats(rs RolePingSettings, st WindowStats) (score int, state HealthState) {
	// Base: success rate (0..100)
	sr := int(math.Round(st.SuccessRate * 100))

	// Normalize missing thresholds (backward compatibility)
	if rs.LatencyGoodMaxMs <= 0 {
		rs.LatencyGoodMaxMs = 50
	}
	if rs.LatencyWarnMaxMs <= 0 {
		rs.LatencyWarnMaxMs = 150
	}
	if rs.LatencyDangerMaxMs <= 0 {
		rs.LatencyDangerMaxMs = 500
	}
	if rs.LossGoodMaxPct <= 0 {
		rs.LossGoodMaxPct = 5
	}
	if rs.LossWarnMaxPct <= 0 {
		rs.LossWarnMaxPct = 15
	}
	if rs.LossDangerMaxPct <= 0 {
		rs.LossDangerMaxPct = 40
	}

	// Latency score based on configured thresholds (0..100)
	latScore := 100
	switch {
	case st.AvgLatency <= 0:
		latScore = 100
	case st.AvgLatency <= float64(rs.LatencyGoodMaxMs):
		latScore = 100
	case st.AvgLatency <= float64(rs.LatencyWarnMaxMs):
		latScore = 75
	case st.AvgLatency <= float64(rs.LatencyDangerMaxMs):
		latScore = 45
	default:
		latScore = 20
	}

	// Loss score (0..100)
	lossPct := st.LossRate * 100.0
	lossScore := 100
	switch {
	case st.SampleCount == 0:
		lossScore = 100
	case lossPct <= float64(rs.LossGoodMaxPct):
		lossScore = 100
	case lossPct <= float64(rs.LossWarnMaxPct):
		lossScore = 75
	case lossPct <= float64(rs.LossDangerMaxPct):
		lossScore = 45
	default:
		lossScore = 20
	}

	// Stability score from jitter: jitter penalty after 20ms
	stab := 100
	if st.Jitter > 20 {
		stab = int(math.Max(0, 100-(st.Jitter-20)*2))
	}

	// Extra penalty on consecutive failures
	failPenalty := st.ConsecutiveFailures * 8

	// Weighted confidence
	wSR, wLat, wLoss, wStab := 0.55, 0.20, 0.15, 0.10
	raw := int(math.Round(float64(sr)*wSR + float64(latScore)*wLat + float64(lossScore)*wLoss + float64(stab)*wStab))
	raw = raw - failPenalty
	if raw < 0 {
		raw = 0
	}
	if raw > 100 {
		raw = 100
	}

	// Map to state
	// - Offline if confidence is 0 OR sustained failure.
	// - Likely_offline if confidence very low OR loss/latency in danger band.
	switch {
	case raw >= 90:
		return raw, HealthOnline
	case raw >= 75:
		return raw, HealthOnlineWarning
	case raw >= 50:
		return raw, HealthDegraded
	case raw >= 1:
		return raw, HealthLikelyOffline
	default:
		return raw, HealthOffline
	}
}

// ResolveHealthState applies the role's explicit availability thresholds on top
// of the quality/confidence state. OfflineAfter controls when a device may be
// declared fully offline; RecoverAfter controls how many consecutive successful
// samples are required before an already-offline device leaves that state.
// This keeps availability hysteresis separate from quality scoring.
func ResolveHealthState(rs RolePingSettings, st WindowStats, previous HealthState, quality HealthState) HealthState {
	offlineAfter := rs.OfflineAfter
	if offlineAfter <= 0 {
		offlineAfter = 1
	}
	recoverAfter := rs.RecoverAfter
	if recoverAfter <= 0 {
		recoverAfter = 1
	}

	if st.ConsecutiveFailures >= offlineAfter {
		return HealthOffline
	}

	if previous == HealthOffline && st.ConsecutiveSuccesses < recoverAfter {
		return HealthOffline
	}

	// Confidence can reach zero on a short rolling window before OfflineAfter
	// has been satisfied. Preserve the explicit availability threshold by using
	// likely_offline until the failure streak reaches OfflineAfter.
	if quality == HealthOffline && st.ConsecutiveFailures < offlineAfter {
		return HealthLikelyOffline
	}

	return quality
}

// ResolveHealthStateByCycle applies OfflineAfter/RecoverAfter to monitoring
// cycles rather than raw probe samples. This keeps ProbesPerCycle/BurstOnFail
// from artificially accelerating availability transitions.
func ResolveHealthStateByCycle(rs RolePingSettings, c AvailabilityCounters, previous HealthState, quality HealthState) HealthState {
	offlineAfter := rs.OfflineAfter
	if offlineAfter <= 0 {
		offlineAfter = 1
	}
	recoverAfter := rs.RecoverAfter
	if recoverAfter <= 0 {
		recoverAfter = 1
	}
	if c.ConsecutiveFailedCycles >= offlineAfter {
		return HealthOffline
	}
	if previous == HealthOffline && c.ConsecutiveSuccessfulCycles < recoverAfter {
		return HealthOffline
	}
	if quality == HealthOffline && c.ConsecutiveFailedCycles < offlineAfter {
		return HealthLikelyOffline
	}
	return quality
}
