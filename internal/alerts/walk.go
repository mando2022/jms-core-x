package alerts

import "discoverypro/internal/topology"

// WalkLocations performs a pre-order traversal over a topology location tree.
func WalkLocations(nodes []topology.LocationNode, fn func(n topology.LocationNode)) {
	for _, n := range nodes {
		fn(n)
		if len(n.Children) > 0 {
			WalkLocations(n.Children, fn)
		}
	}
}
