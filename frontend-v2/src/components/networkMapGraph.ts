export type LinkForTraversal = { from: string; to: string; enabled: boolean };

// The disabled-link toggle is for inspection only. Operational impact always
// follows active links and counts each managed device once.
export function deviceBranch(startId: string, edges: LinkForTraversal[]) {
  const start = startId.trim().toLowerCase();
  const outgoing = new Map<string, Set<string>>();
  const incoming = new Map<string, Set<string>>();
  for (const edge of edges) {
    if (!edge.enabled) continue;
    const from = edge.from.trim().toLowerCase();
    const to = edge.to.trim().toLowerCase();
    if (!from || !to || from === to) continue;
    if (!outgoing.has(from)) outgoing.set(from, new Set());
    if (!incoming.has(to)) incoming.set(to, new Set());
    outgoing.get(from)!.add(to);
    incoming.get(to)!.add(from);
  }
  function walk(graph: Map<string, Set<string>>) {
    const seen = new Set<string>([start]);
    const found = new Set<string>();
    const queue = [start];
    while (queue.length) {
      const node = queue.shift()!;
      for (const next of graph.get(node) || []) {
        if (seen.has(next)) continue;
        seen.add(next);
        found.add(next);
        queue.push(next);
      }
    }
    return found;
  }
  return { descendants: walk(outgoing), ancestors: walk(incoming), parents: [...(incoming.get(start) || [])] };
}
