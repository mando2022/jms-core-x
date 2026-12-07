package alerts

import (
	"encoding/json"
	"strings"
)

// AlertPolicies controls which computed candidates are considered "alert-worthy".
// This is intentionally a PREVIEW/READINESS feature: it does not send notifications.
// Policies are applied as a deterministic filter over the candidate list.

type KindPolicy struct {
	Enabled     bool   `json:"enabled"`
	MinSeverity string `json:"min_severity"` // critical|major|minor|warning|info
}

type AlertPolicies struct {
	Version  int        `json:"version"`
	Enabled  bool       `json:"enabled"`
	Device   KindPolicy `json:"device"`
	Location KindPolicy `json:"location"`

	// Optional overrides (additive). Keys are normalized to lower-case.
	// RoleOverrides apply to device candidates by device role (trusted_devices.dtype).
	RoleOverrides map[string]KindPolicy `json:"role_overrides,omitempty"`

	// GroupOverrides apply by group_id. The value map may contain:
	//   "device"   -> KindPolicy
	//   "location" -> KindPolicy
	GroupOverrides map[string]map[string]KindPolicy `json:"group_overrides,omitempty"`

	// Flap protection: minimum seconds a state must persist before it becomes alert-worthy.
	// Keys: critical|major|minor|warning|info
	FlapMinSeconds map[string]int `json:"flap_min_seconds,omitempty"`
}

func DefaultPolicies() AlertPolicies {
	return AlertPolicies{
		Version: 2,
		Enabled: true,
		Device: KindPolicy{
			Enabled:     true,
			MinSeverity: "major", // offline+likely_offline by default
		},
		Location: KindPolicy{
			Enabled:     true,
			MinSeverity: "minor", // degraded+ by default
		},
		RoleOverrides:  map[string]KindPolicy{},
		GroupOverrides: map[string]map[string]KindPolicy{},
		FlapMinSeconds: map[string]int{"critical": 120, "major": 60, "minor": 0, "warning": 0, "info": 0},
	}
}

func (p AlertPolicies) Normalize() AlertPolicies {
	if p.Version == 0 {
		p.Version = 1
	}
	p.Device.MinSeverity = strings.ToLower(strings.TrimSpace(p.Device.MinSeverity))
	p.Location.MinSeverity = strings.ToLower(strings.TrimSpace(p.Location.MinSeverity))
	if p.Device.MinSeverity == "" {
		p.Device.MinSeverity = DefaultPolicies().Device.MinSeverity
	}
	if p.Location.MinSeverity == "" {
		p.Location.MinSeverity = DefaultPolicies().Location.MinSeverity
	}

	// Normalize overrides
	if p.RoleOverrides == nil {
		p.RoleOverrides = map[string]KindPolicy{}
	} else {
		norm := map[string]KindPolicy{}
		for k, v := range p.RoleOverrides {
			kk := strings.ToLower(strings.TrimSpace(k))
			v.MinSeverity = strings.ToLower(strings.TrimSpace(v.MinSeverity))
			if v.MinSeverity == "" {
				v.MinSeverity = DefaultPolicies().Device.MinSeverity
			}
			norm[kk] = v
		}
		p.RoleOverrides = norm
	}
	if p.GroupOverrides == nil {
		p.GroupOverrides = map[string]map[string]KindPolicy{}
	} else {
		normG := map[string]map[string]KindPolicy{}
		for gid, mm := range p.GroupOverrides {
			gk := strings.TrimSpace(gid)
			if gk == "" || mm == nil {
				continue
			}
			nm := map[string]KindPolicy{}
			for kind, v := range mm {
				kk := strings.ToLower(strings.TrimSpace(kind))
				v.MinSeverity = strings.ToLower(strings.TrimSpace(v.MinSeverity))
				if v.MinSeverity == "" {
					if kk == "location" {
						v.MinSeverity = DefaultPolicies().Location.MinSeverity
					} else {
						v.MinSeverity = DefaultPolicies().Device.MinSeverity
					}
				}
				nm[kk] = v
			}
			normG[gk] = nm
		}
		p.GroupOverrides = normG
	}
	if p.FlapMinSeconds == nil || len(p.FlapMinSeconds) == 0 {
		p.FlapMinSeconds = DefaultPolicies().FlapMinSeconds
	}

	return p
}

func (p AlertPolicies) MarshalJSONBytes() ([]byte, error) {
	pp := p.Normalize()
	return json.Marshal(pp)
}

func MinRankForSeverity(sev string) int {
	return severityRank(sev)
}

// EvaluateCandidate checks whether a candidate passes policies, and if not, returns a deterministic
// suppression reason and bucket for readiness explainability.
// Buckets:
//   - waiting: candidate is valid but still within stabilization / flap-min-seconds window
//   - policy:  candidate is filtered by configuration / min severity / disabled kind
func EvaluateCandidate(c AlertCandidate, p AlertPolicies) (keep bool, suppressedBucket string, suppressedReason string) {
	pp := p.Normalize()
	if !pp.Enabled {
		return false, "policy", "policies_disabled"
	}

	kind := strings.ToLower(strings.TrimSpace(c.Kind))
	// Base policy
	kp := KindPolicy{Enabled: true, MinSeverity: "info"}
	switch kind {
	case "device":
		kp = pp.Device
	case "location":
		kp = pp.Location
	default:
		return false, "policy", "unknown_kind"
	}
	if !kp.Enabled {
		return false, "policy", "kind_disabled"
	}

	// Role override (devices only)
	if kind == "device" {
		rk := strings.ToLower(strings.TrimSpace(c.Role))
		if rk != "" {
			if ov, ok := pp.RoleOverrides[rk]; ok {
				kp = ov
			}
		}
	}

	// Group overrides
	if kind == "device" && len(c.GroupIDs) > 0 {
		for _, gid := range c.GroupIDs {
			if mm, ok := pp.GroupOverrides[gid]; ok {
				if ov, ok2 := mm["device"]; ok2 {
					kp = ov
					break
				}
			}
		}
	}
	if kind == "location" {
		if mm, ok := pp.GroupOverrides[c.EntityID]; ok {
			if ov, ok2 := mm["location"]; ok2 {
				kp = ov
			}
		}
	}

	minRank := MinRankForSeverity(kp.MinSeverity)
	if c.SeverityRank < minRank {
		return false, "policy", "below_min_severity"
	}

	// Flap protection / stabilization window
	if pp.FlapMinSeconds != nil {
		if minSec, ok := pp.FlapMinSeconds[strings.ToLower(strings.TrimSpace(c.Severity))]; ok && minSec > 0 {
			if c.StateAgeSec > 0 && c.StateAgeSec < minSec {
				return false, "waiting", "state_too_recent"
			}
		}
	}

	return true, "", ""
}

func ApplyPolicies(cands []AlertCandidate, p AlertPolicies) []AlertCandidate {
	out := make([]AlertCandidate, 0, len(cands))
	for _, c := range cands {
		if ok, _, _ := EvaluateCandidate(c, p); !ok {
			continue
		}

		// Ensure Count defaults to 1 for downstream grouping UI.
		if c.Count <= 0 {
			c.Count = 1
		}
		out = append(out, c)
	}
	return out
}
