package topology

import "strings"

// PlanCreateLink builds the post-mutation topology entirely in memory.
// It returns the validated candidate graph plus the IDs that would be disabled
// by replace-upstream semantics. No database state is changed here.
func PlanCreateLink(existing []TopologyLink, incoming TopologyLink, maxDepth int) ([]TopologyLink, []string, error) {
	links := cloneLinks(existing)
	disabled := disableConflictingDownstreams(links, incoming, "")
	links = append(links, incoming)
	if err := ValidateLinks(links, maxDepth); err != nil {
		return nil, nil, err
	}
	return links, disabled, nil
}

// PlanUpdateLink is the update equivalent of PlanCreateLink. The target row is
// replaced only in memory, conflicting active upstreams are disabled in memory,
// and the complete candidate graph is validated before any SQL write occurs.
func PlanUpdateLink(existing []TopologyLink, incoming TopologyLink, maxDepth int) ([]TopologyLink, []string, error) {
	links := cloneLinks(existing)
	found := false
	for i := range links {
		if links[i].ID == incoming.ID {
			links[i] = incoming
			found = true
			break
		}
	}
	if !found {
		return nil, nil, ErrLinkNotFound
	}
	disabled := disableConflictingDownstreams(links, incoming, incoming.ID)
	if err := ValidateLinks(links, maxDepth); err != nil {
		return nil, nil, err
	}
	return links, disabled, nil
}

func cloneLinks(in []TopologyLink) []TopologyLink {
	out := make([]TopologyLink, len(in))
	copy(out, in)
	return out
}

func disableConflictingDownstreams(links []TopologyLink, incoming TopologyLink, skipID string) []string {
	if !incoming.Enabled || incoming.DownstreamDeviceMAC == nil {
		return nil
	}
	dm := strings.ToLower(strings.TrimSpace(*incoming.DownstreamDeviceMAC))
	if dm == "" {
		return nil
	}
	var disabled []string
	for i := range links {
		if links[i].ID == skipID || !links[i].Enabled || links[i].DownstreamDeviceMAC == nil {
			continue
		}
		existingDM := strings.ToLower(strings.TrimSpace(*links[i].DownstreamDeviceMAC))
		if existingDM != dm {
			continue
		}
		links[i].Enabled = false
		disabled = append(disabled, links[i].ID)
	}
	return disabled
}
