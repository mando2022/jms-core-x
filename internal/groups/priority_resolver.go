package groups

import "strings"

// Canonical priority values (stored/expected in DB as UPPERCASE).
const (
	PriorityLow    = "LOW"
	PriorityNormal = "NORMAL"
	PriorityHigh   = "HIGH"
)

// priorityRank defines ordering: higher = more important.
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

// ResolveEffectivePriorityFromGroups extracts priorities from Groups then resolves.
func ResolveEffectivePriorityFromGroups(gs []Group) string {
	if len(gs) == 0 {
		return PriorityNormal
	}
	ps := make([]string, 0, len(gs))
	for _, g := range gs {
		ps = append(ps, g.Priority)
	}
	return ResolveEffectivePriority(ps)
}
