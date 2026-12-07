package topology

import (
	"sort"
	"strings"
	"time"
)

type BranchObservation struct {
	MAC, Name, LocationID, State string
	ObservedAt                   time.Time
}

type BranchMember struct {
	MAC        string     `json:"mac"`
	Name       string     `json:"name,omitempty"`
	LocationID string     `json:"location_id,omitempty"`
	ParentMAC  string     `json:"parent_mac,omitempty"`
	State      string     `json:"state"`
	ObservedAt *time.Time `json:"observed_at,omitempty"`
}

type BranchOutage struct {
	Root          BranchMember   `json:"root"`
	Confirmed     []BranchMember `json:"confirmed"`
	Expected      []BranchMember `json:"expected"`
	Locations     []string       `json:"locations"`
	HasDownstream bool           `json:"-"`
}

// DiagnoseBranches groups fresh loss of reachability using explicit device
// dependencies. A fresh reachable descendant breaks propagation on that path.
// Missing, aging and probable observations may explain expected impact; they
// never prove a device is offline or prove a root. No location or coordinates
// are used to infer a parent.
func DiagnoseBranches(devices []BranchObservation, links []DeviceTopologyEdge, now time.Time, freshness time.Duration) ([]BranchOutage, error) {
	inventory := make(map[string]BranchObservation, len(devices))
	for _, d := range devices {
		d.MAC = canonicalDeviceMAC(d.MAC)
		if d.MAC != "" {
			inventory[d.MAC] = d
		}
	}
	adj, parent := map[string][]string{}, map[string]string{}
	for _, l := range links {
		up, down := canonicalDeviceMAC(l.Upstream), canonicalDeviceMAC(l.Downstream)
		if _, ok := inventory[up]; !ok {
			continue
		}
		if _, ok := inventory[down]; !ok {
			continue
		}
		if prev, exists := parent[down]; exists {
			if prev != up {
				return nil, ErrInvalidLink
			}
			continue
		}
		parent[down] = up
		adj[up] = append(adj[up], down)
	}
	roots := []string{}
	for mac := range inventory {
		if parent[mac] == "" {
			roots = append(roots, mac)
		}
	}
	sort.Strings(roots)
	out := []BranchOutage{}
	type step struct {
		mac    string
		outage int
	}
	stack := make([]step, 0, len(roots))
	for i := len(roots) - 1; i >= 0; i-- {
		stack = append(stack, step{roots[i], -1})
	}
	locations := []map[string]bool{}
	visited := 0
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		visited++
		d := inventory[cur.mac]
		fresh := !d.ObservedAt.IsZero() && !d.ObservedAt.After(now) && now.Sub(d.ObservedAt) <= freshness
		state := strings.ToLower(strings.TrimSpace(d.State))
		member := BranchMember{MAC: d.MAC, Name: d.Name, LocationID: d.LocationID, ParentMAC: parent[d.MAC], State: state}
		if !d.ObservedAt.IsZero() {
			at := d.ObservedAt
			member.ObservedAt = &at
		}
		if !fresh {
			member.State = "unknown"
			if !d.ObservedAt.IsZero() {
				member.State = "stale"
			}
		}
		switch {
		case fresh && (state == "online" || state == "online_warning" || state == "degraded"):
			cur.outage = -1
		case fresh && state == "offline":
			if cur.outage < 0 {
				cur.outage = len(out)
				out = append(out, BranchOutage{Root: member, Confirmed: []BranchMember{}, Expected: []BranchMember{}, Locations: []string{}, HasDownstream: len(adj[d.MAC]) > 0})
				locations = append(locations, map[string]bool{})
			}
			out[cur.outage].Confirmed = append(out[cur.outage].Confirmed, member)
		case cur.outage >= 0:
			if state == "" && member.State == "" {
				member.State = "unknown"
			}
			out[cur.outage].Expected = append(out[cur.outage].Expected, member)
		}
		if cur.outage >= 0 && member.LocationID != "" {
			locations[cur.outage][member.LocationID] = true
		}
		children := adj[d.MAC]
		sort.Strings(children)
		for i := len(children) - 1; i >= 0; i-- {
			stack = append(stack, step{children[i], cur.outage})
		}
	}
	if visited != len(inventory) {
		return nil, ErrInvalidLink
	}
	for i := range out {
		for id := range locations[i] {
			out[i].Locations = append(out[i].Locations, id)
		}
		sort.Strings(out[i].Locations)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Root.MAC < out[j].Root.MAC })
	return out, nil
}
