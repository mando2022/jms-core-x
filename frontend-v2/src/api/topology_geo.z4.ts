export type TopologyGeoLocation = {
  location_id: string;
  name: string;
  color: string;
  lat: number;
  lng: number;
  source: string;
  updated_at: string;
};

export type TopologyGeoDevice = {
  mac: string;
  name: string;
  ipv4: string;
  lat: number;
  lng: number;
  source: string;
  updated_at: string;
};

export type TopologyGeoList = {
  ok: boolean;
  provider: string;
  locations: TopologyGeoLocation[];
  devices: TopologyGeoDevice[];
};

export type TopologyGeoEntityType = "location" | "device";

export async function fetchTopologyGeo(): Promise<TopologyGeoList> {
  const res = await fetch("/api/topology/geo/list");
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to load topology geo metadata");
  return {
    ok: true,
    provider: String(json.provider || "openstreetmap"),
    locations: Array.isArray(json.locations) ? json.locations : [],
    devices: Array.isArray(json.devices) ? json.devices : [],
  };
}

export async function upsertTopologyGeoPoint(body: {
  entity_type: TopologyGeoEntityType;
  entity_id: string;
  lat: number;
  lng: number;
}): Promise<void> {
  const res = await fetch("/api/topology/geo/upsert", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to save geo point");
}

export async function deleteTopologyGeoPoint(body: {
  entity_type: TopologyGeoEntityType;
  entity_id: string;
}): Promise<void> {
  const res = await fetch("/api/topology/geo/delete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  if (!json?.ok) throw new Error(json?.error || "failed to clear geo point");
}
