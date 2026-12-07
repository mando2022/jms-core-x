package alerts

import (
	"fmt"
	"strings"
	"time"
)

// DefaultRuleTable documents the mapping used by readiness evaluation.
// This is returned via /api/alerts/readiness/rules for transparency.
func DefaultRuleTable() map[string]map[string]any {
	return map[string]map[string]any{
		"location": {
			"OFFLINE":              map[string]any{"severity": "critical"},
			"UNREACHABLE_UPSTREAM": map[string]any{"severity": "critical"},
			"LIKELY_OFFLINE":       map[string]any{"severity": "major"},
			"DEGRADED":             map[string]any{"severity": "minor"},
			"AT_RISK":              map[string]any{"severity": "warning"},
			"ONLINE_WARNING":       map[string]any{"severity": "warning"},
		},
		"device": {
			"offline":          map[string]any{"severity": "critical"},
			"likely_offline":   map[string]any{"severity": "major"},
			"degraded":         map[string]any{"severity": "minor"},
			"online_warning":   map[string]any{"severity": "warning"},
			"flapping":         map[string]any{"severity": "warning"},
			"monitoring_issue": map[string]any{"severity": "warning"},
		},
	}
}

func severityRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return 5
	case "major":
		return 4
	case "minor":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	default:
		return 0
	}
}

// FromLocationNode converts a location effective state into an alert candidate.
// Returns nil if no alert should be emitted for the given state.
func FromLocationNode(locationID, locationName, state, cause, causeDeviceID string, now time.Time) *AlertCandidate {
	st := strings.ToUpper(strings.TrimSpace(state))
	if st == "" {
		st = "UNKNOWN"
	}

	// Unknown/Online are not alert-worthy in readiness mode by default.
	switch st {
	case "ONLINE", "UNKNOWN":
		return nil
	}

	sev := "info"
	impact := "NONE"
	c := strings.ToUpper(strings.TrimSpace(cause))
	switch c {
	case "LOCAL_DOWN", "LINK_DEGRADED":
		impact = "LOCAL"
	case "UPSTREAM_DEVICE_DOWN", "ANCESTOR_DOWN":
		impact = "UPSTREAM"
	}

	switch st {
	case "OFFLINE", "UNREACHABLE_UPSTREAM":
		sev = "critical"
	case "LIKELY_OFFLINE":
		sev = "major"
	case "DEGRADED":
		sev = "minor"
	case "AT_RISK", "ONLINE_WARNING":
		sev = "warning"
	default:
		sev = "info"
	}

	title := fmt.Sprintf("Location %s: %s", safeName(locationName, locationID), st)
	msg := buildLocationMessage(locationName, st, c, causeDeviceID)

	id := fmt.Sprintf("loc:%s:%s:%s", locationID, st, strings.ToLower(sev))
	return &AlertCandidate{
		ID:           id,
		Kind:         "location",
		EntityID:     locationID,
		EntityName:   locationName,
		Severity:     sev,
		SeverityRank: severityRank(sev),
		State:        st,
		Cause:        c,
		Impact:       impact,
		CauseDevice:  strings.TrimSpace(causeDeviceID),
		Title:        title,
		Message:      msg,
		CreatedAt:    now,
	}
}

// FromDevice converts a device state into an alert candidate.
// Returns nil if no alert should be emitted for the given state.
func FromDevice(deviceID, state string, now time.Time) *AlertCandidate {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil
	}
	st := strings.ToLower(strings.TrimSpace(state))
	switch st {
	case "offline", "likely_offline", "degraded", "online_warning", "flapping", "monitoring_issue":
		// eligible
	default:
		return nil
	}
	sev := "info"
	switch st {
	case "offline":
		sev = "critical"
	case "likely_offline":
		sev = "major"
	case "degraded":
		sev = "minor"
	case "online_warning", "flapping", "monitoring_issue":
		sev = "warning"
	}
	title := fmt.Sprintf("Device %s: %s", deviceID, strings.ToUpper(st))
	msg := fmt.Sprintf("Device %s reported state %s", deviceID, strings.ToUpper(st))
	id := fmt.Sprintf("dev:%s:%s:%s", deviceID, st, strings.ToLower(sev))
	return &AlertCandidate{
		ID:           id,
		Kind:         "device",
		EntityID:     deviceID,
		Severity:     sev,
		SeverityRank: severityRank(sev),
		State:        strings.ToUpper(st),
		Title:        title,
		Message:      msg,
		CreatedAt:    now,
	}
}

func safeName(name, fallback string) string {
	n := strings.TrimSpace(name)
	if n != "" {
		return n
	}
	return fallback
}

func buildLocationMessage(name, state, cause, causeDeviceID string) string {
	base := fmt.Sprintf("Location %s is %s", safeName(name, "(unknown)"), state)
	c := strings.ToUpper(strings.TrimSpace(cause))
	switch c {
	case "LOCAL_DOWN":
		return base + " due to local devices being down"
	case "UPSTREAM_DEVICE_DOWN":
		if strings.TrimSpace(causeDeviceID) != "" {
			return base + fmt.Sprintf(" due to upstream device %s being down", strings.TrimSpace(causeDeviceID))
		}
		return base + " due to upstream device being down"
	case "ANCESTOR_DOWN":
		return base + " due to upstream location being down"
	case "LINK_DEGRADED":
		return base + " due to degraded uplink"
	default:
		return base
	}
}

func Summarize(cands []AlertCandidate) Summary {
	s := Summary{Total: len(cands)}
	for _, c := range cands {
		switch strings.ToLower(c.Severity) {
		case "critical":
			s.Critical++
		case "major":
			s.Major++
		case "minor":
			s.Minor++
		case "warning":
			s.Warning++
		case "info":
			s.Info++
		}
	}
	return s
}
