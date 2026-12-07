package topology

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type DeviceOrderMode string

const (
	OrderUpstreamDownstream DeviceOrderMode = "upstream_downstream"
	OrderDownstreamUpstream DeviceOrderMode = "downstream_upstream"
	OrderManual             DeviceOrderMode = "manual"
)

type DeviceExecutionStep struct {
	MAC       string   `json:"mac"`
	Depth     int      `json:"depth"`
	Position  int      `json:"position"`
	ParentMAC string   `json:"parent_mac,omitempty"`
	Ancestors []string `json:"ancestors,omitempty"`
}

type DeviceExecutionPlan struct {
	Mode  DeviceOrderMode       `json:"mode"`
	Steps []DeviceExecutionStep `json:"steps"`
}

type DeviceTopologyEdge struct {
	ID         string
	Upstream   string
	Downstream string
	Priority   int
}

func canonicalDeviceMAC(v string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(v, "-", ":")))
}

func loadDeviceEdges(db *sql.DB) ([]DeviceTopologyEdge, error) {
	if db == nil {
		return nil, errors.New("topology DB not initialized")
	}
	rows, err := db.Query(`SELECT id,upstream_device_mac,downstream_device_mac,priority FROM device_topology_links WHERE enabled=1 ORDER BY priority,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceTopologyEdge
	for rows.Next() {
		var e DeviceTopologyEdge
		if err := rows.Scan(&e.ID, &e.Upstream, &e.Downstream, &e.Priority); err != nil {
			return nil, err
		}
		e.Upstream = canonicalDeviceMAC(e.Upstream)
		e.Downstream = canonicalDeviceMAC(e.Downstream)
		if e.Upstream == "" || e.Downstream == "" || e.Upstream == e.Downstream {
			return nil, ErrInvalidLink
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// validateDeviceExecutionGraph deliberately reuses the native Topology validation
// rules instead of maintaining a second reboot-only validator. Device MACs are
// projected as synthetic topology node IDs; the same ValidateLinks implementation
// then enforces DAG/no-cycle and single-upstream invariants before an action plan
// can be produced. maxDepth=0 means the action layer does not invent a new depth
// limit; whatever topology the product accepted remains schedulable.
func validateDeviceExecutionGraph(edges []DeviceTopologyEdge) error {
	links := make([]TopologyLink, 0, len(edges))
	for _, e := range edges {
		up := canonicalDeviceMAC(e.Upstream)
		down := canonicalDeviceMAC(e.Downstream)
		if up == "" || down == "" || up == down {
			return ErrInvalidLink
		}
		upCopy, downCopy := up, down
		links = append(links, TopologyLink{
			ID:                  e.ID,
			FromLocationID:      up,
			ToLocationID:        down,
			UpstreamDeviceMAC:   &upCopy,
			DownstreamDeviceMAC: &downCopy,
			Priority:            e.Priority,
			Enabled:             true,
		})
	}
	return ValidateLinks(links, 0)
}

func validateManagedDeviceEndpoints(db *sql.DB, edges []DeviceTopologyEdge) error {
	needed := map[string]bool{}
	for _, e := range edges {
		needed[canonicalDeviceMAC(e.Upstream)] = true
		needed[canonicalDeviceMAC(e.Downstream)] = true
	}
	for mac := range needed {
		if mac == "" {
			continue
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, mac).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("stale_topology_reference:%s", mac)
		}
	}
	return nil
}

func PlanDeviceExecution(db *sql.DB, requested []string, mode DeviceOrderMode) (DeviceExecutionPlan, error) {
	edges, err := loadDeviceEdges(db)
	if err != nil {
		return DeviceExecutionPlan{}, err
	}
	if err := validateManagedDeviceEndpoints(db, edges); err != nil {
		return DeviceExecutionPlan{}, err
	}
	return PlanDeviceExecutionFromEdges(edges, requested, mode)
}

func PlanDeviceExecutionFromEdges(edges []DeviceTopologyEdge, requested []string, mode DeviceOrderMode) (DeviceExecutionPlan, error) {
	if mode == "" {
		mode = OrderDownstreamUpstream
	}
	if mode != OrderUpstreamDownstream && mode != OrderDownstreamUpstream && mode != OrderManual {
		return DeviceExecutionPlan{}, fmt.Errorf("invalid device order mode %q", mode)
	}

	seenReq := map[string]bool{}
	orderIndex := map[string]int{}
	selected := make([]string, 0, len(requested))
	for _, raw := range requested {
		m := canonicalDeviceMAC(raw)
		if m == "" || seenReq[m] {
			continue
		}
		seenReq[m] = true
		orderIndex[m] = len(selected)
		selected = append(selected, m)
	}
	if len(selected) == 0 {
		return DeviceExecutionPlan{}, errors.New("no devices")
	}

	if err := validateDeviceExecutionGraph(edges); err != nil {
		return DeviceExecutionPlan{}, err
	}

	// Build only the small read-only parent map needed to calculate action depth.
	// Graph correctness itself has already been decided by the native validator.
	parent := map[string]string{}
	for _, e := range edges {
		up, down := canonicalDeviceMAC(e.Upstream), canonicalDeviceMAC(e.Downstream)
		parent[down] = up
	}

	depthMemo := map[string]int{}
	var depth func(string) int
	depth = func(n string) int {
		if d, ok := depthMemo[n]; ok {
			return d
		}
		p := parent[n]
		if p == "" {
			depthMemo[n] = 0
			return 0
		}
		d := depth(p) + 1
		depthMemo[n] = d
		return d
	}

	steps := make([]DeviceExecutionStep, 0, len(selected))
	for _, m := range selected {
		anc := make([]string, 0, 8)
		for p := parent[m]; p != ""; p = parent[p] {
			anc = append(anc, p)
		}
		steps = append(steps, DeviceExecutionStep{MAC: m, Depth: depth(m), ParentMAC: parent[m], Ancestors: anc})
	}
	if mode != OrderManual {
		sort.SliceStable(steps, func(i, j int) bool {
			if steps[i].Depth == steps[j].Depth {
				return orderIndex[steps[i].MAC] < orderIndex[steps[j].MAC]
			}
			if mode == OrderUpstreamDownstream {
				return steps[i].Depth < steps[j].Depth
			}
			return steps[i].Depth > steps[j].Depth
		})
	}
	for i := range steps {
		steps[i].Position = i + 1
	}
	return DeviceExecutionPlan{Mode: mode, Steps: steps}, nil
}
