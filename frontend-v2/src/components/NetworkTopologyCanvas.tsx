import { useEffect, useMemo, useRef, useState } from "react";
import type { DashboardTechEdge, DashboardTechNode } from "../api/dashboard_technology.z4";
import type { LocationNode, TopologyLink } from "../api/topology.z4";
import { TechIcon } from "./TechIcon";
import { resolveNetworkIcon } from "./networkMapIcons";
import { formatDistance, haversineMeters, type GeoPoint } from "./networkMapGeoMath";
import { canvasGraphIdentity } from "./networkMapPresentation";
import { deviceBranch } from "./networkMapGraph";

type Point = { x: number; y: number };
type FlatLocation = LocationNode & { parentId?: string };
type DragState =
  | { kind: "pan"; pointerId: number; sx: number; sy: number; panX: number; panY: number }
  | { kind: "device"; pointerId: number; id: string; sx: number; sy: number; origin: Point; moved: boolean }
  | { kind: "location"; pointerId: number; id: string; sx: number; sy: number; origins: Record<string, Point>; moved: boolean };

type SiteBox = {
  id: string;
  name: string;
  status: string;
  color: string;
  x: number;
  y: number;
  width: number;
  height: number;
  memberIds: string[];
  collapsed: boolean;
};

const NODE_W = 210;
const NODE_H = 84;
const PAD_X = 42;
const PAD_Y = 56;

function norm(v: string) { return String(v || "").trim().toLowerCase(); }

function flattenLocations(tree: LocationNode[]): FlatLocation[] {
  const out: FlatLocation[] = [];
  const walk = (xs: LocationNode[], parentId?: string) => {
    for (const n of xs) {
      out.push({ ...n, parentId });
      if (n.children?.length) walk(n.children, n.id);
    }
  };
  walk(tree);
  return out;
}

function statusColor(status?: string, cut?: boolean) {
  if (cut) return "#f59e0b";
  const s = String(status || "unknown").toLowerCase();
  if (s === "offline" || s === "likely_offline") return "#ef4444";
  if (s === "unreachable_upstream") return "#8b5cf6";
  if (s === "degraded") return "#f97316";
  if (s === "unstable" || s === "flapping" || s === "online_warning") return "#eab308";
  if (s === "online") return "#22c55e";
  return "#64748b";
}

function edgeColor(e: DashboardTechEdge, focused: boolean) {
  if (!focused) return "#334155";
  if (String(e.status || "").toLowerCase() === "down") return "#ef4444";
  if (e.cut_edge) return "#f59e0b";
  if (!e.enabled) return "#475569";
  return "#64748b";
}


function graphHash(nodes: DashboardTechNode[], edges: DashboardTechEdge[], tree: LocationNode[], links: TopologyLink[]) {
  const raw = canvasGraphIdentity(nodes, edges, tree, links);
  let h = 2166136261;
  for (let i = 0; i < raw.length; i++) { h ^= raw.charCodeAt(i); h = Math.imul(h, 16777619); }
  return (h >>> 0).toString(16);
}

function buildRelated(selectedId: string | null, edges: DashboardTechEdge[]) {
  if (!selectedId) return null;
  const start = norm(selectedId);
  const { descendants, ancestors } = deviceBranch(start, edges);
  return { start, descendants, ancestors };
}

function autoLayout(nodes: DashboardTechNode[], edges: DashboardTechEdge[], locations: FlatLocation[]) {
  const ids = nodes.map(n => norm(n.id)).filter(Boolean);
  const nodeById = new Map(nodes.map(n => [norm(n.id), n]));
  const nodeSet = new Set(ids);
  const incoming = new Map<string, string[]>();
  const outgoing = new Map<string, string[]>();
  for (const e of edges) {
    if (!e.enabled) continue;
    const a = norm(e.from), b = norm(e.to);
    if (!nodeSet.has(a) || !nodeSet.has(b) || a === b) continue;
    outgoing.set(a, [...(outgoing.get(a) || []), b]);
    incoming.set(b, [...(incoming.get(b) || []), a]);
  }

  // Global device depth is still derived from real device links. It is used only
  // to order devices *inside* their site; Location depth controls site placement.
  const globalLevel = new Map<string, number>();
  const roots = ids.filter(id => !(incoming.get(id)?.length));
  const q = roots.length ? [...roots] : ids.slice(0, 1);
  for (const id of q) globalLevel.set(id, 0);
  let guard = 0;
  while (q.length && guard++ < ids.length * 8) {
    const cur = q.shift()!;
    const l = globalLevel.get(cur) || 0;
    for (const ch of outgoing.get(cur) || []) {
      if ((globalLevel.get(ch) ?? -1) < l + 1) {
        globalLevel.set(ch, l + 1);
        q.push(ch);
      }
    }
  }
  for (const id of ids) if (!globalLevel.has(id)) globalLevel.set(id, 0);

  const locMeta = new Map(locations.map(l => [l.id, l]));
  type GroupLayout = { id: string; depth: number; name: string; members: string[]; width: number; height: number; localRows: Map<number, string[]>; x: number; y: number };
  const groups = new Map<string, GroupLayout>();
  for (const id of ids) {
    const n = nodeById.get(id)!;
    const gid = n.location_id || "__unassigned";
    const meta = locMeta.get(gid);
    if (!groups.has(gid)) groups.set(gid, { id: gid, depth: meta?.depth ?? (locations.length ? Math.max(...locations.map(x => x.depth || 0)) + 1 : 0), name: meta?.name || "Unassigned", members: [], width: 0, height: 0, localRows: new Map(), x: 0, y: 0 });
    groups.get(gid)!.members.push(id);
  }
  // Keep empty configured Locations visible in the site backbone layout even if
  // they currently have no device nodes.
  for (const loc of locations) if (!groups.has(loc.id)) groups.set(loc.id, { id: loc.id, depth: loc.depth || 0, name: loc.name, members: [], width: 240, height: 96, localRows: new Map(), x: 0, y: 0 });

  for (const g of groups.values()) {
    if (!g.members.length) continue;
    const minLevel = Math.min(...g.members.map(id => globalLevel.get(id) || 0));
    for (const id of g.members) {
      const row = (globalLevel.get(id) || 0) - minLevel;
      g.localRows.set(row, [...(g.localRows.get(row) || []), id]);
    }
    for (const arr of g.localRows.values()) {
      arr.sort((a,b) => {
        const na=nodeById.get(a)!, nb=nodeById.get(b)!;
        const oa=(outgoing.get(a)||[]).length, ob=(outgoing.get(b)||[]).length;
        return ob-oa || (na.name||na.id).localeCompare(nb.name||nb.id);
      });
    }
    const rows=[...g.localRows.keys()].sort((a,b)=>a-b);
    const maxInRow=Math.max(1,...rows.map(r=>g.localRows.get(r)!.length));
    g.width=Math.max(300, maxInRow*(NODE_W+56)+PAD_X*2-56);
    g.height=Math.max(150, rows.length*(NODE_H+78)+PAD_Y+18);
  }

  const byDepth = new Map<number, GroupLayout[]>();
  for (const g of groups.values()) byDepth.set(g.depth, [...(byDepth.get(g.depth)||[]), g]);
  const depths=[...byDepth.keys()].sort((a,b)=>a-b);
  let yCursor=0;
  for (const depth of depths) {
    const row=byDepth.get(depth)!;
    row.sort((a,b)=>a.name.localeCompare(b.name));
    const gap=110;
    const total=row.reduce((sum,g)=>sum+g.width,0)+Math.max(0,row.length-1)*gap;
    let xCursor=-total/2;
    const maxH=Math.max(...row.map(g=>g.height));
    for (const g of row) {
      g.x=xCursor; g.y=yCursor; xCursor+=g.width+gap;
    }
    yCursor+=maxH+150;
  }

  const out: Record<string, Point> = {};
  for (const g of groups.values()) {
    if (!g.members.length) continue;
    const rows=[...g.localRows.keys()].sort((a,b)=>a-b);
    for (let ri=0;ri<rows.length;ri++) {
      const arr=g.localRows.get(rows[ri])!;
      const usable=Math.max(NODE_W, g.width-PAD_X*2);
      const step=arr.length>1?Math.min(NODE_W+70, usable/(arr.length-1)):0;
      const span=arr.length>1?step*(arr.length-1):0;
      arr.forEach((id,i)=>{
        out[id]={ x:g.x+g.width/2-span/2+i*step, y:g.y+PAD_Y+NODE_H/2+ri*(NODE_H+78) };
      });
    }
  }
  return out;
}

function roundedOrthogonalPath(a: Point, b: Point) {
  const midY = (a.y + b.y) / 2;
  return `M ${a.x} ${a.y} C ${a.x} ${midY}, ${b.x} ${midY}, ${b.x} ${b.y}`;
}

export function NetworkTopologyCanvas({
  nodes,
  edges,
  locationTree,
  topologyLinks,
  selectedDeviceId,
  selectedLocationId,
  onSelectDevice,
  onSelectLocation,
  onOpenDevice,
  directDevicePoints,
  locationPoints,
}: {
  nodes: DashboardTechNode[];
  edges: DashboardTechEdge[];
  locationTree: LocationNode[];
  topologyLinks: TopologyLink[];
  selectedDeviceId?: string | null;
  selectedLocationId?: string | null;
  onSelectDevice: (id: string) => void;
  onSelectLocation: (id: string) => void;
  onOpenDevice: (id: string) => void;
  directDevicePoints?: Record<string, GeoPoint>;
  locationPoints?: Record<string, GeoPoint>;
}) {
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const svgRef = useRef<SVGSVGElement | null>(null);
  const flatLocations = useMemo(() => flattenLocations(locationTree), [locationTree]);
  const nodeById = useMemo(() => new Map(nodes.map(x => [norm(x.id), x])), [nodes]);
  const hash = useMemo(() => graphHash(nodes, edges, locationTree, topologyLinks), [nodes, edges, locationTree, topologyLinks]);
  const [positions, setPositions] = useState<Record<string, Point>>({});
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [pan, setPan] = useState<Point>({ x: 0, y: 34 });
  const [zoom, setZoom] = useState(0.88);
  const [drag, setDrag] = useState<DragState | null>(null);
  const [dims, setDims] = useState({ w: 1100, h: 720 });

  const baseLayout = useMemo(() => autoLayout(nodes, edges, flatLocations), [nodes, edges, flatLocations]);
  const effectivePositions = useMemo(() => ({ ...baseLayout, ...positions }), [baseLayout, positions]);

  useEffect(() => {
    const el = wrapRef.current;
    if (!el) return;
    const apply = () => setDims({ w: Math.max(680, el.clientWidth || 1100), h: Math.max(560, el.clientHeight || 720) });
    apply();
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(apply) : null;
    ro?.observe(el);
    return () => ro?.disconnect();
  }, []);

  useEffect(() => {
    setPositions({});
    setCollapsed(new Set());
    setPan({ x: 0, y: 34 });
    setZoom(0.88);
    try {
      const raw = localStorage.getItem(`corex.network.canvas.v3.${hash}`);
      if (!raw) return;
      const v = JSON.parse(raw);
      if (v?.positions && typeof v.positions === "object") setPositions(v.positions);
      if (v?.pan && Number.isFinite(v.pan.x) && Number.isFinite(v.pan.y)) setPan(v.pan);
      if (Number.isFinite(v?.zoom)) setZoom(Math.max(0.25, Math.min(2.4, v.zoom)));
      if (Array.isArray(v?.collapsed)) setCollapsed(new Set(v.collapsed.map(String)));
    } catch { /* ignore corrupt local state */ }
  }, [hash]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      try { localStorage.setItem(`corex.network.canvas.v3.${hash}`, JSON.stringify({ positions, pan, zoom, collapsed: [...collapsed] })); } catch { /* ignore */ }
    }, 180);
    return () => window.clearTimeout(t);
  }, [positions, pan, zoom, collapsed, hash]);

  const locationMembers = useMemo(() => {
    const m = new Map<string, string[]>();
    for (const n of nodes) {
      const lid = n.location_id || "";
      if (!lid) continue;
      m.set(lid, [...(m.get(lid) || []), norm(n.id)]);
    }
    return m;
  }, [nodes]);

  const siteBoxes = useMemo(() => {
    const out = new Map<string, SiteBox>();
    let orphanOffset = 0;
    for (const loc of flatLocations) {
      const memberIds = locationMembers.get(loc.id) || [];
      const pts = memberIds.map(id => effectivePositions[id]).filter(Boolean);
      const isCollapsed = collapsed.has(loc.id);
      if (pts.length) {
        const minX = Math.min(...pts.map(p => p.x));
        const maxX = Math.max(...pts.map(p => p.x));
        const minY = Math.min(...pts.map(p => p.y));
        const maxY = Math.max(...pts.map(p => p.y));
        out.set(loc.id, {
          id: loc.id, name: loc.name, status: loc.effective_status || loc.status || "UNKNOWN", color: loc.color || "#38bdf8",
          x: minX - PAD_X, y: minY - PAD_Y, width: Math.max(NODE_W + PAD_X * 2, maxX - minX + NODE_W + PAD_X * 2),
          height: Math.max(NODE_H + PAD_Y * 2, maxY - minY + NODE_H + PAD_Y + 36), memberIds, collapsed: isCollapsed,
        });
      } else {
        const x = 440 + (orphanOffset % 3) * 260; const y = 50 + Math.floor(orphanOffset / 3) * 150; orphanOffset++;
        out.set(loc.id, { id: loc.id, name: loc.name, status: loc.effective_status || loc.status || "UNKNOWN", color: loc.color || "#38bdf8", x, y, width: 220, height: 88, memberIds, collapsed: true });
      }
    }
    return out;
  }, [flatLocations, locationMembers, effectivePositions, collapsed]);

  const related = useMemo(() => buildRelated(selectedDeviceId || null, edges), [selectedDeviceId, edges]);
  const selectedLocationMembers = useMemo(() => new Set(locationMembers.get(selectedLocationId || "") || []), [locationMembers, selectedLocationId]);

  useEffect(() => {
    let p: Point | null = null;
    if (selectedDeviceId) p = effectivePositions[norm(selectedDeviceId)] || null;
    if (!p && selectedLocationId) {
      const box = siteBoxes.get(selectedLocationId);
      if (box) p = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
    }
    if (!p) return;
    const nextZoom = Math.max(zoom, 0.9);
    setZoom(nextZoom);
    setPan({ x: dims.w / 2 - p.x * nextZoom, y: dims.h / 2 - p.y * nextZoom });
    // Focus only when the external selection changes; normal dragging must not recenter the canvas.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedDeviceId, selectedLocationId]);

  const endpoint = (deviceId: string): { id: string; point: Point; kind: "device" | "location" } | null => {
    const id = norm(deviceId);
    const n = nodeById.get(id);
    if (!n) return null;
    if (n.location_id && collapsed.has(n.location_id)) {
      const box = siteBoxes.get(n.location_id);
      if (!box) return null;
      return { id: `site:${n.location_id}`, point: { x: box.x + box.width / 2, y: box.y + box.height / 2 }, kind: "location" };
    }
    const p = effectivePositions[id];
    return p ? { id, point: p, kind: "device" } : null;
  };

  const renderedDeviceEdges = useMemo(() => {
    const seen = new Map<string, { edge: DashboardTechEdge; from: ReturnType<typeof endpoint>; to: ReturnType<typeof endpoint>; count: number }>();
    for (const e of edges) {
      const a = endpoint(e.from), b = endpoint(e.to);
      if (!a || !b || a.id === b.id) continue;
      const key = `${a.id}->${b.id}`;
      const old = seen.get(key);
      if (old) old.count++;
      else seen.set(key, { edge: e, from: a, to: b, count: 1 });
    }
    return [...seen.values()];
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [edges, siteBoxes, effectivePositions, collapsed]);

  const beginPan = (e: React.PointerEvent<SVGSVGElement>) => {
    if (e.button !== 0 && e.button !== 1) return;
    (e.currentTarget as SVGSVGElement).setPointerCapture?.(e.pointerId);
    setDrag({ kind: "pan", pointerId: e.pointerId, sx: e.clientX, sy: e.clientY, panX: pan.x, panY: pan.y });
  };

  const beginDeviceDrag = (e: React.PointerEvent, id: string) => {
    e.stopPropagation();
    const key = norm(id); const origin = effectivePositions[key];
    if (!origin) return;
    svgRef.current?.setPointerCapture?.(e.pointerId);
    setDrag({ kind: "device", pointerId: e.pointerId, id: key, sx: e.clientX, sy: e.clientY, origin, moved: false });
  };

  const beginLocationDrag = (e: React.PointerEvent, id: string) => {
    e.stopPropagation();
    const members = locationMembers.get(id) || [];
    const origins: Record<string, Point> = {};
    for (const m of members) if (effectivePositions[m]) origins[m] = effectivePositions[m];
    if (!Object.keys(origins).length) return;
    svgRef.current?.setPointerCapture?.(e.pointerId);
    setDrag({ kind: "location", pointerId: e.pointerId, id, sx: e.clientX, sy: e.clientY, origins, moved: false });
  };

  const onMove = (e: React.PointerEvent<SVGSVGElement>) => {
    if (!drag || drag.pointerId !== e.pointerId) return;
    if (drag.kind === "pan") {
      setPan({ x: drag.panX + e.clientX - drag.sx, y: drag.panY + e.clientY - drag.sy });
      return;
    }
    const dx = (e.clientX - drag.sx) / zoom, dy = (e.clientY - drag.sy) / zoom;
    const moved = Math.abs(dx) + Math.abs(dy) > 3;
    if (drag.kind === "device") {
      setPositions(prev => ({ ...prev, [drag.id]: { x: drag.origin.x + dx, y: drag.origin.y + dy } }));
      if (moved && !drag.moved) setDrag({ ...drag, moved: true });
      return;
    }
    const patch: Record<string, Point> = {};
    for (const [id, p] of Object.entries(drag.origins)) patch[id] = { x: p.x + dx, y: p.y + dy };
    setPositions(prev => ({ ...prev, ...patch }));
    if (moved && !drag.moved) setDrag({ ...drag, moved: true });
  };

  const onUp = (e: React.PointerEvent<SVGSVGElement>) => {
    if (!drag || drag.pointerId !== e.pointerId) return;
    setDrag(null);
  };

  const zoomAt = (sx: number, sy: number, next: number) => {
    const nz = Math.max(0.25, Math.min(2.4, next));
    const wx = (sx - pan.x) / zoom, wy = (sy - pan.y) / zoom;
    setZoom(nz);
    setPan({ x: sx - wx * nz, y: sy - wy * nz });
  };

  const fitView = () => {
    const pts = Object.values(effectivePositions);
    const boxes = [...siteBoxes.values()];
    if (!pts.length && !boxes.length) return;
    const minX = Math.min(...pts.map(p => p.x - NODE_W/2), ...boxes.map(b => b.x));
    const maxX = Math.max(...pts.map(p => p.x + NODE_W/2), ...boxes.map(b => b.x + b.width));
    const minY = Math.min(...pts.map(p => p.y - NODE_H/2), ...boxes.map(b => b.y));
    const maxY = Math.max(...pts.map(p => p.y + NODE_H/2), ...boxes.map(b => b.y + b.height));
    const z = Math.max(0.3, Math.min(1.35, Math.min((dims.w - 100) / Math.max(1, maxX - minX), (dims.h - 100) / Math.max(1, maxY - minY))));
    setZoom(z);
    setPan({ x: dims.w/2 - ((minX+maxX)/2)*z, y: dims.h/2 - ((minY+maxY)/2)*z });
  };

  useEffect(() => { if (nodes.length) window.setTimeout(fitView, 0); /* first graph only */ // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hash]);

  const resetLayout = () => {
    setPositions({}); setCollapsed(new Set()); setPan({ x: 0, y: 34 }); setZoom(0.88);
    try { localStorage.removeItem(`corex.network.canvas.v3.${hash}`); } catch { /* ignore */ }
    window.setTimeout(fitView, 0);
  };

  const miniBounds = useMemo(() => {
    const ps = Object.values(effectivePositions);
    if (!ps.length) return { minX:0,minY:0,maxX:1,maxY:1 };
    return { minX: Math.min(...ps.map(p=>p.x)), minY: Math.min(...ps.map(p=>p.y)), maxX: Math.max(...ps.map(p=>p.x)), maxY: Math.max(...ps.map(p=>p.y)) };
  }, [effectivePositions]);

  return (
    <div ref={wrapRef} className="cxProCanvas" style={{ position:"relative", height:720, overflow:"hidden", border:"1px solid #1e293b", borderRadius:18, background:"#050b16" }}>
      <svg
        ref={svgRef}
        width="100%" height="100%"
        onPointerDown={beginPan} onPointerMove={onMove} onPointerUp={onUp} onPointerCancel={onUp}
        onWheel={(e) => { e.preventDefault(); const r=svgRef.current?.getBoundingClientRect(); if(!r)return; zoomAt(e.clientX-r.left,e.clientY-r.top,zoom*(e.deltaY<0?1.12:1/1.12)); }}
        style={{ display:"block", touchAction:"none", cursor: drag?.kind === "pan" ? "grabbing" : "grab" }}
      >
        <defs>
          <pattern id="cx-pro-grid-small" width="24" height="24" patternUnits="userSpaceOnUse"><path d="M 24 0 L 0 0 0 24" fill="none" stroke="#102033" strokeWidth="1"/></pattern>
          <pattern id="cx-pro-grid" width="120" height="120" patternUnits="userSpaceOnUse"><rect width="120" height="120" fill="url(#cx-pro-grid-small)"/><path d="M 120 0 L 0 0 0 120" fill="none" stroke="#17304b" strokeWidth="1.2"/></pattern>
          <marker id="cx-pro-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto"><path d="M0,0 L10,5 L0,10 z" fill="context-stroke"/></marker>
          <filter id="cx-pro-glow"><feGaussianBlur stdDeviation="4" result="blur"/><feMerge><feMergeNode in="blur"/><feMergeNode in="SourceGraphic"/></feMerge></filter>
        </defs>
        <rect width="100%" height="100%" fill="url(#cx-pro-grid)" />
        <g transform={`translate(${pan.x},${pan.y}) scale(${zoom})`}>
          {/* Location dependency backbone */}
          {topologyLinks.filter(x=>x.enabled).map((l,idx) => {
            const a=siteBoxes.get(l.from_location_id), b=siteBoxes.get(l.to_location_id); if(!a||!b)return null;
            const ap={x:a.x+a.width/2,y:a.y+a.height/2}, bp={x:b.x+b.width/2,y:b.y+b.height/2};
            const dist = locationPoints?.[l.from_location_id] && locationPoints?.[l.to_location_id] ? haversineMeters(locationPoints[l.from_location_id],locationPoints[l.to_location_id]) : null;
            return <g key={`site-edge-${l.id || idx}`} opacity={0.58}>
              <path d={roundedOrthogonalPath(ap,bp)} fill="none" stroke={l.derived_from_devices ? "#94a3b8" : "#0ea5e9"} strokeWidth={l.derived_from_devices ? 2 : 3} strokeDasharray={l.derived_from_devices ? "3 9" : "10 8"} markerEnd="url(#cx-pro-arrow)" />
              {dist!=null ? <text x={(ap.x+bp.x)/2} y={(ap.y+bp.y)/2-8} textAnchor="middle" fill="#7dd3fc" fontSize={11} fontWeight={800}>{formatDistance(dist)}</text> : null}
            </g>;
          })}

          {/* Site frames */}
          {[...siteBoxes.values()].map(site => {
            const selected=selectedLocationId===site.id;
            const c=statusColor(site.status);
            return <g key={`site-${site.id}`} opacity={selectedLocationId && !selected ? 0.45 : 1}>
              <rect x={site.x} y={site.y} width={site.width} height={site.height} rx={22} fill={selected?"rgba(14,165,233,.10)":"rgba(7,16,31,.58)"} stroke={selected?"#38bdf8":c} strokeWidth={selected?3:1.5} strokeDasharray={site.collapsed?"0":"8 6"} />
              <rect x={site.x} y={site.y} width={site.width} height={34} rx={18} fill="rgba(15,23,42,.95)" stroke="none" onPointerDown={(e)=>beginLocationDrag(e,site.id)} onClick={(e)=>{e.stopPropagation();onSelectLocation(site.id);}} style={{cursor: site.memberIds.length?"move":"pointer"}}/>
              <circle cx={site.x+16} cy={site.y+17} r={5} fill={c}/>
              <text x={site.x+28} y={site.y+21} fill="#e2e8f0" fontSize={12} fontWeight={900}>{site.name.length>26?site.name.slice(0,26)+"…":site.name}</text>
              <text x={site.x+site.width-48} y={site.y+21} fill="#94a3b8" fontSize={10} textAnchor="end" fontWeight={800}>{site.memberIds.length} dev</text>
              <g transform={`translate(${site.x+site.width-30},${site.y+17})`} onPointerDown={e=>e.stopPropagation()} onClick={(e)=>{e.stopPropagation();setCollapsed(prev=>{const n=new Set(prev);if(n.has(site.id))n.delete(site.id);else n.add(site.id);return n;});}} style={{cursor:"pointer"}}>
                <circle r={11} fill="#172033" stroke="#334155"/><text y={4} textAnchor="middle" fill="#cbd5e1" fontSize={14} fontWeight={900}>{site.collapsed?"+":"−"}</text>
              </g>
              {site.collapsed ? <g onClick={(e)=>{e.stopPropagation();onSelectLocation(site.id);}} style={{cursor:"pointer"}}>
                <rect x={site.x+18} y={site.y+47} width={site.width-36} height={Math.max(28,site.height-62)} rx={14} fill="rgba(15,23,42,.92)" stroke="#334155"/>
                <text x={site.x+site.width/2} y={site.y+68} textAnchor="middle" fill="#cbd5e1" fontSize={11} fontWeight={800}>Collapsed site · {site.memberIds.length} devices</text>
              </g>:null}
            </g>;
          })}

          {/* Device links */}
          {renderedDeviceEdges.map(({edge,from,to,count},idx)=>{
            if(!from||!to)return null;
            const a={x:from.point.x,y:from.point.y+NODE_H/2}; const b={x:to.point.x,y:to.point.y-NODE_H/2};
            const fromId=norm(edge.from),toId=norm(edge.to);
            const focus=!related || related.start===fromId || related.start===toId || (related.ancestors.has(fromId)&&related.ancestors.has(toId)) || (related.descendants.has(fromId)&&related.descendants.has(toId)) || (related.ancestors.has(fromId)&&toId===related.start) || (fromId===related.start&&related.descendants.has(toId));
            const col=edgeColor(edge,focus);
            const p1=directDevicePoints?.[fromId],p2=directDevicePoints?.[toId]; const dist=p1&&p2?haversineMeters(p1,p2):null;
            return <g key={`dev-edge-${idx}`} opacity={focus?1:0.16}>
              <path d={roundedOrthogonalPath(a,b)} fill="none" stroke={col} strokeWidth={focus?4:2.2} strokeDasharray={!edge.enabled?"7 7":undefined} markerEnd="url(#cx-pro-arrow)"/>
              {(dist!=null||count>1) ? <g transform={`translate(${(a.x+b.x)/2},${(a.y+b.y)/2})`}><rect x={-34} y={-11} width={68} height={20} rx={10} fill="rgba(2,6,23,.92)" stroke="#334155"/><text y={3} textAnchor="middle" fill="#cbd5e1" fontSize={9} fontWeight={800}>{dist!=null?formatDistance(dist):`${count} links`}</text></g>:null}
            </g>;
          })}

          {/* Device cards */}
          {nodes.map(n=>{
            const id=norm(n.id); const p=effectivePositions[id]; if(!p)return null;
            if(n.location_id&&collapsed.has(n.location_id))return null;
            const selected=norm(selectedDeviceId||"")===id;
            const locSelected=selectedLocationMembers.has(id);
            const branchRelated=!related||related.start===id||related.ancestors.has(id)||related.descendants.has(id);
            const status=n.status||n.state||"unknown"; const c=statusColor(status,n.cut);
            const offline=String(status).toLowerCase()==="offline";
            return <g key={id} transform={`translate(${p.x-NODE_W/2},${p.y-NODE_H/2})`} opacity={(selectedLocationId&&!locSelected)||!branchRelated?0.2:1} onPointerDown={(e)=>beginDeviceDrag(e,n.id)} onClick={(e)=>{e.stopPropagation(); if(!(drag&&drag.kind==="device"&&drag.moved))onSelectDevice(n.id);}} onDoubleClick={(e)=>{e.stopPropagation();onOpenDevice(n.id);}} style={{cursor:"move"}}>
              {offline?<rect x={-5} y={-5} width={NODE_W+10} height={NODE_H+10} rx={19} fill="rgba(239,68,68,.08)" stroke="rgba(239,68,68,.28)" strokeWidth={2} filter="url(#cx-pro-glow)"/>:null}
              <rect width={NODE_W} height={NODE_H} rx={16} fill={selected?"#0b2238":"#0c1524"} stroke={selected?"#38bdf8":c} strokeWidth={selected?3.5:offline?3:1.8}/>
              <rect x={0} y={0} width={6} height={NODE_H} rx={3} fill={c}/>
              <foreignObject x={16} y={14} width={48} height={48}><div style={{width:48,height:48,display:"grid",placeItems:"center",borderRadius:13,background:"rgba(15,23,42,.9)",border:"1px solid #25344a"}}><TechIcon kind={resolveNetworkIcon(n)} size={40}/></div></foreignObject>
              <text x={76} y={25} fill="#f8fafc" fontSize={13} fontWeight={900}>{(n.name||n.id).length>19?(n.name||n.id).slice(0,19)+"…":(n.name||n.id)}</text>
              <text x={76} y={43} fill="#93c5fd" fontSize={10} fontWeight={800}>{n.ip||"No IP"}</text>
              <text x={76} y={60} fill="#94a3b8" fontSize={9}>{(n.role_name||n.role_id||"Infrastructure").slice(0,24)}</text>
              <circle cx={NODE_W-18} cy={18} r={6} fill={c}/>
              {n.cut?<g transform={`translate(${NODE_W-62},${NODE_H-18})`}><rect x={-26} y={-10} width={52} height={19} rx={9} fill="#92400e"/><text y={3} textAnchor="middle" fill="#fde68a" fontSize={8} fontWeight={900}>CUT</text></g>:offline?<g transform={`translate(${NODE_W-62},${NODE_H-18})`}><rect x={-30} y={-10} width={60} height={19} rx={9} fill="#7f1d1d"/><text y={3} textAnchor="middle" fill="#fecaca" fontSize={8} fontWeight={900}>OFFLINE</text></g>:null}
            </g>;
          })}
        </g>
      </svg>

      <div style={{position:"absolute",top:12,left:12,zIndex:10,display:"flex",gap:7,flexWrap:"wrap"}}>
        <button className="cxMapCtl" onClick={()=>zoomAt(dims.w/2,dims.h/2,zoom*1.18)}>+</button>
        <button className="cxMapCtl" onClick={()=>zoomAt(dims.w/2,dims.h/2,zoom/1.18)}>−</button>
        <button className="cxMapCtl" onClick={fitView}>Fit</button>
        <button className="cxMapCtl" onClick={resetLayout}>Auto layout</button>
        <button className="cxMapCtl" onClick={()=>setCollapsed(new Set(flatLocations.map(x=>x.id)))}>Collapse sites</button>
        <button className="cxMapCtl" onClick={()=>setCollapsed(new Set())}>Expand sites</button>
      </div>

      <div style={{position:"absolute",top:12,right:12,zIndex:10,display:"flex",gap:8,alignItems:"center",padding:"7px 10px",borderRadius:999,background:"rgba(2,6,23,.9)",border:"1px solid #243244",fontSize:10,fontWeight:800,color:"#cbd5e1"}}>
        <span style={{color:"#22c55e"}}>●</span> Online <span style={{color:"#ef4444"}}>●</span> Offline <span style={{color:"#f59e0b"}}>●</span> Cut <span style={{color:"#0ea5e9"}}>━</span> Site backbone
      </div>

      <div style={{position:"absolute",right:12,bottom:12,width:190,height:126,zIndex:10,border:"1px solid #334155",borderRadius:12,background:"rgba(2,6,23,.92)",overflow:"hidden",boxShadow:"0 12px 30px rgba(0,0,0,.35)"}} title="Mini-map">
        <svg width="190" height="126">
          <rect width="190" height="126" fill="#07101f"/>
          {Object.entries(effectivePositions).map(([id,p])=>{
            const sx=8+(p.x-miniBounds.minX)/Math.max(1,miniBounds.maxX-miniBounds.minX)*174;
            const sy=8+(p.y-miniBounds.minY)/Math.max(1,miniBounds.maxY-miniBounds.minY)*110;
            const n=nodeById.get(id); return <circle key={id} cx={sx} cy={sy} r={norm(selectedDeviceId||"")===id?4.5:3} fill={statusColor(n?.status||n?.state,n?.cut)} />;
          })}
        </svg>
      </div>
    </div>
  );
}
