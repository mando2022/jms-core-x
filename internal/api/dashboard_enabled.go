package api

import (
	"os"
	"strings"
)

// dashboardEnabled controls whether the dashboard aggregation endpoint is exposed.
//
// Behaviour:
//   - Default: enabled.
//   - To disable: set DASHBOARD_ENABLED=0/false/no/off/disabled.
func dashboardEnabled() bool {
	return envFlagDefaultTrue("DASHBOARD_ENABLED")
}

// dashboardDedupLinksEnabled controls whether the dashboard summary endpoint deduplicates
// technology links.
//
// Behaviour:
//   - Default: disabled.
//   - To enable: set DASHBOARD_DEDUP_LINKS=1/true/yes/on.
func dashboardDedupLinksEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("DASHBOARD_DEDUP_LINKS")))
	if v == "" {
		return false
	}
	if v == "1" || v == "true" || v == "yes" || v == "on" || v == "enabled" {
		return true
	}
	return false
}

// dashboardTechEnabled controls whether the dashboard technology graph endpoint is exposed.
//
// Behaviour:
//   - Default: enabled.
//   - To disable: set DASHBOARD_TECH_ENABLED=0/false/no/off/disabled.
func dashboardTechEnabled() bool {
	return envFlagDefaultTrue("DASHBOARD_TECH_ENABLED")
}

// envFlagDefaultTrue parses an env var as a boolean feature flag.
//
// Behaviour:
//   - Empty/unset: true
//   - Explicit falsey values: 0/false/no/off/disabled => false
//   - Anything else: true
func envFlagDefaultTrue(name string) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(name)))
	if v == "" {
		return true
	}
	switch v {
	case "0", "false", "no", "off", "disabled":
		return false
	default:
		return true
	}
}

// dashboardTechExcludedRoleIDs returns role_ids to exclude from the technology graph.
//
// Behaviour:
//   - Default: include all Managed devices, including receiving CPE roles.
//   - Override: set DASHBOARD_TECH_EXCLUDE_ROLE_IDS (comma-separated).
func dashboardTechExcludedRoleIDs() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("DASHBOARD_TECH_EXCLUDE_ROLE_IDS"))
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(strings.ToLower(part))
		if p == "" {
			continue
		}
		out[p] = true
	}
	return out
}
