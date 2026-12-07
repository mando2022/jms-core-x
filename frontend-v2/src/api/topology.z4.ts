// frontend-v2/src/api/topology.z4.ts

export type LocationCounts = {
  total: number;
  online: number;
  offline: number;
};

export type LocationNode = {
  id: string;
  name: string;
  color: string;
  depth: number;
  children: LocationNode[];
  status?: "ONLINE" | "OFFLINE" | "UNREACHABLE_UPSTREAM" | "UNKNOWN";
  cause?: "LOCAL_DOWN" | "ANCESTOR_DOWN" | "UPSTREAM_DEVICE_DOWN" | "NONE" | "UNKNOWN";
  // Sprint: explainability
  local_status?: string;
  uplink_status?: string;
  effective_status?: string;
  cause_device_id?: string;
  counts?: LocationCounts;
  impact_devices?: number;
  impact_locations?: number;
  confidence?: number;
};

export type TopologyLocationDevice = {
  mac: string;
  ipv4: string;
  name: string;
  dtype: string;
  state?: string;
  confidence?: number;
  avg_latency_ms?: number;
  loss_rate?: number;
  updated_at?: string;
  data_age_sec?: number;
  monitoring_evidence?: string[];
  flap_transitions?: number;
};

export type TopologyTraceStep = {
  location_id: string;
  name: string;
  status?: string;
  cause?: string;
  effective_status?: string;
  local_status?: string;
  uplink_status?: string;
  via_link_id?: string;
  via_upstream_device_mac?: string;
  via_priority?: number;
  upstream_device_state?: string;
  upstream_device_confidence?: number;
  monitoring_evidence?: string[];
};

export type TopologyLink = {
  id: string;
  from_location_id: string;
  to_location_id: string;
  upstream_device_mac?: string | null;
  downstream_device_mac?: string | null;
  priority: number;
  enabled: boolean;
  created_at: string;
  updated_at: string;
  derived_from_devices?: boolean;
};

export type DeviceTopologyMember = { mac: string; name: string; ipv4: string; location_id: string };
export type DeviceTopologyEdge = { id: string; upstream_mac: string; downstream_mac: string; priority: number; enabled: boolean };

export async function fetchDeviceTopologyLinks(): Promise<{ devices: DeviceTopologyMember[]; links: DeviceTopologyEdge[] }> {
  const res = await fetch("/api/topology/devices/links");
  if (!res.ok) throw new Error(await res.text());
  const data = await res.json();
  if (!data?.ok) throw new Error(data?.error || "failed to load device links");
  return { devices: data.devices || [], links: data.links || [] };
}

export async function setDeviceTopologyParent(child_mac: string, parent_mac: string): Promise<void> {
  const res = await fetch("/api/topology/devices/parent", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ child_mac, parent_mac }),
  });
  if (!res.ok) throw new Error(await res.text());
  const data = await res.json();
  if (!data?.ok) throw new Error(data?.error || "failed to save device parent");
}

export async function fetchTopologyTree(): Promise<LocationNode[]> {
  const res = await fetch("/api/topology/locations/tree");
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load topology tree");
  return Array.isArray(json.tree) ? (json.tree as LocationNode[]) : [];
}

export async function fetchTopologyLinks(): Promise<TopologyLink[]> {
  const res = await fetch("/api/topology/links/list");
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load topology links");
  return Array.isArray(json.links) ? (json.links as TopologyLink[]) : [];
}

export type TopologyLinkUpsert = {
  id?: string;
  from_location_id: string;
  to_location_id: string;
  priority: number;
  enabled: boolean;
  upstream_device_mac?: string;
  downstream_device_mac?: string;
};

export async function addTopologyLink(body: TopologyLinkUpsert): Promise<TopologyLink> {
  const res = await fetch("/api/topology/links/add", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to add topology link");
  return json.link as TopologyLink;
}

export async function updateTopologyLink(body: TopologyLinkUpsert): Promise<TopologyLink> {
  const res = await fetch("/api/topology/links/update", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to update topology link");
  return json.link as TopologyLink;
}

export async function deleteTopologyLink(id: string): Promise<void> {
  const res = await fetch("/api/topology/links/delete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id }),
  });
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to delete topology link");
}

export async function fetchTopologyLocationDevices(locationId: string): Promise<TopologyLocationDevice[]> {
  const res = await fetch(`/api/topology/locations/devices?location_id=${encodeURIComponent(locationId)}`);
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load topology location devices");
  return Array.isArray(json.devices) ? (json.devices as TopologyLocationDevice[]) : [];
}

export async function fetchTopologyLocationTrace(locationId: string): Promise<TopologyTraceStep[]> {
  const res = await fetch(`/api/topology/locations/trace?location_id=${encodeURIComponent(locationId)}`);
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load topology trace");
  return Array.isArray(json.trace) ? (json.trace as TopologyTraceStep[]) : [];
}

export type TopologyLocationTimelinePoint = {
  at: string;
  bucket_sec: number;
  total: number;
  online: number;
  online_warning: number;
  degraded: number;
  likely_offline: number;
  offline: number;
  avg_latency_ms: number;
  avg_loss_rate: number;
  state: string;
  // Uplink overlay (additive)
  local_state?: string;
  uplink_state?: string;
  effective_state?: string;
  cause?: string;
  cause_device_id?: string;
  upstream_location_id?: string;
  upstream_device_mac?: string;
  impact_source?: string;
};

export async function fetchTopologyLocationTimeline(locationId: string, hours = 24, bucketSec = 300): Promise<TopologyLocationTimelinePoint[]> {
  const res = await fetch(
    `/api/topology/locations/timeline?location_id=${encodeURIComponent(locationId)}&hours=${encodeURIComponent(
      String(hours)
    )}&bucket_sec=${encodeURIComponent(String(bucketSec))}`
  );
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load location timeline");
  return Array.isArray(json.timeline) ? (json.timeline as TopologyLocationTimelinePoint[]) : [];
}

export type LocationTraceHop = {
  locationId: string;
  locationName: string;
  depth: number;
  status?: string;
  cause?: string;

  // optional upstream device info connecting to parent
  upstreamDeviceMAC?: string | null;
  upstreamDeviceName?: string | null;
  upstreamDeviceState?: string | null;
  upstreamDeviceConfidence?: number | null;
};

// NOTE: TopologyPage already exports fetchTopologyLocationTrace() that returns TopologyTraceStep[].
// This helper is for lightweight UI panels that want a simplified hop list.
export async function fetchTopologyLocationTraceHops(locationId: string): Promise<LocationTraceHop[]> {
  const qs = new URLSearchParams({ location_id: locationId });
  const res = await fetch(`/api/topology/locations/trace?${qs.toString()}`);
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load location trace");
  return Array.isArray(json.trace) ? (json.trace as LocationTraceHop[]) : [];
}
