package topology

import (
	"sort"
	"strings"
)

// ValidateLinks enforces:
// 1) no cycles
// 2) maximum depth (levels) does not exceed maxDepth
//
// Depth is computed on the enabled subgraph using location-to-location edges.
// Roots are locations that have no incoming enabled edge.
func ValidateLinks(links []TopologyLink, maxDepth int) error {
	// Consider enabled edges only for structure.
	enabled := make([]TopologyLink, 0, len(links))
	for _, l := range links {
		if l.Enabled {
			enabled = append(enabled, l)
		}
	}

	// Enforce "single upstream per downstream device" when device MACs are used.
	// This keeps the topology editable from either direction without ambiguity.
	downSeen := map[string]bool{}
	for _, l := range enabled {
		if l.DownstreamDeviceMAC == nil {
			continue
		}
		dm := strings.TrimSpace(*l.DownstreamDeviceMAC)
		if dm == "" {
			continue
		}
		key := strings.ToLower(dm)
		if downSeen[key] {
			return ErrDeviceUpstreamConflict
		}
		downSeen[key] = true
	}

	// Build adjacency and incoming counts.
	adj := map[string][]string{}
	inDeg := map[string]int{}
	nodes := map[string]bool{}
	for _, l := range enabled {
		nodes[l.FromLocationID] = true
		nodes[l.ToLocationID] = true
		adj[l.FromLocationID] = append(adj[l.FromLocationID], l.ToLocationID)
		inDeg[l.ToLocationID]++
		if _, ok := inDeg[l.FromLocationID]; !ok {
			inDeg[l.FromLocationID] += 0
		}
	}

	// Sort adjacency for deterministic validation.
	for k := range adj {
		sort.Strings(adj[k])
	}

	// Kahn's algorithm for cycle detection and depth assignment.
	type qItem struct {
		id    string
		depth int
	}

	// Initialize roots (no incoming edge). If graph has isolated nodes (no edges),
	// they are implicitly roots with depth 0 (no constraints violated).
	queue := make([]qItem, 0)
	depth := map[string]int{}
	for id := range nodes {
		if inDeg[id] == 0 {
			depth[id] = 0
			queue = append(queue, qItem{id: id, depth: 0})
		}
	}

	processed := 0
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		processed++

		if maxDepth > 0 && it.depth > maxDepth {
			return ErrMaxDepthExceeded
		}

		for _, child := range adj[it.id] {
			// update child depth (min depth). Depth is level count from a root.
			cand := it.depth + 1
			if d, ok := depth[child]; !ok || cand < d {
				depth[child] = cand
			}
			inDeg[child]--
			if inDeg[child] == 0 {
				queue = append(queue, qItem{id: child, depth: depth[child]})
			}
		}
	}

	// If not all nodes processed, there is a cycle.
	if processed != len(nodes) {
		return ErrCycleNotAllowed
	}

	// Final depth check for any nodes not reached as roots (should not happen in DAG)
	// but keep it safe.
	if maxDepth > 0 {
		for _, d := range depth {
			if d > maxDepth {
				return ErrMaxDepthExceeded
			}
		}
	}
	return nil
}
