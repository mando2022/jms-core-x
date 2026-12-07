package api

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"discoverypro/internal/groups"
	"discoverypro/internal/trusted"
)

// rebootTargetSelector selects Managed devices through the existing group model.
// Selection semantics are intentionally predictable:
//   - AND across every selected group, including groups of the same type.
//   - A device missing any selected membership is outside the scope.
//
// Empty categories do not constrain the selection.
type rebootTargetSelector struct {
	LocationGroupIDs []string `json:"location_group_ids,omitempty"`
	RoleGroupIDs     []string `json:"role_group_ids,omitempty"`
	FirmwareGroupIDs []string `json:"firmware_group_ids,omitempty"`
	TagGroupIDs      []string `json:"tag_group_ids,omitempty"`
}

func (s rebootTargetSelector) empty() bool {
	return len(s.LocationGroupIDs) == 0 && len(s.RoleGroupIDs) == 0 && len(s.FirmwareGroupIDs) == 0 && len(s.TagGroupIDs) == 0
}

func normalizeSelectorIDs(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		key := strings.ToLower(id)
		if id == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}

func normalizeRebootTargetSelector(s rebootTargetSelector) rebootTargetSelector {
	s.LocationGroupIDs = normalizeSelectorIDs(s.LocationGroupIDs)
	s.RoleGroupIDs = normalizeSelectorIDs(s.RoleGroupIDs)
	s.FirmwareGroupIDs = normalizeSelectorIDs(s.FirmwareGroupIDs)
	s.TagGroupIDs = normalizeSelectorIDs(s.TagGroupIDs)
	return s
}

func selectorKinds(s rebootTargetSelector) map[string][]string {
	s = normalizeRebootTargetSelector(s)
	return map[string][]string{
		"location": s.LocationGroupIDs,
		"role":     s.RoleGroupIDs,
		"firmware": s.FirmwareGroupIDs,
		"tag":      s.TagGroupIDs,
	}
}

func validateRebootTargetSelector(s rebootTargetSelector, catalog []groups.Group) error {
	s = normalizeRebootTargetSelector(s)
	byID := make(map[string]string, len(catalog))
	for _, g := range catalog {
		id := strings.ToLower(strings.TrimSpace(g.ID))
		if id != "" {
			byID[id] = strings.ToLower(strings.TrimSpace(g.GroupType))
		}
	}
	for kind, ids := range selectorKinds(s) {
		for _, id := range ids {
			actual, ok := byID[strings.ToLower(id)]
			if !ok {
				return fmt.Errorf("target_group_not_found: %s", id)
			}
			if actual != kind {
				return fmt.Errorf("target_group_type_mismatch: %s expected=%s actual=%s", id, kind, actual)
			}
		}
	}
	return nil
}

func matchDeviceToRebootTarget(d trusted.DeviceInfo, s rebootTargetSelector) bool {
	s = normalizeRebootTargetSelector(s)
	selected := selectorKinds(s)
	members := map[string]map[string]bool{
		"location": {}, "role": {}, "firmware": {}, "tag": {},
	}
	for _, g := range d.Groups {
		kind := strings.ToLower(strings.TrimSpace(g.Kind))
		id := strings.ToLower(strings.TrimSpace(g.ID))
		if _, ok := members[kind]; ok && id != "" {
			members[kind][id] = true
		}
	}
	for kind, ids := range selected {
		if len(ids) == 0 {
			continue
		}
		for _, id := range ids {
			if !members[kind][strings.ToLower(id)] {
				return false
			}
		}
	}
	return true
}

func filterDevicesByRebootTarget(devices []trusted.DeviceInfo, s rebootTargetSelector) []string {
	s = normalizeRebootTargetSelector(s)
	out := make([]string, 0, len(devices))
	for _, d := range devices {
		if strings.TrimSpace(d.MAC) == "" {
			continue
		}
		if s.empty() || matchDeviceToRebootTarget(d, s) {
			out = append(out, d.MAC)
		}
	}
	return out
}

func resolveRebootTargetMACs(s rebootTargetSelector) ([]string, error) {
	s = normalizeRebootTargetSelector(s)
	if s.empty() {
		return nil, errors.New("empty_target_selector")
	}
	catalog, err := groups.List(trusted.DB())
	if err != nil {
		return nil, err
	}
	if err := validateRebootTargetSelector(s, catalog); err != nil {
		return nil, err
	}
	devices, err := trusted.GetAll()
	if err != nil {
		return nil, err
	}
	return filterDevicesByRebootTarget(devices, s), nil
}

func reorderRequestedMACs(base, preferred []string) []string {
	available := map[string]string{}
	for _, mac := range base {
		key := strings.ToLower(strings.TrimSpace(mac))
		if key != "" {
			available[key] = mac
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(available))
	for _, mac := range preferred {
		key := strings.ToLower(strings.TrimSpace(mac))
		if key == "" || seen[key] {
			continue
		}
		if actual, ok := available[key]; ok {
			out = append(out, actual)
			seen[key] = true
		}
	}
	for _, mac := range base {
		key := strings.ToLower(strings.TrimSpace(mac))
		if key != "" && !seen[key] {
			out = append(out, mac)
			seen[key] = true
		}
	}
	return out
}
