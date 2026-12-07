package alerts

import (
	"discoverypro/internal/topology"
	"sort"
	"strings"
)

// AlertGroup is an aggregated view of alert candidates grouped by root-cause key.
type AlertGroup struct {
	Key           string                 `json:"key"`
	GroupingBasis string                 `json:"grouping_basis,omitempty"` // cause|location|entity|candidate
	RootKind      string                 `json:"root_kind,omitempty"`      // device|location|candidate
	RootEntityID  string                 `json:"root_entity_id,omitempty"`
	Severity      string                 `json:"severity"`
	SeverityRank  int                    `json:"severity_rank"`
	Impact        string                 `json:"impact,omitempty"`
	Cause         string                 `json:"cause,omitempty"`
	CauseDevice   string                 `json:"cause_device_id,omitempty"`
	LocationID    string                 `json:"location_id,omitempty"`
	Count         int                    `json:"count"`
	Title         string                 `json:"title"`
	Message       string                 `json:"message"`
	Candidates    []AlertCandidate       `json:"candidates,omitempty"`
	Branch        *topology.BranchOutage `json:"branch,omitempty"`
}

// groupIdentity describes why candidates are allowed to share a root-cause key.
//
// P0-B invariant: a location assignment by itself is not proof that two device
// alerts have the same root cause. Device candidates without explicit causal
// evidence therefore fall back to their own entity/state identity instead of a
// broad severity/location bucket such as "critical||||" or
// "critical|<location>|||".
type groupIdentity struct {
	key          string
	basis        string
	rootKind     string
	rootEntityID string
	locationID   string
}

func canonicalKeyPart(v string) string {
	v = strings.TrimSpace(v)
	// Group keys are joined with '|'. Escape the delimiter and the escape marker
	// itself so distinct source values cannot collapse onto the same key.
	v = strings.ReplaceAll(v, "%", "%25")
	v = strings.ReplaceAll(v, "|", "%7C")
	return v
}

func normalizedIdentityForKey(kind, v string) string {
	v = strings.TrimSpace(v)
	// Device ids are MAC addresses in the current alert model and are compared
	// case-insensitively elsewhere. Other entity ids (notably location ids) are
	// kept byte-for-byte after trimming because their storage may be case-sensitive.
	if strings.EqualFold(strings.TrimSpace(kind), "device") {
		return strings.ToLower(v)
	}
	return v
}

func identityForCandidate(c AlertCandidate) groupIdentity {
	if c.Branch != nil {
		root := c.Branch.Root
		return groupIdentity{key: "v3|branch|" + canonicalKeyPart(root.MAC), basis: "cause", rootKind: "device", rootEntityID: root.MAC, locationID: root.LocationID}
	}
	sev := strings.ToLower(strings.TrimSpace(c.Severity))
	kind := strings.ToLower(strings.TrimSpace(c.Kind))
	entityIDRaw := strings.TrimSpace(c.EntityID)
	entityID := normalizedIdentityForKey(kind, entityIDRaw)
	state := strings.ToUpper(strings.TrimSpace(c.State))
	impact := strings.ToUpper(strings.TrimSpace(c.Impact))
	cause := strings.ToUpper(strings.TrimSpace(c.Cause))
	causeDeviceRaw := strings.TrimSpace(c.CauseDevice)
	causeDevice := normalizedIdentityForKey("device", causeDeviceRaw)
	locRaw := strings.TrimSpace(c.LocationID)
	if locRaw == "" && kind == "location" {
		locRaw = entityIDRaw
	}
	loc := normalizedIdentityForKey("location", locRaw)

	// Strongest evidence: an explicit cause device. Keep the legacy safe key
	// format for causal/location groups so existing legitimate incidents do not
	// churn solely because P0-B was deployed. Only the unsafe device fallback is
	// versioned below.
	if causeDevice != "" {
		return groupIdentity{
			key:          strings.Join([]string{sev, locRaw, impact, cause, strings.ToUpper(causeDeviceRaw)}, "|"),
			basis:        "cause",
			rootKind:     "device",
			rootEntityID: causeDeviceRaw,
			locationID:   locRaw,
		}
	}

	// A location candidate represents the location itself as the correlated
	// root. LOCAL_DOWN/LINK_DEGRADED/ancestor-derived states can therefore stay
	// grouped at that location even when no individual cause device is known.
	if kind == "location" && loc != "" {
		return groupIdentity{
			key:          strings.Join([]string{sev, locRaw, impact, cause, ""}, "|"),
			basis:        "location",
			rootKind:     "location",
			rootEntityID: locRaw,
			locationID:   locRaw,
		}
	}

	// Independent devices must never share a broad severity/location fallback.
	// Include the effective state so different event types on the same entity do
	// not alias if they happen to have the same severity.
	if entityID != "" {
		return groupIdentity{
			key: strings.Join([]string{
				"v2", "entity", canonicalKeyPart(sev), canonicalKeyPart(kind),
				canonicalKeyPart(entityID), canonicalKeyPart(state),
			}, "|"),
			basis:        "entity",
			rootKind:     kind,
			rootEntityID: entityIDRaw,
			locationID:   locRaw,
		}
	}

	// Defensive final fallback for malformed/non-device future candidates. The
	// candidate ID is already the stable alert identity used by the UI.
	candidateID := strings.TrimSpace(c.ID)
	return groupIdentity{
		key: strings.Join([]string{
			"v2", "candidate", canonicalKeyPart(sev), canonicalKeyPart(candidateID), canonicalKeyPart(state),
		}, "|"),
		basis:        "candidate",
		rootKind:     "candidate",
		rootEntityID: candidateID,
		locationID:   locRaw,
	}
}

// GroupByRootCause groups candidates only when the candidate itself carries a
// defensible shared root-cause identity. Independent device candidates fall
// back to per-entity keys; this prevents collisions such as group:critical||||.
func GroupByRootCause(cands []AlertCandidate) []AlertGroup {
	m := map[string]*AlertGroup{}
	order := make([]string, 0)

	for _, c := range cands {
		identity := identityForCandidate(c)
		g, ok := m[identity.key]
		if !ok {
			g = &AlertGroup{
				Key:           identity.key,
				GroupingBasis: identity.basis,
				RootKind:      identity.rootKind,
				RootEntityID:  identity.rootEntityID,
				Severity:      c.Severity,
				SeverityRank:  c.SeverityRank,
				Impact:        c.Impact,
				Cause:         c.Cause,
				CauseDevice:   c.CauseDevice,
				LocationID:    identity.locationID,
				Count:         0,
				Title:         c.Title,
				Message:       c.Message,
				Candidates:    []AlertCandidate{},
				Branch:        c.Branch,
			}
			m[identity.key] = g
			order = append(order, identity.key)
		}
		cnt := c.Count
		if cnt <= 0 {
			cnt = 1
		}
		g.Count += cnt
		if c.Branch != nil {
			g.Count = len(c.Branch.Confirmed) + len(c.Branch.Expected)
			if c.Kind == "device" && normalizedIdentityForKey("device", c.EntityID) == c.Branch.Root.MAC {
				g.Title, g.Message = c.Title, c.Message
			}
			g.Impact, g.Cause = "UPSTREAM", "DEVICE_FEED_OUTAGE"
		}
		if c.SeverityRank > g.SeverityRank {
			g.SeverityRank, g.Severity = c.SeverityRank, c.Severity
		}
		g.Candidates = append(g.Candidates, c)
	}

	groups := make([]AlertGroup, 0, len(order))
	for _, k := range order {
		groups = append(groups, *m[k])
	}

	// Stable sort: severity rank desc, then key.
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].SeverityRank != groups[j].SeverityRank {
			return groups[i].SeverityRank > groups[j].SeverityRank
		}
		return groups[i].Key < groups[j].Key
	})
	return groups
}
