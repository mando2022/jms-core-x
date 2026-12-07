import { useEffect, useMemo, useRef, useState } from "react";
import type { DashboardTechEdge, DashboardTechNode } from "../api/dashboard_technology.z4";
import type { LocationNode, TopologyLink } from "../api/topology.z4";
import { TechIcon } from "./TechIcon";
import { resolveNetworkIcon } from "./networkMapIcons";
import { formatDistance, haversineMeters, type GeoPoint } from "./networkMapGeoMath";
import {
  colocatedDeviceOffsets,
  dragGrabOffset,
  draggedMarkerCenter,
  effectiveDevicePoint,
  geoFitIdentity,
} from "./networkMapPresentation";

export type GeoSource = "device" | "location";
export type ResolvedDeviceGeo = { node: DashboardTechNode; point: GeoPoint; source: GeoSource };
export type ResolvedLocationGeo = { id: string; name: string; color: string; status?: string; counts?: { total: number; online: number; offline: number }; point: GeoPoint };
type TileConfig = { url?: string; attribution?: string };
const customTileConfig = (window as Window & { __COREX_GEO_TILE_CONFIG__?: TileConfig }).__COREX_GEO_TILE_CONFIG__;
const osmTileUrl = "https://tile.openstreetmap.org/{z}/{x}/{y}.png";
type Selection = { type: "device" | "location"; id: string } | null;
type ScreenPoint = { x: number; y: number };
type MarkerDrag = {
  type: "device" | "location";
  id: string;
  pointerId: number;
  moved: boolean;
  startClientX: number;
  startClientY: number;
  grabOffset: ScreenPoint;
  overlapOffsets: Record<string, ScreenPoint>;
};

const TILE = 256;
const DEFAULT_CENTER: GeoPoint = { lat: 30.04442, lng: 31.235712 };
const MIN_ZOOM = 3;
const MAX_ZOOM = 19;

function clampLat(lat: number) { return Math.max(-85.05112878, Math.min(85.05112878, lat)); }
function norm(v: string) { return String(v || "").trim().toLowerCase(); }
function pointKey(type: "device" | "location", id: string) { return `${type}:${norm(id)}`; }
function selectionKey(sel: Selection) { return sel ? pointKey(sel.type, sel.id) : ""; }

function worldPoint(point: GeoPoint, zoom: number): ScreenPoint {
  const scale = TILE * 2 ** zoom;
  const lat = clampLat(point.lat);
  const sin = Math.sin((lat * Math.PI) / 180);
  return { x: ((point.lng + 180) / 360) * scale, y: (0.5 - Math.log((1 + sin) / (1 - sin)) / (4 * Math.PI)) * scale };
}
function geoPoint(p: ScreenPoint, zoom: number): GeoPoint {
  const scale = TILE * 2 ** zoom;
  const lng = (p.x / scale) * 360 - 180;
  const y = 0.5 - p.y / scale;
  const lat = 90 - (360 * Math.atan(Math.exp(-y * 2 * Math.PI))) / Math.PI;
  return { lat: clampLat(lat), lng };
}
function statusColor(status?: string, cut?: boolean): string {
  if (cut) return "#f59e0b";
  const s = String(status || "unknown").toLowerCase();
  if (s === "offline" || s === "likely_offline") return "#ef4444";
  if (s === "unreachable_upstream") return "#8b5cf6";
  if (s === "degraded") return "#f97316";
  if (s === "unstable" || s === "flapping" || s === "online_warning") return "#eab308";
  if (s === "online") return "#22c55e";
  return "#64748b";
}
function flattenLocations(tree: LocationNode[]): LocationNode[] {
  const out: LocationNode[]=[]; const walk=(xs:LocationNode[])=>{for(const x of xs){out.push(x);if(x.children?.length)walk(x.children);}}; walk(tree); return out;
}
function fitView(points: GeoPoint[], width: number, height: number): { center: GeoPoint; zoom: number } {
  if (!points.length) return { center: DEFAULT_CENTER, zoom: 7 };
  if (points.length === 1) return { center: points[0], zoom: 14 };
  const ps=points.map(p=>worldPoint(p,0)); const minX=Math.min(...ps.map(p=>p.x)),maxX=Math.max(...ps.map(p=>p.x)); const minY=Math.min(...ps.map(p=>p.y)),maxY=Math.max(...ps.map(p=>p.y));
  const usableW=Math.max(240,width-160),usableH=Math.max(240,height-160); const zoom=Math.max(MIN_ZOOM,Math.min(17,Math.floor(Math.min(Math.log2(usableW/Math.max(1e-8,maxX-minX)),Math.log2(usableH/Math.max(1e-8,maxY-minY))))));
  return { center: geoPoint({x:(minX+maxX)/2,y:(minY+maxY)/2},0), zoom };
}

export function GeoNetworkMap({
  edges, locationTree, topologyLinks, devices, locations, selected, onSelect, onOpenDevice, placementMode, onPlace, onMovePoint, canEdit,
}: {
  edges: DashboardTechEdge[];
  locationTree: LocationNode[];
  topologyLinks: TopologyLink[];
  devices: ResolvedDeviceGeo[];
  locations: ResolvedLocationGeo[];
  selected: Selection;
  onSelect: (selection: Selection) => void;
  onOpenDevice: (mac: string) => void;
  placementMode?: { type: "device" | "location"; id: string; label: string } | null;
  onPlace?: (lat: number, lng: number) => void;
  onMovePoint?: (type: "device" | "location", id: string, lat: number, lng: number) => boolean | void | Promise<boolean | void>;
  canEdit: boolean;
}) {
  const ref=useRef<HTMLDivElement|null>(null);
  const [size,setSize]=useState({w:1000,h:690});
  const [center,setCenter]=useState<GeoPoint>(DEFAULT_CENTER);
  const [zoom,setZoom]=useState(7);
  const [showSites,setShowSites]=useState(true),[showDevices,setShowDevices]=useState(true),[showLinks,setShowLinks]=useState(true),[showDistances,setShowDistances]=useState(true);
  const [editPins,setEditPins]=useState(false);
  const [tileProvider,setTileProvider]=useState<"offline"|"osm"|"custom">("offline");
  const [tileError,setTileError]=useState(false);
  const [mapDrag,setMapDrag]=useState<{x:number;y:number;cx:number;cy:number;moved:boolean;pointerId:number}|null>(null);
  const [markerDrag,setMarkerDrag]=useState<MarkerDrag|null>(null);
  const [tempPoints,setTempPoints]=useState<Record<string,GeoPoint>>({});
  const [savingKey,setSavingKey]=useState("");
  const fittedRef=useRef("");
  const interactedRef=useRef(false);
  useEffect(()=>{if(!canEdit)setEditPins(false);},[canEdit]);

  useEffect(()=>{const el=ref.current;if(!el)return;const apply=()=>setSize({w:Math.max(360,el.clientWidth),h:Math.max(520,el.clientHeight)});apply();const ro=new ResizeObserver(apply);ro.observe(el);return()=>ro.disconnect();},[]);

  const locMeta=useMemo(()=>new Map(flattenLocations(locationTree).map(x=>[x.id,x])),[locationTree]);
  const rawLocById=useMemo(()=>new Map(locations.map(x=>[x.id,x])),[locations]);
  const rawDevByMac=useMemo(()=>new Map(devices.map(x=>[norm(x.node.id),x])),[devices]);
  const displayLocationPoint=(id:string)=>tempPoints[pointKey("location",id)]||rawLocById.get(id)?.point||null;
  const displayDevicePoint=(id:string)=>effectiveDevicePoint(rawDevByMac.get(norm(id)),tempPoints);

  const allPoints=useMemo(()=>[...locations.map(x=>x.point),...devices.map(x=>x.point)],[locations,devices]);
  const fitKey=useMemo(()=>geoFitIdentity(locations,devices),[locations,devices]);
  useEffect(()=>{if(!allPoints.length||fittedRef.current===fitKey||interactedRef.current)return;fittedRef.current=fitKey;const next=fitView(allPoints,size.w,size.h);requestAnimationFrame(()=>{if(!interactedRef.current){setCenter(next.center);setZoom(next.zoom);}});},[allPoints,fitKey,size.w,size.h]);

  const centerWorld=useMemo(()=>worldPoint(center,zoom),[center,zoom]);
  const toScreen=(p:GeoPoint)=>{const w=worldPoint(p,zoom);return{x:w.x-centerWorld.x+size.w/2,y:w.y-centerWorld.y+size.h/2};};
  const screenToGeo=(x:number,y:number)=>geoPoint({x:centerWorld.x+x-size.w/2,y:centerWorld.y+y-size.h/2},zoom);
  const tiles=useMemo(()=>{const left=centerWorld.x-size.w/2,top=centerWorld.y-size.h/2,right=centerWorld.x+size.w/2,bottom=centerWorld.y+size.h/2;const minX=Math.floor(left/TILE),maxX=Math.floor(right/TILE),minY=Math.floor(top/TILE),maxY=Math.floor(bottom/TILE),n=2**zoom;const out:Array<{key:string;tx:number;ty:number;x:number;y:number}>=[];for(let ty=minY;ty<=maxY;ty++){if(ty<0||ty>=n)continue;for(let tx=minX;tx<=maxX;tx++){const wx=((tx%n)+n)%n;out.push({key:`${zoom}/${tx}/${ty}`,tx:wx,ty,x:tx*TILE-left,y:ty*TILE-top});}}return out;},[centerWorld.x,centerWorld.y,size.w,size.h,zoom]);

  const selectedKey=selectionKey(selected);
  useEffect(()=>{if(!selected)return;const p=selected.type==="location"?displayLocationPoint(selected.id):displayDevicePoint(selected.id);if(!p)return;requestAnimationFrame(()=>{setCenter(p);setZoom(z=>Math.max(z,12));}); // eslint-disable-next-line react-hooks/exhaustive-deps
  },[selectedKey]);

  const colocatedOffsets = colocatedDeviceOffsets(devices.map((d) => ({ id: d.node.id, point: displayDevicePoint(d.node.id) || d.point })));
  const deviceScreen=(d:ResolvedDeviceGeo)=>{const p=displayDevicePoint(d.node.id)||d.point;const s=toScreen(p);const frozen=markerDrag?.overlapOffsets||colocatedOffsets;const off=markerDrag?.type==="device"&&norm(markerDrag.id)===norm(d.node.id)?{x:0,y:0}:frozen[norm(d.node.id)]||{x:0,y:0};return{x:s.x+off.x,y:s.y+off.y};};

  const fitAll=()=>{interactedRef.current=true;const next=fitView(allPoints,size.w,size.h);setCenter(next.center);setZoom(next.zoom);};
  const zoomAt=(sx:number,sy:number,nz:number)=>{interactedRef.current=true;nz=Math.max(MIN_ZOOM,Math.min(MAX_ZOOM,nz));if(nz===zoom)return;const anchor=screenToGeo(sx,sy),aw=worldPoint(anchor,nz);setZoom(nz);setCenter(geoPoint({x:aw.x-(sx-size.w/2),y:aw.y-(sy-size.h/2)},nz));};

  const clearTemporaryPoint=(type: "device" | "location", id: string) => {
    const key = pointKey(type, id);
    setTempPoints((prev) => {
      if (!(key in prev)) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  };

  const startMarkerDrag=(e:React.PointerEvent,type:"device"|"location",id:string)=>{
    e.stopPropagation();
    if(!canEdit||!editPins)return;
    const r=ref.current?.getBoundingClientRect();
    if(!r)return;
    const pointer={x:e.clientX-r.left,y:e.clientY-r.top};
    let markerCenter: ScreenPoint | null = null;
    if(type==="device"){
      const d=rawDevByMac.get(norm(id));
      if(d)markerCenter=deviceScreen(d);
    }else{
      const p=displayLocationPoint(id);
      if(p)markerCenter=toScreen(p);
    }
    if(!markerCenter)return;
    interactedRef.current=true;
    ref.current?.setPointerCapture?.(e.pointerId);
    const grabOffset=dragGrabOffset(pointer,markerCenter);
    // Seed the temporary point at the marker's *displayed* center before the
    // device's overlap offset is removed. This keeps the pin under the user's
    // grab point and prevents the first-frame drag jump.
    const seeded=screenToGeo(markerCenter.x,markerCenter.y);
    setTempPoints(prev=>({...prev,[pointKey(type,id)]:seeded}));
    setMarkerDrag({type,id,pointerId:e.pointerId,moved:false,startClientX:e.clientX,startClientY:e.clientY,grabOffset,overlapOffsets:colocatedOffsets});
    setMapDrag(null);
  };
  const pointerMove=(e:React.PointerEvent<HTMLDivElement>)=>{
    if(markerDrag&&markerDrag.pointerId===e.pointerId){
      const r=ref.current?.getBoundingClientRect();if(!r)return;
      const pointer={x:e.clientX-r.left,y:e.clientY-r.top};
      const markerCenter=draggedMarkerCenter(pointer,markerDrag.grabOffset);
      const p=screenToGeo(markerCenter.x,markerCenter.y);
      const moved=Math.hypot(e.clientX-markerDrag.startClientX,e.clientY-markerDrag.startClientY)>2;
      setTempPoints(prev=>({...prev,[pointKey(markerDrag.type,markerDrag.id)]:p}));
      if(moved&&!markerDrag.moved)setMarkerDrag({...markerDrag,moved:true});
      return;
    }
    if(!mapDrag||mapDrag.pointerId!==e.pointerId)return;const dx=e.clientX-mapDrag.x,dy=e.clientY-mapDrag.y;if(Math.abs(dx)+Math.abs(dy)>3&&!mapDrag.moved)setMapDrag({...mapDrag,moved:true});interactedRef.current=true;setCenter(geoPoint({x:mapDrag.cx-dx,y:mapDrag.cy-dy},zoom));
  };
  const pointerUp=(e:React.PointerEvent<HTMLDivElement>)=>{
    if(markerDrag&&markerDrag.pointerId===e.pointerId){
      const md=markerDrag;const key=pointKey(md.type,md.id);const p=tempPoints[key];setMarkerDrag(null);
      if(md.moved&&p&&onMovePoint){
        setSavingKey(key);
        Promise.resolve(onMovePoint(md.type,md.id,p.lat,p.lng))
          .catch(()=>false)
          .finally(()=>{setSavingKey("");clearTemporaryPoint(md.type,md.id);});
      }else{
        clearTemporaryPoint(md.type,md.id);
      }
      return;
    }
    const was=mapDrag;setMapDrag(null);if(!was)return;if(!was.moved&&placementMode&&onPlace){const r=ref.current?.getBoundingClientRect();if(!r)return;const p=screenToGeo(e.clientX-r.left,e.clientY-r.top);onPlace(p.lat,p.lng);}else if(!was.moved&&!placementMode)onSelect(null);
  };
  const pointerCancel=(e:React.PointerEvent<HTMLDivElement>)=>{
    if(markerDrag&&markerDrag.pointerId===e.pointerId){
      const md=markerDrag;
      setMarkerDrag(null);
      clearTemporaryPoint(md.type,md.id);
      return;
    }
    if(mapDrag&&mapDrag.pointerId===e.pointerId)setMapDrag(null);
  };

  const activeTileUrl=tileProvider==="osm"?osmTileUrl:tileProvider==="custom"?customTileConfig?.url||"":"";
  const ctl:React.CSSProperties={border:"1px solid rgba(148,163,184,.32)",background:"rgba(2,6,23,.90)",color:"#e2e8f0",borderRadius:10,padding:"7px 10px",cursor:"pointer",fontWeight:850,fontSize:11,backdropFilter:"blur(8px)"};

  return <div ref={ref} className="cxGeoPro" style={{height:690,minHeight:520,position:"relative",overflow:"hidden",border:"1px solid #1e293b",borderRadius:18,background:"#dbeafe",touchAction:"none",cursor:placementMode?"crosshair":mapDrag?"grabbing":"grab"}}
    onWheel={e=>{e.preventDefault();const r=ref.current?.getBoundingClientRect();if(!r)return;zoomAt(e.clientX-r.left,e.clientY-r.top,zoom+(e.deltaY<0?1:-1));}}
    onPointerDown={e=>{if(e.button!==0&&e.button!==1)return;const cw=worldPoint(center,zoom);ref.current?.setPointerCapture?.(e.pointerId);setMapDrag({x:e.clientX,y:e.clientY,cx:cw.x,cy:cw.y,moved:false,pointerId:e.pointerId});}}
    onPointerMove={pointerMove} onPointerUp={pointerUp} onPointerCancel={pointerCancel}>

    <div style={{position:"absolute",inset:0,background:"#dbeafe"}}>{activeTileUrl ? tiles.map(t=><img key={t.key} src={activeTileUrl.replace("{z}",String(zoom)).replace("{x}",String(t.tx)).replace("{y}",String(t.ty))} alt="" onError={()=>setTileError(true)} referrerPolicy={tileProvider==="osm"?"origin":undefined} draggable={false} style={{position:"absolute",width:TILE,height:TILE,left:t.x,top:t.y,pointerEvents:"none",userSelect:"none"}}/>) : <div style={{position:"absolute",top:"45%",left:0,right:0,textAlign:"center",color:"#475569",fontWeight:800,pointerEvents:"none"}}>Offline map grid · select a tile provider to load background tiles</div>}</div>

    {tileError&&activeTileUrl?<div style={{position:"absolute",top:62,right:12,zIndex:31,background:"#7f1d1d",color:"#fff",padding:"7px 10px",borderRadius:8,fontSize:11}}>Tiles unavailable; pins remain usable. Select Offline or another provider.</div>:null}

    <svg width={size.w} height={size.h} style={{position:"absolute",inset:0,pointerEvents:"none",overflow:"visible"}}>
      {showLinks&&topologyLinks.filter(l=>l.enabled).map((l,i)=>{const ap=displayLocationPoint(l.from_location_id),bp=displayLocationPoint(l.to_location_id);if(!ap||!bp)return null;const a=toScreen(ap),b=toScreen(bp),dist=haversineMeters(ap,bp);const sel=selectedKey===pointKey("location",l.from_location_id)||selectedKey===pointKey("location",l.to_location_id);return <g key={`loc-${l.id||i}`}><line x1={a.x} y1={a.y} x2={b.x} y2={b.y} stroke={l.derived_from_devices?"#94a3b8":sel?"#0284c7":"#334155"} strokeWidth={l.derived_from_devices?2:sel?5:3} strokeDasharray={l.derived_from_devices?"3 9":"10 7"} opacity={0.82}/>{showDistances?<g transform={`translate(${(a.x+b.x)/2},${(a.y+b.y)/2})`}><rect x={-36} y={-11} width={72} height={21} rx={10} fill="rgba(2,6,23,.88)"/><text y={3} textAnchor="middle" fill="#e2e8f0" fontSize={9} fontWeight={850}>{formatDistance(dist)}</text></g>:null}</g>;})}
      {showLinks&&edges.filter(e=>e.enabled).map((e,i)=>{const da=rawDevByMac.get(norm(e.from)),db=rawDevByMac.get(norm(e.to));if(!da||!db)return null;const ap=displayDevicePoint(e.from),bp=displayDevicePoint(e.to);if(!ap||!bp)return null;const a=deviceScreen(da),b=deviceScreen(db),precise=da.source==="device"&&db.source==="device",dist=precise?haversineMeters(ap,bp):null;const down=String(e.status||"").toLowerCase()==="down",cut=Boolean(e.cut_edge),sel=selectedKey===pointKey("device",e.from)||selectedKey===pointKey("device",e.to);const stroke=down?"#dc2626":cut?"#f59e0b":sel?"#0284c7":"#0f766e";return <g key={`dev-${i}`}><line x1={a.x} y1={a.y} x2={b.x} y2={b.y} stroke={stroke} strokeWidth={sel?4.5:2.6} strokeDasharray={cut?"7 5":undefined} opacity={0.94}/>{showDistances&&dist!=null?<g transform={`translate(${(a.x+b.x)/2},${(a.y+b.y)/2})`}><rect x={-34} y={-10} width={68} height={19} rx={9} fill="rgba(15,23,42,.9)"/><text y={3} textAnchor="middle" fill="#e2e8f0" fontSize={9} fontWeight={850}>{formatDistance(dist)}</text></g>:null}</g>;})}
    </svg>

    {showSites&&locations.map(site=>{const gp=displayLocationPoint(site.id)||site.point,p=toScreen(gp),meta=locMeta.get(site.id),status=site.status||meta?.effective_status||meta?.status||"UNKNOWN",c=statusColor(status),sel=selectedKey===pointKey("location",site.id),dragging=markerDrag?.type==="location"&&markerDrag.id===site.id;return <button key={`site-${site.id}`} type="button" onPointerDown={e=>startMarkerDrag(e,"location",site.id)} onClick={e=>{e.stopPropagation();if(!dragging)onSelect({type:"location",id:site.id});}} style={{position:"absolute",left:p.x-72,top:p.y-24,width:144,height:48,borderRadius:14,border:`${sel?4:2.5}px solid ${sel?"#38bdf8":c}`,background:"rgba(2,6,23,.93)",boxShadow:sel?"0 0 0 5px rgba(56,189,248,.18),0 8px 20px rgba(0,0,0,.35)":"0 7px 18px rgba(0,0,0,.32)",zIndex:sel?14:8,cursor:editPins?"move":"pointer",color:"#f8fafc",padding:"6px 9px",textAlign:"left"}} title={editPins?"Drag site to update coordinates":`${site.name} · ${status}`}>
      <span style={{display:"flex",alignItems:"center",gap:7,fontSize:10,fontWeight:900}}><span style={{width:9,height:9,borderRadius:999,background:c,boxShadow:`0 0 0 3px ${c}26`}}/>{site.name.length>18?site.name.slice(0,18)+"…":site.name}</span><span style={{display:"block",fontSize:8,color:"#94a3b8",marginTop:4}}>{site.counts?`${site.counts.online}/${site.counts.total} online`:status}{savingKey===pointKey("location",site.id)?" · saving…":""}</span>
    </button>;})}

    {showDevices&&devices.map(d=>{const p=deviceScreen(d),mac=norm(d.node.id),sel=selectedKey===pointKey("device",mac),offline=String(d.node.status||d.node.state||"").toLowerCase()==="offline",c=statusColor(d.node.status||d.node.state,d.node.cut),dragging=markerDrag?.type==="device"&&norm(markerDrag.id)===mac;return <button key={`dev-${mac}`} type="button" onPointerDown={e=>startMarkerDrag(e,"device",d.node.id)} onClick={e=>{e.stopPropagation();if(!dragging)onSelect({type:"device",id:d.node.id});}} onDoubleClick={e=>{e.stopPropagation();onOpenDevice(d.node.id);}} style={{position:"absolute",left:p.x-27,top:p.y-27,width:54,height:54,borderRadius:16,border:`${sel?4:offline?4:3}px solid ${sel?"#38bdf8":c}`,background:"rgba(2,6,23,.95)",boxShadow:offline?"0 0 0 6px rgba(239,68,68,.18),0 8px 20px rgba(0,0,0,.4)":sel?"0 0 0 6px rgba(56,189,248,.18)":"0 7px 18px rgba(0,0,0,.35)",display:"grid",placeItems:"center",zIndex:sel?18:offline?16:11,padding:0,cursor:editPins?"move":"pointer"}} title={editPins?"Drag device to create/update its precise pin":`${d.node.name||d.node.id}\n${d.node.ip||""}\n${String(d.node.status||d.node.state||"unknown").toUpperCase()}\n${d.source==="device"?"Precise device pin":"Inherited site pin"}`}>
      <TechIcon kind={resolveNetworkIcon(d.node)} size={34}/>{offline?<span style={{position:"absolute",right:-14,top:-9,background:"#dc2626",color:"white",borderRadius:999,padding:"2px 6px",fontSize:8,fontWeight:950}}>OFFLINE</span>:null}{d.source==="location"?<span style={{position:"absolute",left:-6,bottom:-7,width:15,height:15,borderRadius:999,background:"#0f172a",border:"1px solid #64748b",color:"#cbd5e1",fontSize:8,display:"grid",placeItems:"center"}}>S</span>:null}{savingKey===pointKey("device",d.node.id)?<span style={{position:"absolute",inset:-3,borderRadius:18,border:"2px dashed #38bdf8"}}/>:null}
    </button>;})}

    <div style={{position:"absolute",top:12,left:12,zIndex:30,display:"flex",gap:7,flexWrap:"wrap",maxWidth:"calc(100% - 24px)"}}>
      <button style={ctl} onClick={e=>{e.stopPropagation();zoomAt(size.w/2,size.h/2,zoom+1)}}>+</button><button style={ctl} onClick={e=>{e.stopPropagation();zoomAt(size.w/2,size.h/2,zoom-1)}}>−</button><button style={ctl} onClick={e=>{e.stopPropagation();fitAll()}}>Fit</button>
      {canEdit ? <button style={{...ctl,background:editPins?"rgba(190,24,93,.9)":ctl.background,borderColor:editPins?"#fb7185":undefined}} onClick={e=>{e.stopPropagation();setEditPins(v=>!v)}}>{editPins?"Done moving pins":"Move pins"}</button> : null}
      <label style={{...ctl}}>Tiles <select aria-label="Tile provider" value={tileProvider} onChange={e=>{setTileError(false);setTileProvider(e.target.value as "offline"|"osm"|"custom");}} style={{background:"#0b1220",color:"#e2e8f0",marginLeft:5}}><option value="offline">Offline</option><option value="osm">OpenStreetMap (external)</option>{customTileConfig?.url?<option value="custom">Organization provider</option>:null}</select></label>
      <button style={{...ctl,background:showSites?"rgba(3,105,161,.9)":ctl.background}} onClick={e=>{e.stopPropagation();setShowSites(v=>!v)}}>Sites</button><button style={{...ctl,background:showDevices?"rgba(3,105,161,.9)":ctl.background}} onClick={e=>{e.stopPropagation();setShowDevices(v=>!v)}}>Devices</button><button style={{...ctl,background:showLinks?"rgba(3,105,161,.9)":ctl.background}} onClick={e=>{e.stopPropagation();setShowLinks(v=>!v)}}>Links</button><button style={{...ctl,background:showDistances?"rgba(3,105,161,.9)":ctl.background}} onClick={e=>{e.stopPropagation();setShowDistances(v=>!v)}}>Distances</button>
    </div>

    {canEdit&&editPins?<div style={{position:"absolute",top:58,left:12,zIndex:28,background:"rgba(127,29,29,.88)",border:"1px solid #ef4444",color:"#fee2e2",padding:"7px 10px",borderRadius:10,fontSize:10,fontWeight:850}}>MOVE PINS mode · drag a SITE or device. Dragging an inherited device creates a precise device override.</div>:null}
    {canEdit&&placementMode?<div style={{position:"absolute",top:58,left:"50%",transform:"translateX(-50%)",zIndex:29,background:"rgba(2,6,23,.94)",border:"1px solid #38bdf8",color:"#e0f2fe",borderRadius:999,padding:"8px 14px",fontSize:11,fontWeight:900}}>Click the map to place: {placementMode.label}</div>:null}

    <div style={{position:"absolute",right:10,bottom:8,zIndex:30,background:"rgba(255,255,255,.92)",color:"#334155",padding:"3px 7px",borderRadius:6,fontSize:10}}>{tileProvider==="osm"?<span>© <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noreferrer" style={{color:"#0369a1"}}>OpenStreetMap contributors</a></span>:tileProvider==="custom"?customTileConfig?.attribution||"Configured tile provider":"No external tiles"}</div>
    {!allPoints.length?<div style={{position:"absolute",inset:0,display:"grid",placeItems:"center",pointerEvents:"none",zIndex:20}}><div style={{background:"rgba(2,6,23,.93)",color:"#e2e8f0",border:"1px solid #334155",borderRadius:16,padding:"18px 22px",maxWidth:460,textAlign:"center",boxShadow:"0 16px 40px rgba(2,6,23,.38)"}}><div style={{fontWeight:950,fontSize:16}}>Geo workspace ready</div><div style={{color:"#94a3b8",marginTop:7,fontSize:12,lineHeight:1.6}}>Pin each Location first. Devices inherit that site automatically. Enable <b>Move pins</b> to drag sites or create precise radio/tower positions.</div></div></div>:null}
  </div>;
}
