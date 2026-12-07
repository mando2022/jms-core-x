package topology

import "sort"

// BuildLocationTree builds a forest of LocationNode from location groups and enabled links.
//
// locations: map[id] => (name,color)
func BuildLocationTree(locations map[string]struct{ Name, Color string }, links []TopologyLink) []LocationNode {
	// Enabled adjacency.
	adj := map[string][]string{}
	inDeg := map[string]int{}
	for id := range locations {
		inDeg[id] = 0
	}
	for _, l := range links {
		if !l.Enabled {
			continue
		}
		adj[l.FromLocationID] = append(adj[l.FromLocationID], l.ToLocationID)
		inDeg[l.ToLocationID]++
		// Ensure both exist
		if _, ok := inDeg[l.FromLocationID]; !ok {
			inDeg[l.FromLocationID] = 0
		}
	}
	for k := range adj {
		sort.Strings(adj[k])
	}

	// roots
	roots := make([]string, 0)
	for id := range inDeg {
		if inDeg[id] == 0 {
			roots = append(roots, id)
		}
	}
	sort.Strings(roots)

	var build func(id string, depth int, seen map[string]bool) LocationNode
	build = func(id string, depth int, seen map[string]bool) LocationNode {
		meta := locations[id]
		node := LocationNode{ID: id, Name: meta.Name, Color: meta.Color, Depth: depth}
		children := adj[id]
		for _, c := range children {
			if seen[c] {
				continue
			}
			seen2 := make(map[string]bool, len(seen)+1)
			for k, v := range seen {
				seen2[k] = v
			}
			seen2[c] = true
			node.Children = append(node.Children, build(c, depth+1, seen2))
		}
		return node
	}

	forest := make([]LocationNode, 0)
	for _, r := range roots {
		seen := map[string]bool{r: true}
		forest = append(forest, build(r, 0, seen))
	}
	return forest
}
