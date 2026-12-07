package trusted

import "strings"

// Canonical priority values (expected in DB as UPPERCASE).
const (
	PriorityLow    = "LOW"
	PriorityNormal = "NORMAL"
	PriorityHigh   = "HIGH"
)

// higher = more important
var priorityRank = map[string]int{
	PriorityLow:    1,
	PriorityNormal: 2,
	PriorityHigh:   3,
}

// NormalizePriority converts any input into a canonical priority value.
// Unknown/empty values default to NORMAL.
func NormalizePriority(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return PriorityNormal
	}
	p = strings.ToUpper(p)

	switch p {
	case PriorityLow, PriorityNormal, PriorityHigh:
		return p
	default:
		return PriorityNormal
	}
}

// ResolveEffectivePriority returns the highest priority among inputs.
// If list is empty (or all invalid), returns NORMAL.
func ResolveEffectivePriority(priorities []string) string {
	best := PriorityNormal
	bestRank := priorityRank[best]

	for _, raw := range priorities {
		p := NormalizePriority(raw)
		if r := priorityRank[p]; r > bestRank {
			best = p
			bestRank = r
		}
	}
	return best
}

// ResolveEffectivePriorityFromGroups computes the effective priority from device groups.
// Uses GroupInfo.Priority. Defaults to NORMAL if empty/unknown.
func ResolveEffectivePriorityFromGroups(gs []GroupInfo) string {
	if len(gs) == 0 {
		return PriorityNormal
	}
	prs := make([]string, 0, len(gs))
	for _, g := range gs {
		prs = append(prs, g.Priority)
	}
	return ResolveEffectivePriority(prs)
}
