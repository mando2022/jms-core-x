import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import type { DashboardTechnology } from "../api/dashboard_technology.z4";
import {
  fetchTopologyLinks,
  fetchTopologyTree,
  type LocationNode,
  type TopologyLink,
} from "../api/topology.z4";
import {
  deleteTopologyGeoPoint,
  fetchTopologyGeo,
  upsertTopologyGeoPoint,
  type TopologyGeoDevice,
  type TopologyGeoLocation,
} from "../api/topology_geo.z4";
import { NetworkTopologyCanvas } from "./NetworkTopologyCanvas";
import {
  GeoNetworkMap,
  type ResolvedDeviceGeo,
  type ResolvedLocationGeo,
} from "./GeoNetworkMap";
import { formatDistance, haversineMeters, type GeoPoint } from "./networkMapGeoMath";
import { deviceDerivedLocationLinks, preciseDeviceDistance, topologyGeoRoleCanEdit } from "./networkMapPresentation";
import { useToast } from "./ui";
import { deviceBranch } from "./networkMapGraph";

type Selection = { type: "device" | "location"; id: string } | null;
type ViewMode = "canvas" | "geo";

type FlatLocation = LocationNode & { parentId?: string };

function normalizeMac(v: string) {
  return String(v || "").trim().toLowerCase();
}

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function flattenLocations(tree: LocationNode[]): FlatLocation[] {
  const out: FlatLocation[] = [];
  const walk = (nodes: LocationNode[], parentId?: string) => {
    for (const n of nodes) {
      out.push({ ...n, parentId });
      if (n.children?.length) walk(n.children, n.id);
    }
  };
  walk(tree);
  return out;
}

function geoPoint(lat: number, lng: number): GeoPoint | null {
  if (!Number.isFinite(lat) || !Number.isFinite(lng)) return null;
  if (lat < -85.05112878 || lat > 85.05112878 || lng < -180 || lng > 180) return null;
  return { lat, lng };
}

function statusColor(status?: string) {
  const s = String(status || "unknown").toLowerCase();
  if (s === "offline" || s === "likely_offline") return "#ef4444";
  if (s === "unreachable_upstream") return "#8b5cf6";
  if (s === "degraded") return "#f97316";
  if (s === "unstable" || s === "flapping" || s === "online_warning") return "#eab308";
  if (s === "online") return "#22c55e";
  return "#64748b";
}

function pill(text: string, color: string) {
  return (
    <span style={{ display: "inline-flex", alignItems: "center", gap: 6, border: `1px solid ${color}66`, color, background: `${color}14`, borderRadius: 999, padding: "4px 8px", fontSize: 10, fontWeight: 900 }}>
      <span style={{ width: 7, height: 7, borderRadius: 999, background: color }} /> {text}
    </span>
  );
}

export function NetworkMapWorkspace({ graph, initialMAC, initialLocation, initialView }: {
  graph: DashboardTechnology; initialMAC?: string; initialLocation?: string; initialView?: ViewMode;
}) {
  const nav = useNavigate();
  const toast = useToast();
  const [view, setView] = useState<ViewMode>(() => {
    if (initialView) return initialView;
    try {
      return localStorage.getItem("corex.network_map.view.v2") === "geo" ? "geo" : "canvas";
    } catch {
      return "canvas";
    }
  });
  const [tree, setTree] = useState<LocationNode[]>([]);
  const [topologyLinks, setTopologyLinks] = useState<TopologyLink[]>([]);
  const [geoLocations, setGeoLocations] = useState<TopologyGeoLocation[]>([]);
  const [geoDevices, setGeoDevices] = useState<TopologyGeoDevice[]>([]);
  const [selection, setSelection] = useState<Selection>(() =>
    initialMAC ? { type: "device", id: normalizeMac(initialMAC) } :
    initialLocation ? { type: "location", id: initialLocation } : null);
  const [placement, setPlacement] = useState<{ type: "device" | "location"; id: string; label: string } | null>(null);
  const [search, setSearch] = useState("");
  const [latInput, setLatInput] = useState("");
  const [lngInput, setLngInput] = useState("");
  const [busy, setBusy] = useState(false);
  const [canEdit, setCanEdit] = useState(false);
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");

  useEffect(() => {
    let alive = true;
    fetch("/api/auth/me").then(r => r.ok ? r.json() : null).then(m => {
      if (alive) setCanEdit(topologyGeoRoleCanEdit(Boolean(m?.authenticated), String(m?.role || "")));
    }).catch(() => { if (alive) setCanEdit(false); });
    return () => { alive = false; };
  }, []);

  useEffect(() => {
    try {
      localStorage.setItem("corex.network_map.view.v2", view);
    } catch {
      // Non-fatal: private mode / blocked storage.
    }
  }, [view]);

  const refreshMeta = async () => {
    setErr("");
    try {
      const [t, links, geo] = await Promise.all([fetchTopologyTree(), fetchTopologyLinks(), fetchTopologyGeo()]);
      setTree(t);
      setTopologyLinks(links);
      setGeoLocations(geo.locations || []);
      setGeoDevices(geo.devices || []);
    } catch (e: unknown) {
      setErr(errorMessage(e));
    }
  };

  useEffect(() => {
    refreshMeta();
  }, [graph.last_updated]);

  const locations = useMemo(() => flattenLocations(tree), [tree]);
  const displayLinks = useMemo(() => deviceDerivedLocationLinks(topologyLinks, graph.nodes, graph.edges), [topologyLinks, graph.nodes, graph.edges]);
  const locationById = useMemo(() => new Map(locations.map((x) => [x.id, x])), [locations]);
  const nodeByMac = useMemo(() => new Map(graph.nodes.map((x) => [normalizeMac(x.id), x])), [graph.nodes]);
  const geoLocationById = useMemo(() => new Map(geoLocations.map((x) => [x.location_id, x])), [geoLocations]);
  const geoDeviceByMac = useMemo(() => new Map(geoDevices.map((x) => [normalizeMac(x.mac), x])), [geoDevices]);

  const resolvedLocations = useMemo<ResolvedLocationGeo[]>(() => {
    const out: ResolvedLocationGeo[] = [];
    for (const loc of locations) {
      const g = geoLocationById.get(loc.id);
      const p = g ? geoPoint(g.lat, g.lng) : null;
      if (!p) continue;
      out.push({ id: loc.id, name: loc.name, color: loc.color, status: loc.effective_status || loc.status, counts: loc.counts, point: p });
    }
    return out;
  }, [locations, geoLocationById]);

  const resolvedDevices = useMemo<ResolvedDeviceGeo[]>(() => {
    const out: ResolvedDeviceGeo[] = [];
    for (const node of graph.nodes) {
      const direct = geoDeviceByMac.get(normalizeMac(node.id));
      if (direct) {
        const p = geoPoint(direct.lat, direct.lng);
        if (p) out.push({ node, point: p, source: "device" });
        continue;
      }
      if (node.location_id) {
        const loc = geoLocationById.get(node.location_id);
        if (loc) {
          const p = geoPoint(loc.lat, loc.lng);
          if (p) out.push({ node, point: p, source: "location" });
        }
      }
    }
    return out;
  }, [graph.nodes, geoDeviceByMac, geoLocationById]);

  const resolvedDeviceByMac = useMemo(() => new Map(resolvedDevices.map((x) => [normalizeMac(x.node.id), x])), [resolvedDevices]);
  const resolvedLocationById = useMemo(() => new Map(resolvedLocations.map((x) => [x.id, x])), [resolvedLocations]);

  const graphStats = useMemo(() => {
    const offline = graph.nodes.filter((n) => String(n.status || n.state || "").toLowerCase() === "offline").length;
    const cut = graph.nodes.filter((n) => Boolean(n.cut)).length;
    let measuredLinks = 0;
    for (const e of graph.edges) {
      if (!e.enabled) continue;
      if (preciseDeviceDistance(resolvedDeviceByMac.get(normalizeMac(e.from)), resolvedDeviceByMac.get(normalizeMac(e.to)))) measuredLinks++;
    }
    for (const e of displayLinks) {
      if (e.enabled && resolvedLocationById.has(e.from_location_id) && resolvedLocationById.has(e.to_location_id)) measuredLinks++;
    }
    return { offline, cut, measuredLinks };
  }, [graph.nodes, graph.edges, displayLinks, resolvedDeviceByMac, resolvedLocationById]);

  const searchResults = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return [];
    const out: Array<{ type: "device" | "location"; id: string; title: string; sub: string }> = [];
    for (const n of graph.nodes) {
      const hay = [n.name, n.id, n.ip, n.role_name, n.location_name].join(" ").toLowerCase();
      if (hay.includes(q)) out.push({ type: "device", id: n.id, title: n.name || n.id, sub: `${n.ip || ""} · ${n.location_name || "No location"}` });
    }
    for (const l of locations) {
      const hay = `${l.name} ${l.id}`.toLowerCase();
      if (hay.includes(q)) out.push({ type: "location", id: l.id, title: l.name, sub: `Location · ${l.counts?.online || 0}/${l.counts?.total || 0} online` });
    }
    return out.slice(0, 10);
  }, [search, graph.nodes, locations]);

  const selectedNode = selection?.type === "device" ? nodeByMac.get(normalizeMac(selection.id)) || null : null;
  const selectedLocation = selection?.type === "location" ? locationById.get(selection.id) || null : null;
  const selectedEffectiveGeo = useMemo(() => {
    if (selectedNode) {
      const d = resolvedDeviceByMac.get(normalizeMac(selectedNode.id));
      return d ? { point: d.point, source: d.source } : null;
    }
    if (selectedLocation) {
      const l = resolvedLocationById.get(selectedLocation.id);
      return l ? { point: l.point, source: "location" as const } : null;
    }
    return null;
  }, [selectedNode, selectedLocation, resolvedDeviceByMac, resolvedLocationById]);

  useEffect(() => {
    if (!selection) {
      setLatInput("");
      setLngInput("");
      return;
    }
    if (selection.type === "device") {
      const direct = geoDeviceByMac.get(normalizeMac(selection.id));
      const effective = resolvedDeviceByMac.get(normalizeMac(selection.id));
      const p = direct ? { lat: direct.lat, lng: direct.lng } : effective?.point;
      setLatInput(p ? String(p.lat) : "");
      setLngInput(p ? String(p.lng) : "");
      return;
    }
    const g = geoLocationById.get(selection.id);
    setLatInput(g ? String(g.lat) : "");
    setLngInput(g ? String(g.lng) : "");
  }, [selection, geoDeviceByMac, geoLocationById, resolvedDeviceByMac]);

  const branchStats = useMemo(() => {
    if (!selectedNode) return null;
    const start = normalizeMac(selectedNode.id);
    const { descendants, ancestors, parents } = deviceBranch(start, graph.edges);
    let offlineBelow = 0;
    for (const mac of descendants) {
      const n = nodeByMac.get(mac);
      if (String(n?.status || n?.state || "").toLowerCase() === "offline") offlineBelow++;
    }
    const parent = parents[0] || "";
    let parentDistance: number | null = null;
    if (parent) {
      const a = resolvedDeviceByMac.get(parent);
      const b = resolvedDeviceByMac.get(start);
      if (preciseDeviceDistance(a, b)) parentDistance = haversineMeters(a!.point, b!.point);
    }
    return { descendants: descendants.size, ancestors: ancestors.size, offlineBelow, parentDistance };
  }, [selectedNode, graph.edges, nodeByMac, resolvedDeviceByMac]);

  const selectedLocationParentDistance = useMemo(() => {
    if (!selectedLocation) return null;
    const parentLink = displayLinks.filter((x) => x.to_location_id === selectedLocation.id).sort((a, b) => a.priority - b.priority)[0];
    if (!parentLink) return null;
    const a = resolvedLocationById.get(parentLink.from_location_id);
    const b = resolvedLocationById.get(parentLink.to_location_id);
    return a && b ? haversineMeters(a.point, b.point) : null;
  }, [selectedLocation, displayLinks, resolvedLocationById]);

  function applySavedGeoPoint(type: "device" | "location", id: string, lat: number, lng: number) {
    const updatedAt = new Date().toISOString();
    if (type === "device") {
      const node = nodeByMac.get(normalizeMac(id));
      setGeoDevices((current) => {
        const next = current.filter((item) => normalizeMac(item.mac) !== normalizeMac(id));
        return [...next, {
          mac: node?.id || id,
          name: node?.name || "",
          ipv4: node?.ip || "",
          lat,
          lng,
          source: "manual",
          updated_at: updatedAt,
        }];
      });
      return;
    }
    const location = locationById.get(id);
    setGeoLocations((current) => {
      const next = current.filter((item) => item.location_id !== id);
      return [...next, {
        location_id: id,
        name: location?.name || id,
        color: location?.color || "#1e90ff",
        lat,
        lng,
        source: "manual",
        updated_at: updatedAt,
      }];
    });
  }

  async function savePoint(type: "device" | "location", id: string, lat: number, lng: number): Promise<boolean> {
    if (!canEdit || !geoPoint(lat, lng)) {
      const message = "Geo editing is unavailable or coordinates are outside Web Mercator bounds.";
      setErr(message);
      toast.error(message, "Geo pin not saved");
      return false;
    }
    setBusy(true); setErr(""); setMsg("");
    try {
      await upsertTopologyGeoPoint({ entity_type: type, entity_id: id, lat, lng });
      // Commit local presentation only after persistence succeeds. If the API
      // rejects the write, the old persisted state remains untouched and the
      // Geo component can drop its temporary drag point to roll back visually.
      applySavedGeoPoint(type, id, lat, lng);
      await refreshMeta();
      const message = `Saved ${type} coordinates.`;
      setMsg(message);
      toast.success(message, "Geo pin saved");
      setPlacement(null);
      return true;
    } catch (e: unknown) {
      const message = errorMessage(e);
      setErr(message);
      toast.error(message, "Geo pin save failed");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function clearPoint(type: "device" | "location", id: string) {
    if (!canEdit) return;
    setBusy(true); setErr(""); setMsg("");
    try {
      await deleteTopologyGeoPoint({ entity_type: type, entity_id: id });
      await refreshMeta();
      const message = type === "device" ? "Device override cleared; it will inherit the Location pin when available." : "Location coordinates cleared.";
      setMsg(message);
      toast.success(message, "Geo pin updated");
      setPlacement(null);
    } catch (e: unknown) {
      const message = errorMessage(e);
      setErr(message);
      toast.error(message, "Geo pin update failed");
    } finally {
      setBusy(false);
    }
  }

  function startPlacement(type: "device" | "location", id: string, label: string) {
    if (!canEdit) return;
    setView("geo");
    setPlacement({ type, id, label });
    setMsg("");
    setErr("");
  }

  const btn = (active = false): React.CSSProperties => ({
    border: `1px solid ${active ? "#38bdf8" : "#334155"}`,
    background: active ? "rgba(3,105,161,.26)" : "#0b1220",
    color: active ? "#e0f2fe" : "#cbd5e1",
    borderRadius: 10,
    padding: "8px 11px",
    cursor: "pointer",
    fontWeight: 900,
    fontSize: 12,
  });

  return (
    <div style={{ display: "grid", gap: 12 }}>
      <div style={{ display: "flex", gap: 10, alignItems: "center", flexWrap: "wrap", justifyContent: "space-between" }}>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
          <button style={btn(view === "canvas")} onClick={() => { setView("canvas"); setPlacement(null); }}>Network Canvas</button>
          <button style={btn(view === "geo")} onClick={() => setView("geo")}>Geo Map</button>
          <span style={{ color: "#64748b", fontSize: 11 }}>Drag devices/sites • pan/zoom • two views • no paid map API</span>
        </div>
        <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
          {pill(`${graph.nodes.length} devices`, "#38bdf8")}
          {pill(`${graphStats.offline} offline`, graphStats.offline ? "#ef4444" : "#22c55e")}
          {pill(`${resolvedLocations.length}/${locations.length} sites mapped`, resolvedLocations.length === locations.length && locations.length ? "#22c55e" : "#f59e0b")}
          {pill(`${graphStats.measuredLinks} measured links`, "#a78bfa")}
          {displayLinks.some(l => l.derived_from_devices) && <span style={{ color: "#94a3b8", fontSize: 10 }}>Pale site lines from device links are visual only; site fault diagnosis uses explicit Location links.</span>}
        </div>
      </div>

      <div style={{ position: "relative" }}>
        <input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="Find device, IP, MAC, role or location…"
          style={{ width: "min(520px, 100%)", padding: "10px 12px", borderRadius: 11, border: "1px solid #334155", background: "#020617", color: "#e2e8f0", outline: "none" }}
        />
        {searchResults.length ? (
          <div style={{ position: "absolute", left: 0, top: 44, width: "min(520px, 100%)", zIndex: 40, border: "1px solid #334155", borderRadius: 12, background: "rgba(2,6,23,.98)", boxShadow: "0 18px 45px rgba(0,0,0,.45)", overflow: "hidden" }}>
            {searchResults.map((r) => (
              <button key={`${r.type}:${r.id}`} onClick={() => { setSelection({ type: r.type, id: r.id }); setSearch(""); }} style={{ width: "100%", textAlign: "left", padding: "9px 11px", border: 0, borderBottom: "1px solid #1e293b", background: "transparent", color: "#e2e8f0", cursor: "pointer" }}>
                <div style={{ fontWeight: 900, fontSize: 12 }}>{r.title}</div>
                <div style={{ color: "#94a3b8", fontSize: 10, marginTop: 2 }}>{r.sub}</div>
              </button>
            ))}
          </div>
        ) : null}
      </div>

      {err ? <div style={{ color: "#fecaca", background: "rgba(127,29,29,.25)", border: "1px solid #7f1d1d", borderRadius: 10, padding: "8px 10px", fontSize: 11 }}>{err}</div> : null}
      {msg ? <div style={{ color: "#bbf7d0", background: "rgba(20,83,45,.22)", border: "1px solid #166534", borderRadius: 10, padding: "8px 10px", fontSize: 11 }}>{msg}</div> : null}

      <div className="cxNetworkMapWorkspaceGrid" style={{ display: "grid", gap: 12, alignItems: "start" }}>
        <div style={{ minWidth: 0 }}>
          {view === "canvas" ? (
            <NetworkTopologyCanvas
              nodes={graph.nodes}
              edges={graph.edges}
              locationTree={tree}
              topologyLinks={displayLinks}
              selectedDeviceId={selection?.type === "device" ? selection.id : null}
              selectedLocationId={selection?.type === "location" ? selection.id : null}
              onSelectDevice={(id) => setSelection({ type: "device", id })}
              onSelectLocation={(id) => setSelection({ type: "location", id })}
              onOpenDevice={(id) => nav(`/trusted?q=${encodeURIComponent(id)}`)}
              directDevicePoints={Object.fromEntries(resolvedDevices.filter(d => d.source === "device").map((d) => [normalizeMac(d.node.id), d.point]))}
              locationPoints={Object.fromEntries(resolvedLocations.map((l) => [l.id, l.point]))}
            />
          ) : (
            <GeoNetworkMap
              edges={graph.edges}
              locationTree={tree}
              topologyLinks={displayLinks}
              canEdit={canEdit}
              devices={resolvedDevices}
              locations={resolvedLocations}
              selected={selection}
              onSelect={setSelection}
              onOpenDevice={(id) => nav(`/trusted?q=${encodeURIComponent(id)}`)}
              placementMode={canEdit ? placement : null}
              onPlace={(lat, lng) => placement && savePoint(placement.type, placement.id, lat, lng)}
              onMovePoint={(type, id, lat, lng) => savePoint(type, id, lat, lng)}
            />
          )}
        </div>

        <div style={{ border: "1px solid #1e293b", borderRadius: 14, background: "#07101f", padding: 13, position: "sticky", top: 12 }}>
          {!selection ? (
            <div>
              <div style={{ fontWeight: 900, color: "#f8fafc", fontSize: 14 }}>Map Inspector</div>
              <div style={{ color: "#94a3b8", fontSize: 11, lineHeight: 1.65, marginTop: 8 }}>
                Select a device or Location. Canvas: drag devices or whole sites, collapse branches, and inspect fault paths. Geo: drag pins, follow live status, and measure real-world links.
              </div>
              <div style={{ marginTop: 12, display: "grid", gap: 7 }}>
                <div style={{ color: "#cbd5e1", fontSize: 11 }}><b>{locations.length - resolvedLocations.length}</b> Locations still need a pin.</div>
                <div style={{ color: "#cbd5e1", fontSize: 11 }}><b>{geoDevices.length}</b> devices have precise overrides.</div>
                <div style={{ color: "#94a3b8", fontSize: 10 }}>Recommended: pin each Location first. Devices automatically inherit the site position. Use device override only for towers/radios where exact distance matters.</div>
              </div>
            </div>
          ) : selectedNode ? (
            <div>
              <div style={{ display: "flex", justifyContent: "space-between", gap: 8 }}>
                <div>
                  <div style={{ color: "#f8fafc", fontWeight: 900, fontSize: 14 }}>{selectedNode.name || selectedNode.id}</div>
                  <div style={{ color: "#94a3b8", fontSize: 10, marginTop: 3 }}>{selectedNode.ip || "No IP"} · {selectedNode.id}</div>
                </div>
                {pill(String(selectedNode.status || selectedNode.state || "unknown").toUpperCase(), statusColor(selectedNode.status || selectedNode.state))}
              </div>
              <div style={{ display: "grid", gap: 7, marginTop: 12, fontSize: 11 }}>
                <div><span style={{ color: "#64748b" }}>Role:</span> <span style={{ color: "#cbd5e1" }}>{selectedNode.role_name || selectedNode.role_id || "—"}</span></div>
                <div><span style={{ color: "#64748b" }}>Location:</span> <span style={{ color: "#cbd5e1" }}>{selectedNode.location_name || "—"}</span></div>
                <div><span style={{ color: "#64748b" }}>Firmware:</span> <span style={{ color: "#cbd5e1" }}>{selectedNode.firmware || "—"}</span></div>
                <div><span style={{ color: "#64748b" }}>Downstream impact:</span> <span style={{ color: "#cbd5e1" }}>{branchStats?.descendants || 0} devices</span></div>
                <div><span style={{ color: "#64748b" }}>Offline below:</span> <span style={{ color: branchStats?.offlineBelow ? "#fca5a5" : "#cbd5e1" }}>{branchStats?.offlineBelow || 0}</span></div>
                <div><span style={{ color: "#64748b" }}>Precise distance from upstream:</span> <span style={{ color: "#cbd5e1" }}>{branchStats?.parentDistance != null ? formatDistance(branchStats.parentDistance) : "Requires two direct device pins"}</span></div>
                <div><span style={{ color: "#64748b" }}>Geo source:</span> <span style={{ color: "#cbd5e1" }}>{selectedEffectiveGeo ? (selectedEffectiveGeo.source === "device" ? "Precise device pin" : "Inherited from Location") : "Not mapped"}</span></div>
              </div>
              {canEdit ? <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 7, marginTop: 12 }}>
                <input value={latInput} onChange={(e) => setLatInput(e.target.value)} placeholder="Latitude" style={{ minWidth: 0, padding: "8px", borderRadius: 9, border: "1px solid #334155", background: "#020617", color: "#e2e8f0", fontSize: 11 }} />
                <input value={lngInput} onChange={(e) => setLngInput(e.target.value)} placeholder="Longitude" style={{ minWidth: 0, padding: "8px", borderRadius: 9, border: "1px solid #334155", background: "#020617", color: "#e2e8f0", fontSize: 11 }} />
              </div> : null}
              <div style={{ display: "flex", gap: 7, flexWrap: "wrap", marginTop: 9 }}>
                {canEdit ? <>
                <button disabled={busy} style={btn(true)} onClick={() => {
                  const lat = Number(latInput), lng = Number(lngInput);
                  if (!latInput.trim() || !lngInput.trim() || !geoPoint(lat, lng)) { setErr("Enter coordinates within Web Mercator bounds."); return; }
                  savePoint("device", selectedNode.id, lat, lng);
                }}>Save exact pin</button>
                <button disabled={busy} style={btn()} onClick={() => startPlacement("device", selectedNode.id, selectedNode.name || selectedNode.id)}>Set exact pin</button>
                {geoDeviceByMac.has(normalizeMac(selectedNode.id)) ? <button disabled={busy} style={btn()} onClick={() => clearPoint("device", selectedNode.id)}>Use Location pin</button> : null}
                </> : null}
                <button style={btn()} onClick={() => nav(`/trusted?q=${encodeURIComponent(selectedNode.id)}`)}>Open Managed</button>
                {canEdit ? <button style={btn()} onClick={() => nav(`/topology?mac=${encodeURIComponent(selectedNode.id)}`)}>Edit device connections</button> : null}
              </div>
            </div>
          ) : selectedLocation ? (
            <div>
              <div style={{ display: "flex", justifyContent: "space-between", gap: 8 }}>
                <div>
                  <div style={{ color: "#f8fafc", fontWeight: 900, fontSize: 14 }}>{selectedLocation.name}</div>
                  <div style={{ color: "#94a3b8", fontSize: 10, marginTop: 3 }}>Location topology node</div>
                </div>
                {pill(String(selectedLocation.effective_status || selectedLocation.status || "UNKNOWN"), statusColor(selectedLocation.effective_status || selectedLocation.status))}
              </div>
              <div style={{ display: "grid", gap: 7, marginTop: 12, fontSize: 11 }}>
                <div><span style={{ color: "#64748b" }}>Devices:</span> <span style={{ color: "#cbd5e1" }}>{selectedLocation.counts?.total || 0}</span></div>
                <div><span style={{ color: "#64748b" }}>Online / Offline:</span> <span style={{ color: "#cbd5e1" }}>{selectedLocation.counts?.online || 0} / {selectedLocation.counts?.offline || 0}</span></div>
                <div><span style={{ color: "#64748b" }}>Blast radius:</span> <span style={{ color: "#cbd5e1" }}>{selectedLocation.impact_devices || 0} devices · {selectedLocation.impact_locations || 0} Locations</span></div>
                <div><span style={{ color: "#64748b" }}>Distance from parent site:</span> <span style={{ color: "#cbd5e1" }}>{selectedLocationParentDistance != null ? formatDistance(selectedLocationParentDistance) : "Unknown"}</span></div>
              </div>
              {canEdit ? <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 7, marginTop: 12 }}>
                <input value={latInput} onChange={(e) => setLatInput(e.target.value)} placeholder="Latitude" style={{ minWidth: 0, padding: "8px", borderRadius: 9, border: "1px solid #334155", background: "#020617", color: "#e2e8f0", fontSize: 11 }} />
                <input value={lngInput} onChange={(e) => setLngInput(e.target.value)} placeholder="Longitude" style={{ minWidth: 0, padding: "8px", borderRadius: 9, border: "1px solid #334155", background: "#020617", color: "#e2e8f0", fontSize: 11 }} />
              </div> : null}
              <div style={{ display: "flex", gap: 7, flexWrap: "wrap", marginTop: 9 }}>
                {canEdit ? <>
                <button disabled={busy} style={btn(true)} onClick={() => {
                  const lat = Number(latInput), lng = Number(lngInput);
                  if (!latInput.trim() || !lngInput.trim() || !geoPoint(lat, lng)) { setErr("Enter coordinates within Web Mercator bounds."); return; }
                  savePoint("location", selectedLocation.id, lat, lng);
                }}>Save site pin</button>
                <button disabled={busy} style={btn()} onClick={() => startPlacement("location", selectedLocation.id, selectedLocation.name)}>Set exact pin</button>
                {geoLocationById.has(selectedLocation.id) ? <button disabled={busy} style={btn()} onClick={() => clearPoint("location", selectedLocation.id)}>Clear pin</button> : null}
                </> : null}
                <button style={btn()} onClick={() => nav(`/topology?loc=${encodeURIComponent(selectedLocation.id)}`)}>Open Topology</button>
              </div>
            </div>
          ) : (
            <div style={{ color: "#94a3b8", fontSize: 11 }}>Selection is no longer available.</div>
          )}
        </div>
      </div>

      <div style={{ color: "#64748b", fontSize: 10, lineHeight: 1.5 }}>
        Geo distance uses stored coordinates and the Haversine great-circle formula. Device pins override Location pins; otherwise a device inherits its Location coordinates. Coordinates are presentation metadata only and never change Core-X dependency, monitoring, or reboot execution logic.
      </div>
    </div>
  );
}
