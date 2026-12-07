import type { TopologyLink, LocationNode } from "../api/topology.z4";
import type { DashboardTechNode, DashboardTechEdge } from "../api/dashboard_technology.z4";

// Presentation normalization only. Never feed these edges into dependency or reboot execution.
export function presentationLocationLinks(links: TopologyLink[]): TopologyLink[] {
  const byPair = new Map<string, TopologyLink>();
  for (const link of links) {
    if (!link.enabled) continue;
    const key = `${link.from_location_id}\0${link.to_location_id}`;
    const old = byPair.get(key);
    const preferred = !old || (link.priority > 0 && (old.priority <= 0 || link.priority < old.priority)) ||
      (link.priority === old.priority && link.id < old.id);
    const winner = preferred ? link : old;
    const fallback = preferred ? old : link;
    byPair.set(key, { ...winner,
      upstream_device_mac: winner.upstream_device_mac || fallback?.upstream_device_mac || null,
      downstream_device_mac: winner.downstream_device_mac || fallback?.downstream_device_mac || null,
    });
  }
  return [...byPair.values()].sort((a, b) => a.from_location_id.localeCompare(b.from_location_id) || a.to_location_id.localeCompare(b.to_location_id));
}

// Visual site connectors for device links that cross Location boundaries. They
// never enter the persisted Location graph or its fault diagnosis.
export function deviceDerivedLocationLinks(
  links: TopologyLink[], nodes: DashboardTechNode[], edges: DashboardTechEdge[],
): TopologyLink[] {
  const result = presentationLocationLinks(links);
  const known = new Set(result.map(l => `${l.from_location_id}\0${l.to_location_id}`));
  const locations = new Map(nodes.map(n => [String(n.id).toLowerCase(), n.location_id || ""]));
  for (const edge of edges) {
    if (!edge.enabled) continue;
    const from = locations.get(String(edge.from).toLowerCase());
    const to = locations.get(String(edge.to).toLowerCase());
    if (!from || !to || from === to) continue;
    const pair = `${from}\0${to}`;
    if (known.has(pair)) continue;
    known.add(pair);
    result.push({ id: `device-visual:${from}:${to}`, from_location_id: from, to_location_id: to,
      upstream_device_mac: edge.from, downstream_device_mac: edge.to, priority: edge.priority,
      enabled: true, created_at: "", updated_at: "", derived_from_devices: true });
  }
  return result;
}

export function canvasGraphIdentity(nodes: DashboardTechNode[], edges: DashboardTechEdge[], tree: LocationNode[], links: TopologyLink[]): string {
  const locations: string[] = [];
  const walk = (items: LocationNode[], parent: string) => {
    for (const item of items) {
      locations.push(`${item.id}>${parent}`);
      walk(item.children || [], item.id);
    }
  };
  walk(tree, "");
  return [
    nodes.map(n => `${String(n.id).toLowerCase()}>${n.location_id || ""}`).sort().join("|"),
    edges.map(e => `${String(e.from).toLowerCase()}>${String(e.to).toLowerCase()}`).sort().join("|"),
    locations.sort().join("|"),
    presentationLocationLinks(links).map(l => `${l.from_location_id}>${l.to_location_id}`).join("|"),
  ].join("::");
}

export function preciseDeviceDistance(a?: { source: string; point: { lat: number; lng: number } }, b?: { source: string; point: { lat: number; lng: number } }): boolean {
  return Boolean(a && b && a.source === "device" && b.source === "device");
}

export function geoFitIdentity(locations: Array<{ id: string }>, devices: Array<{ node: { id: string } }>): string {
  return [...locations.map(x => `l:${x.id}`), ...devices.map(x => `d:${String(x.node.id).toLowerCase()}`)].sort().join("|");
}

export function effectiveDevicePoint(
  device: { node: { id: string; location_id?: string }; source: string; point: { lat: number; lng: number } } | undefined,
  temporary: Record<string, { lat: number; lng: number }>,
): { lat: number; lng: number } | null {
  if (!device) return null;
  return temporary[`device:${String(device.node.id).toLowerCase()}`] ||
    (device.source === "location" && device.node.location_id ? temporary[`location:${device.node.location_id.toLowerCase()}`] : null) ||
    device.point;
}

export type GeoScreenPoint = { x: number; y: number };

export function topologyGeoRoleCanEdit(authenticated: boolean, role: string): boolean {
  if (!authenticated) return false;
  const normalized = String(role || "").trim().toLowerCase();
  return normalized === "admin" || normalized === "operator";
}

export function colocatedDeviceOffsets(
  points: Array<{ id: string; point: { lat: number; lng: number } }>,
): Record<string, GeoScreenPoint> {
  const groups = new Map<string, Array<{ id: string; point: { lat: number; lng: number } }>>();
  for (const item of points) {
    const key = `${item.point.lat.toFixed(6)},${item.point.lng.toFixed(6)}`;
    groups.set(key, [...(groups.get(key) || []), item]);
  }
  const out: Record<string, GeoScreenPoint> = {};
  for (const group of groups.values()) {
    group.sort((a, b) => String(a.id).toLowerCase().localeCompare(String(b.id).toLowerCase()));
    if (group.length === 1) {
      out[String(group[0].id).toLowerCase()] = { x: 0, y: 0 };
      continue;
    }
    const radius = Math.min(66, 30 + group.length * 2.5);
    group.forEach((item, index) => {
      const angle = (index / group.length) * Math.PI * 2 - Math.PI / 2;
      out[String(item.id).toLowerCase()] = {
        x: Math.cos(angle) * radius,
        y: Math.sin(angle) * radius,
      };
    });
  }
  return out;
}

export function dragGrabOffset(pointer: GeoScreenPoint, markerCenter: GeoScreenPoint): GeoScreenPoint {
  return { x: pointer.x - markerCenter.x, y: pointer.y - markerCenter.y };
}

export function draggedMarkerCenter(pointer: GeoScreenPoint, grabOffset: GeoScreenPoint): GeoScreenPoint {
  return { x: pointer.x - grabOffset.x, y: pointer.y - grabOffset.y };
}
