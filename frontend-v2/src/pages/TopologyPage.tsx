import { useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { createPortal } from "react-dom";
import { useLocation } from "react-router-dom";
import { DeviceTopologyEditor } from "../components/DeviceTopologyEditor";
import { BranchOutagePanel } from "../components/BranchOutagePanel";
import {
  addTopologyLink,
  deleteTopologyLink,
  fetchTopologyLinks,
  fetchTopologyLocationDevices,
  fetchTopologyLocationTrace,
  fetchTopologyLocationTimeline,
  fetchTopologyTree,
  type LocationNode,
  type TopologyLocationDevice,
  type TopologyTraceStep,
  type TopologyLocationTimelinePoint,
  type TopologyLink,
  updateTopologyLink,
} from "../api/topology.z4";

type PingTimelinePoint = {
  at: string;
  confidence: number;
  state: string;
  avgLatency: number;
  lossRate: number;
};

type FlatLocation = { id: string; name: string; depth: number };

const STALE_DATA_SEC = 120; // 2 minutes

function formatAgeSec(age?: number): string {
  if (typeof age !== "number" || !Number.isFinite(age) || age < 0) return "No data";
  if (age < 60) return `${Math.round(age)}s ago`;
  const mins = Math.floor(age / 60);
  const secs = Math.round(age % 60);
  if (mins < 60) return `${mins}m ${secs}s ago`;
  const hrs = Math.floor(mins / 60);
  const m2 = mins % 60;
  return `${hrs}h ${m2}m ago`;
}

function dataFreshnessBadge(ageSec?: number) {
  const isUnknown = typeof ageSec !== "number" || !Number.isFinite(ageSec) || ageSec < 0;
  const isStale = !isUnknown && ageSec > STALE_DATA_SEC;
  const bg = isUnknown ? "#334155" : isStale ? "#f59e0b" : "#16a34a";
  const label = isUnknown ? "UNKNOWN" : isStale ? "STALE" : "FRESH";
  const title = isUnknown ? "No monitoring data received yet" : `Last monitoring data is ${formatAgeSec(ageSec)}`;
  return (
    <span
      style={{
        display: "inline-block",
        padding: "2px 8px",
        borderRadius: 999,
        background: bg,
        color: "#fff",
        fontSize: 12,
        fontWeight: 800,
      }}
      title={title}
    >
      {label}: {formatAgeSec(ageSec)}
    </span>
  );
}

function buildParentIndex(nodes: LocationNode[]): Record<string, string> {
  const parentById: Record<string, string> = {};
  const walk = (ns: LocationNode[], parentId: string | null) => {
    for (const n of ns) {
      if (parentId) parentById[n.id] = parentId;
      if (Array.isArray(n.children) && n.children.length) walk(n.children, n.id);
    }
  };
  walk(nodes, null);
  return parentById;
}

function flattenTree(nodes: LocationNode[]): FlatLocation[] {
  const out: FlatLocation[] = [];
  const walk = (ns: LocationNode[]) => {
    for (const n of ns) {
      out.push({ id: n.id, name: n.name, depth: n.depth });
      if (Array.isArray(n.children) && n.children.length) walk(n.children);
    }
  };
  walk(nodes);
  return out;
}

function buildNodeIndex(nodes: LocationNode[]): Record<string, LocationNode> {
  const out: Record<string, LocationNode> = {};
  const walk = (ns: LocationNode[]) => {
    for (const n of ns) {
      out[n.id] = n;
      if (Array.isArray(n.children) && n.children.length) walk(n.children);
    }
  };
  walk(nodes);
  return out;
}

function statusBadge(status?: string, cause?: string) {
  const st = (status || "UNKNOWN").toUpperCase();
  const cs = (cause || "").toUpperCase();

  let bg = "#334155"; // slate
  if (st === "ONLINE") bg = "#16a34a";
	else if (st === "MONITORING_ISSUE") bg = "#f59e0b";
	else if (st === "FLAPPING") bg = "#eab308";
  else if (st === "ONLINE_WARNING") bg = "#f59e0b";
  else if (st === "DEGRADED") bg = "#f97316";
  else if (st === "AT_RISK") bg = "#fb7185";
  else if (st === "LIKELY_OFFLINE") bg = "#ef4444";
  else if (st === "OFFLINE") bg = "#dc2626";
  else if (st === "UNREACHABLE_UPSTREAM") bg = "#7c3aed";

	const label = st === "UNREACHABLE_UPSTREAM" ? "UNREACHABLE" : st === "MONITORING_ISSUE" ? "MONITORING" : st;
  const sub = cs && cs !== "NONE" ? ` (${cs})` : "";
  return (
    <span
      style={{
        display: "inline-block",
        padding: "2px 8px",
        borderRadius: 999,
        background: bg,
        color: "#fff",
        fontSize: 12,
        fontWeight: 700,
      }}
      title={st + (cs ? ` / ${cs}` : "")}
    >
      {label}
      {sub}
    </span>
  );
}

function smallBtnStyle(primary = false): CSSProperties {
  return {
    padding: "8px 10px",
    borderRadius: 10,
    border: primary ? "1px solid #2563eb" : "1px solid #334155",
    background: primary ? "#2563eb" : "#0b1220",
    color: "#fff",
    cursor: "pointer",
    fontWeight: 700,
    fontSize: 12,
  };
}

function cardStyle(): CSSProperties {
  return {
    background: "#0b1220",
    border: "1px solid #1f2937",
    borderRadius: 12,
    padding: 14,
  };
}

function TreeNode({
  node,
  expanded,
  toggle,
  select,
  selectedId,
  filter,
}: {
  node: LocationNode;
  expanded: Set<string>;
  toggle: (id: string) => void;
  select: (id: string) => void;
  selectedId: string;
  filter: string;
}) {
  const isExpanded = expanded.has(node.id);
  const hasChildren = (node.children || []).length > 0;
  const isSelected = selectedId === node.id;

  const match = !filter || node.name.toLowerCase().includes(filter.toLowerCase());
  const childMatches = useMemo(() => {
    if (!filter) return true;
    const f = filter.toLowerCase();
    const walk = (ns: LocationNode[]): boolean => {
      for (const n of ns) {
        if (n.name.toLowerCase().includes(f)) return true;
        if (n.children?.length && walk(n.children)) return true;
      }
      return false;
    };
    return walk(node.children || []);
  }, [filter, node.children]);

  if (!match && !childMatches) return null;

  return (
    <div style={{ marginLeft: node.depth * 10 }}>
      <div
        style={{
          display: "flex",
          alignItems: "center",
          gap: 8,
          padding: "6px 8px",
          borderRadius: 10,
          background: isSelected ? "#0f2a52" : "transparent",
          cursor: "pointer",
        }}
        onClick={() => select(node.id)}
      >
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            if (hasChildren) toggle(node.id);
          }}
          style={{
            width: 26,
            height: 26,
            borderRadius: 8,
            border: "1px solid #334155",
            background: "#0b1220",
            color: "#fff",
            cursor: hasChildren ? "pointer" : "default",
            opacity: hasChildren ? 1 : 0.4,
          }}
          title={hasChildren ? (isExpanded ? "Collapse" : "Expand") : "No children"}
        >
          {hasChildren ? (isExpanded ? "−" : "+") : "•"}
        </button>

        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
            <span style={{ fontWeight: 800, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" }}>
              {node.name}
            </span>
            {statusBadge(node.status, node.cause)}
          </div>
          <div style={{ marginTop: 2, fontSize: 12, color: "#94a3b8", display: "flex", gap: 12 }}>
            <span>ID: {node.id}</span>
            {node.counts ? (
              <span>
                {node.counts.online}/{node.counts.total} online
              </span>
            ) : null}
          </div>
        </div>
      </div>

      {hasChildren && isExpanded ? (
        <div style={{ marginTop: 6 }}>
          {(node.children || []).map((c) => (
            <TreeNode
              key={c.id}
              node={c}
              expanded={expanded}
              toggle={toggle}
              select={select}
	          selectedId={selectedId}
              filter={filter}
            />
          ))}
        </div>
      ) : null}
    </div>
  );
}

export function TopologyPage() {
  const route = useLocation();
  const [tree, setTree] = useState<LocationNode[]>([]);
  const [links, setLinks] = useState<TopologyLink[]>([]);
  const [devices, setDevices] = useState<TopologyLocationDevice[]>([]);
  const [deviceByLocation, setDeviceByLocation] = useState<Record<string, TopologyLocationDevice[]>>({});

  const [trace, setTrace] = useState<TopologyTraceStep[]>([]);
  const [filter, setFilter] = useState("");
  const [selectedId, setSelectedId] = useState<string>("");
  const [expanded, setExpanded] = useState<Set<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  // Sprint 3: quick timeline (from ping monitor)
  const [timelineOpen, setTimelineOpen] = useState(false);
  const [timelineDevice, setTimelineDevice] = useState<TopologyLocationDevice | null>(null);
  const [timelinePoints, setTimelinePoints] = useState<PingTimelinePoint[]>([]);

  // Sprint 6: Evidence panel (Why?)
  const [whyOpen, setWhyOpen] = useState(false);
  const [whyDevice, setWhyDevice] = useState<TopologyLocationDevice | null>(null);

  // Link editor state
  const [addOpen, setAddOpen] = useState(false);
  const [editLinkId, setEditLinkId] = useState<string>("");
  const [fromId, setFromId] = useState<string>("");
  const [toId, setToId] = useState("");
  const [priority, setPriority] = useState(1);
  const [enabled, setEnabled] = useState(true);
  const [upstreamMac, setUpstreamMac] = useState<string>("");
  const [downstreamMac, setDownstreamMac] = useState<string>("");
  const [showAllDevices, setShowAllDevices] = useState(false);
  const [deepLinkSelected, setDeepLinkSelected] = useState(false);
  const [deepLinkWhyOpened, setDeepLinkWhyOpened] = useState(false);

  // Guardrails: link deletion confirmation + impact preview (Phase 1.2)
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteLink, setDeleteLink] = useState<TopologyLink | null>(null);
  const [deleteAck, setDeleteAck] = useState(false);
  const [deleteImpact, setDeleteImpact] = useState<{
    childId: string;
    childName: string;
    parentId: string;
    parentName: string;
    affectedLocations: number; // includes child + descendants
    affectedLinks: number; // outbound links under child
    enabled: boolean;
  } | null>(null);


  const deepLink = useMemo(() => {
    const params = new URLSearchParams(route.search || "");
    return {
      loc: (params.get("loc") || "").trim(),
      mac: (params.get("mac") || "").trim(),
    };
  }, [route.search]);

  useEffect(() => {
    // Whenever the URL deep-link changes, allow re-application.
    setDeepLinkSelected(false);
    setDeepLinkWhyOpened(false);
  }, [deepLink.loc, deepLink.mac]);


  const flatLocations = useMemo(() => flattenTree(tree), [tree]);
  const nodeIndex = useMemo(() => buildNodeIndex(tree), [tree]);
  const locationNames = useMemo(() => Object.fromEntries(flatLocations.map((loc) => [loc.id, loc.name])), [flatLocations]);
  const parentById = useMemo(() => buildParentIndex(tree), [tree]);

  const countSubtreeLocations = (rootId: string): number => {
    const n = nodeIndex[rootId];
    if (!n) return 0;
    const walk = (x: LocationNode): number => {
      let total = 1;
      if (Array.isArray(x.children)) {
        for (const c of x.children) total += walk(c);
      }
      return total;
    };
    return walk(n);
  };

  const countOutboundLinksFrom = (locationId: string): number => {
    return links.filter((l) => l.from_location_id === locationId).length;
  };


  useEffect(() => {
    // Preload devices for the current link endpoints when link editor is open.
    if (!addOpen) return;
    const targets = Array.from(new Set([fromId, toId].filter(Boolean)));
    (async () => {
      for (const lid of targets) {
        await ensureLocationDevices(lid);
      }
      if (showAllDevices) {
        // Best-effort preload: fetch devices for all locations (cached) so the global dropdown can be used.
        await Promise.all(flatLocations.map((l) => ensureLocationDevices(l.id)));
      }
    })();
  }, [addOpen, fromId, toId, showAllDevices, flatLocations]);


  const locationNameById = useMemo(() => {
    const m: Record<string, string> = {};
    for (const l of flatLocations) m[l.id] = l.name;
    return m;
  }, [flatLocations]);

  const selectedPath = useMemo(() => {
    if (!selectedId) return [];
    const parts: string[] = [];
    let cur: string | undefined = selectedId;
    while (cur) {
      parts.unshift(locationNameById[cur] || cur);
      cur = parentById[cur];
    }
    return parts;
  }, [selectedId, locationNameById, parentById]);



  const deviceLabelByMac = useMemo(() => {
    const m: Record<string, string> = {};
    for (const [lid, devs] of Object.entries(deviceByLocation)) {
      const lname = locationNameById[lid] || lid;
      for (const d of devs) {
        if (!m[d.mac]) {
          const n = d.name || "(no name)";
          m[d.mac] = `${lname} • ${n} — ${d.mac}`;
        }
      }
    }
    return m;
  }, [deviceByLocation, locationNameById]);



  const linkDeviceOptions = useMemo(() => {
    const fromLid = fromId;
    const shortlistIds = Array.from(new Set([fromLid, toId].filter(Boolean)));
    const ids = showAllDevices ? flatLocations.map((l) => l.id) : shortlistIds;

    const seen = new Set<string>();
    const out: Array<{ mac: string; name: string; locationName: string }> = [];
    for (const lid of ids) {
      const arr = deviceByLocation[lid] || [];
      for (const d of arr) {
        if (!d?.mac) continue;
        if (seen.has(d.mac)) continue;
        seen.add(d.mac);
        out.push({
          mac: d.mac,
          name: d.name || d.mac,
          locationName: locationNameById[lid] || "unknown",
        });
      }
    }
    return out;
  }, [deviceByLocation, fromId, toId, showAllDevices, flatLocations, locationNameById]);

  const selectedLocation = useMemo(
    () => flatLocations.find((x) => x.id === selectedId) || null,
    [flatLocations, selectedId]
  );
  // Sprint 3: Location timeline (aggregated)
  const [locTimelineOpen, setLocTimelineOpen] = useState(false);
  const [locTimelinePoints, setLocTimelinePoints] = useState<TopologyLocationTimelinePoint[]>([]);
  const [locTimelineErr, setLocTimelineErr] = useState("");
  const busyRef = useRef(busy);
  busyRef.current = busy;

  useEffect(() => {
    if (!addOpen && !deleteOpen && !whyOpen && !timelineOpen && !locTimelineOpen) return;
    const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const focusable = 'button:not([disabled]), select:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex="-1"])';
    const timer = window.setTimeout(() => document.querySelector<HTMLElement>(`.cxTopologyBackdrop .cxTopologyDialog`)?.querySelector<HTMLElement>(focusable)?.focus(), 0);
    const onKeyDown = (event: KeyboardEvent) => {
      const panel = document.querySelector<HTMLElement>(`.cxTopologyBackdrop .cxTopologyDialog`);
      if (!panel) return;
      if (event.key === "Escape" && !busyRef.current) {
        event.preventDefault();
        if (deleteOpen) { setDeleteOpen(false); setDeleteLink(null); setDeleteImpact(null); setDeleteAck(false); }
        else if (addOpen) { setAddOpen(false); setEditLinkId(""); }
        else if (whyOpen) setWhyOpen(false);
        else if (timelineOpen) setTimelineOpen(false);
        else setLocTimelineOpen(false);
      }
      if (event.key !== "Tab") return;
      const items = Array.from(panel.querySelectorAll<HTMLElement>(focusable));
      if (!items.length) { event.preventDefault(); panel.focus(); return; }
      if (event.shiftKey && document.activeElement === items[0]) { event.preventDefault(); items[items.length - 1].focus(); }
      else if (!event.shiftKey && document.activeElement === items[items.length - 1]) { event.preventDefault(); items[0].focus(); }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("keydown", onKeyDown);
      document.body.style.overflow = previousOverflow;
      previousFocus?.focus();
    };
  }, [addOpen, deleteOpen, whyOpen, timelineOpen, locTimelineOpen]);

  const selectedNode = useMemo(() => (selectedId ? nodeIndex[selectedId] || null : null), [nodeIndex, selectedId]);

  const inboundLinks = useMemo(
    () => links.filter((l) => l.to_location_id === selectedId).sort((a, b) => a.priority - b.priority),
    [links, selectedId]
  );
  const outboundLinks = useMemo(
    () => links.filter((l) => l.from_location_id === selectedId).sort((a, b) => a.priority - b.priority),
    [links, selectedId]
  );


  const copyToClipboard = async (value: string) => {
    try {
      if (navigator?.clipboard?.writeText) {
        await navigator.clipboard.writeText(value);
        return;
      }
    } catch {
      // ignore
    }
    try {
      const ta = document.createElement('textarea');
      ta.value = value;
      ta.style.position = 'fixed';
      ta.style.left = '-9999px';
      document.body.appendChild(ta);
      ta.focus();
      ta.select();
      document.execCommand('copy');
      document.body.removeChild(ta);
    } catch {
      // ignore
    }
  };

  const refresh = async () => {
    setBusy(true);
    setError("");
    try {
      const [t, l] = await Promise.all([fetchTopologyTree(), fetchTopologyLinks()]);
      setTree(t);
      setLinks(l);

      // Auto-select first node if none selected.
      if (!selectedId) {
        const first = flattenTree(t)[0];
        if (first) setSelectedId(first.id);
      }
    } catch (e: any) {
      setError(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  };

  const expandAncestorsFor = (locationId: string) => {
    if (!locationId) return;
    setExpanded((prev) => {
      const next = new Set(prev);
      let cur = parentById[locationId];
      while (cur) {
        next.add(cur);
        cur = parentById[cur];
      }
      return next;
    });
  };

  const selectFromDeepLink = (locationId: string) => {
    if (!locationId) return;
    if (!nodeIndex[locationId]) return;
    setSelectedId(locationId);
    expandAncestorsFor(locationId);
  };

  const resolveLocationByMac = async (mac: string): Promise<string | null> => {
    const want = (mac || "").trim().toLowerCase();
    if (!want) return null;

    // First: try already-cached locations.
    for (const [lid, devs] of Object.entries(deviceByLocation)) {
      if ((devs || []).some((d) => (d.mac || "").toLowerCase() === want)) return lid;
    }

    // Then: bounded scan through locations (best-effort) until found.
    const MAX_LOCATIONS_TO_SCAN = 80;
    for (const l of flatLocations.slice(0, MAX_LOCATIONS_TO_SCAN)) {
      try {
        const devs = await ensureLocationDevices(l.id);
        if ((devs || []).some((d) => (d.mac || "").toLowerCase() === want)) return l.id;
      } catch {
        // ignore; keep searching
      }
    }
    return null;
  };


  const ensureLocationDevices = async (locationId: string): Promise<TopologyLocationDevice[]> => {
    if (!locationId) return [];
    const cached = deviceByLocation[locationId];
    if (cached) return cached;
    const d = await fetchTopologyLocationDevices(locationId);
    setDeviceByLocation((prev) => ({ ...prev, [locationId]: d }));
    return d;
  };

  const refreshIntel = async (locationId: string) => {
    if (!locationId) {
      setDevices([]);
      setTrace([]);
      return;
    }
    try {
      const [d, t] = await Promise.all([
        fetchTopologyLocationDevices(locationId),
        fetchTopologyLocationTrace(locationId),
      ]);
      setDevices(d);
      setDeviceByLocation((prev) => ({ ...prev, [locationId]: d }));
      setTrace(t);
    } catch (e: any) {
      // Do not break the whole page if intel endpoints fail; show error banner.
      setError(String(e?.message || e));
    }
  };

  const refreshPingFromTrusted = async () => {
    try {
      // Best-effort: keep Ping meta aligned with Trusted changes.
      await fetch("/api/ping/devices/refresh_from_trusted", { method: "POST" });
    } catch {
      // Ignore. Topology should remain usable even if ping refresh fails.
    }
  };

  const openTimeline = async (d: TopologyLocationDevice) => {
    setTimelineDevice(d);
    setTimelineOpen(true);
    setTimelinePoints([]);
    try {
      const res = await fetch(`/api/ping/monitor/timeline?deviceId=${encodeURIComponent(d.mac)}`);
      if (!res.ok) return;
      const json = await res.json();
      if (Array.isArray(json)) {
        // Keep last 120 points max for UI responsiveness.
        setTimelinePoints((json as PingTimelinePoint[]).slice(-120));
      }
    } catch {
      // Ignore errors; timeline is optional.
    }
  };

  const openWhy = (d: TopologyLocationDevice) => {
    setWhyDevice(d);
    setWhyOpen(true);
  };

  const openLocationTimeline = async () => {
    if (!selectedId) return;
    setLocTimelineOpen(true);
    setLocTimelineErr("");
    setLocTimelinePoints([]);
    try {
      const pts = await fetchTopologyLocationTimeline(selectedId, 24, 300);
      setLocTimelinePoints(pts.slice(-144));
    } catch (e: any) {
      setLocTimelineErr(String(e?.message || e));
    }
  };

  useEffect(() => {
    void refresh();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (deepLinkSelected) return;
    if (!tree || tree.length === 0) return;

    if (deepLink.loc) {
      selectFromDeepLink(deepLink.loc);
      setDeepLinkSelected(true);
      return;
    }

    if (deepLink.mac) {
      (async () => {
        const lid = await resolveLocationByMac(deepLink.mac);
        if (lid) selectFromDeepLink(lid);
        setDeepLinkSelected(true);
      })();
    }
  }, [deepLink.loc, deepLink.mac, deepLinkSelected, tree, nodeIndex, flatLocations]);

  useEffect(() => {





    void refreshIntel(selectedId);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId]);

  useEffect(() => {
    if (deepLinkWhyOpened) return;
    const want = (deepLink.mac || "").trim().toLowerCase();
    if (!want) return;
    if (!devices || devices.length === 0) return;

    const match = devices.find((d) => (d.mac || "").toLowerCase() === want) || null;
    if (match) {
      openWhy(match);
    }
    setDeepLinkWhyOpened(true);
  }, [deepLink.mac, deepLinkWhyOpened, devices]);

  const toggleExpand = (id: string) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const expandAll = () => {
    const all = new Set<string>();
    const walk = (ns: LocationNode[]) => {
      for (const n of ns) {
        if (n.children && n.children.length) all.add(n.id);
        if (n.children && n.children.length) walk(n.children);
      }
    };
    walk(tree);
    setExpanded(all);
  };

  const collapseAll = () => setExpanded(new Set());

  const startAddLink = () => {
    if (!selectedId) return;
    setError("");
    setEditLinkId("");
    setFromId(selectedId);
    setToId("");
    setPriority(1);
    setEnabled(true);
    setUpstreamMac("");
    setDownstreamMac("");
    setShowAllDevices(false);
    setAddOpen(true);
  };


const startEditLink = (l: TopologyLink) => {
  setError("");
  setEditLinkId(l.id);
  setFromId(l.from_location_id);
  setToId(l.to_location_id);
  setPriority(l.priority);
  setEnabled(!!l.enabled);
  setUpstreamMac(l.upstream_device_mac || "");
  setDownstreamMac(l.downstream_device_mac || "");
  setShowAllDevices(false);
  setAddOpen(true);
};

  const saveLink = async () => {
  if (!fromId || !toId || fromId === toId) return;
  setBusy(true);
  setError("");
  try {
    const body = {
      id: editLinkId || undefined,
      from_location_id: fromId,
      to_location_id: toId,
      priority,
      enabled,
      upstream_device_mac: upstreamMac || undefined,
      downstream_device_mac: downstreamMac || undefined,
    };
    if (editLinkId) {
      await updateTopologyLink(body);
    } else {
      await addTopologyLink(body);
    }
    setAddOpen(false);
    setEditLinkId("");

    // Keep ping meta aligned; safe no-op if ping is stopped.
    await refreshPingFromTrusted();
    await refresh();
  } catch (e: any) {
    setError(String(e?.message || e));
  } finally {
    setBusy(false);
  }
};


  const toggleLinkEnabled = async (l: TopologyLink, nextEnabled: boolean) => {
    setBusy(true);
    setError("");
    try {
      await updateTopologyLink({
        id: l.id,
        from_location_id: l.from_location_id,
        to_location_id: l.to_location_id,
        priority: l.priority,
        enabled: nextEnabled,
        upstream_device_mac: l.upstream_device_mac || undefined,
        downstream_device_mac: l.downstream_device_mac || undefined,
      });

      await refreshPingFromTrusted();
      await refresh();
    } catch (e: any) {
      setError(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  };

  const changeLinkPriority = async (l: TopologyLink, nextPriority: number) => {
    if (!Number.isFinite(nextPriority) || nextPriority < 0) return;
    setBusy(true);
    setError("");
    try {
      await updateTopologyLink({
        id: l.id,
        from_location_id: l.from_location_id,
        to_location_id: l.to_location_id,
        priority: nextPriority,
        enabled: l.enabled,
        upstream_device_mac: l.upstream_device_mac || undefined,
        downstream_device_mac: l.downstream_device_mac || undefined,
      });

      await refreshPingFromTrusted();
      await refresh();
    } catch (e: any) {
      setError(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  };

  const requestRemoveLink = (l: TopologyLink) => {
    setError("");
    const childId = l.to_location_id;
    const parentId = l.from_location_id;
    const childName = locationNameById[childId] || childId;
    const parentName = locationNameById[parentId] || parentId;

    const affectedLocations = countSubtreeLocations(childId) || 1;
    const affectedLinks = countOutboundLinksFrom(childId);

    setDeleteLink(l);
    setDeleteAck(false);
    setDeleteImpact({
      childId,
      childName,
      parentId,
      parentName,
      affectedLocations,
      affectedLinks,
      enabled: !!l.enabled,
    });
    setDeleteOpen(true);
  };

  const confirmRemoveLink = async () => {
    if (!deleteLink) return;
    setBusy(true);
    setError("");
    try {
      await deleteTopologyLink(deleteLink.id);

      setDeleteOpen(false);
      setDeleteLink(null);
      setDeleteImpact(null);
      setDeleteAck(false);

      await refreshPingFromTrusted();
      await refresh();
    } catch (e: any) {
      setError(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  };


  return (
    <div className="trustedPage" style={{ color: "#e5e7eb" }}>
      <div style={{ display: "flex", alignItems: "flex-end", justifyContent: "space-between", marginBottom: 12, gap: 12, flexWrap: "wrap" }}>
        <div>
          <div className="dashTitle3d" style={{ margin: 0 }}>
            Topology
          </div>
          <div style={{ opacity: 0.75, marginTop: 6, maxWidth: 820 }}>
            Location tree with upstream propagation.
          </div>
        </div>
        <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
          <input
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            placeholder="Search locations..."
            style={{
              width: 260,
              padding: "8px 10px",
              borderRadius: 10,
              border: "1px solid #334155",
              background: "#0b1220",
              color: "#fff",
            }}
          />
          <button type="button" style={smallBtnStyle(false)} onClick={expandAll} disabled={busy}>
            Expand All
          </button>
          <button type="button" style={smallBtnStyle(false)} onClick={collapseAll} disabled={busy}>
            Collapse All
          </button>
          <button type="button" style={smallBtnStyle(true)} onClick={refresh} disabled={busy}>
            {busy ? "Loading..." : "Refresh"}
          </button>
        </div>
      </div>

      {error ? (
        <div
          style={{
            marginBottom: 12,
            padding: 10,
            borderRadius: 10,
            border: "1px solid #7f1d1d",
            background: "#1f0b0b",
            color: "#fecaca",
            fontWeight: 600,
          }}
        >
          {error}
        </div>
      ) : null}

      <BranchOutagePanel locationNames={locationNames} focusedMAC={deepLink.mac} />
      <div className="cxTopologySplit">
        {/* Tree */}
        <div style={cardStyle()}>
          <div style={{ fontWeight: 800, marginBottom: 10 }}>Locations</div>
          {tree.length === 0 ? (
            <div style={{ color: "#94a3b8" }}>No locations tree available.</div>
          ) : (
            <div style={{ maxHeight: "calc(100vh - 210px)", overflow: "auto", paddingRight: 6 }}>
              {tree.map((n) => (
                <TreeNode
                  key={n.id}
                  node={n}
                  expanded={expanded}
                  toggle={toggleExpand}
                  select={setSelectedId}
                  selectedId={selectedId}
                  filter={filter}
                />
              ))}
            </div>
          )}
        </div>

        {/* Details */}
        <div style={cardStyle()}>
          <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
            <div>
              <div style={{ fontWeight: 900, fontSize: 16 }}>Details</div>
              <div style={{ color: "#94a3b8", fontSize: 12, marginTop: 2 }}>
                {selectedLocation ? selectedLocation.name : "Select a location"}
              </div>
            </div>
            <button type="button" style={smallBtnStyle(true)} onClick={startAddLink} disabled={busy || !selectedId}>
              Add Link
            </button>
          </div>

          <div style={{ marginTop: 12, display: "grid", gap: 10 }}>
            {selectedId && <DeviceTopologyEditor key={selectedId} locationId={selectedId} focusMac={deepLink.mac} />}
            <div style={{ padding: 10, borderRadius: 12, border: "1px solid #1f2937", background: "#0a1020" }}>
              <div style={{ fontWeight: 900, fontSize: 16 }}>{selectedLocation ? selectedLocation.name : "—"}</div>
              <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
                Path: {selectedPath.length ? selectedPath.join(" / ") : "—"}
              </div>
              <details style={{ marginTop: 10 }}>
                <summary style={{ cursor: "pointer", fontSize: 12, color: "#94a3b8" }}>Technical details</summary>
                <div style={{ marginTop: 8, display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8 }}>
                  <div style={{ fontSize: 12, color: "#94a3b8" }}>Location ID</div>
                  <button
                    type="button"
                    style={smallBtnStyle(false)}
                    onClick={() => selectedId && copyToClipboard(selectedId)}
                    disabled={!selectedId}
                    title="Copy location id"
                  >
                    Copy
                  </button>
                </div>
                <div style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace", marginTop: 6, fontSize: 12 }}>
                  {selectedId || "—"}
                </div>
              </details>
            </div>

            {/* Explainable health */}
            <div style={{ padding: 10, borderRadius: 12, border: "1px solid #1f2937", background: "#0a1020" }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                <div>
                  <div style={{ fontWeight: 800 }}>Health</div>
                  <div style={{ fontSize: 12, color: "#94a3b8" }}>Effective / Local / Uplink breakdown.</div>
                </div>
                <div style={{ display: "flex", gap: 8 }}>
                  <button type="button" style={smallBtnStyle(false)} onClick={openLocationTimeline} disabled={busy || !selectedId}>
                    Location Timeline
                  </button>
                <button
                  type="button"
                  style={smallBtnStyle(false)}
                  onClick={() => refreshIntel(selectedId)}
                  disabled={busy || !selectedId}
                >
                  Reload
                </button>
                </div>
              </div>

              <div style={{ marginTop: 10, display: "grid", gap: 8 }}>
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                  <span style={{ color: "#94a3b8", fontSize: 12 }}>Effective</span>
                  {statusBadge(selectedNode?.effective_status || selectedNode?.status, selectedNode?.cause)}
                </div>
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                  <span style={{ color: "#94a3b8", fontSize: 12 }}>Local</span>
                  {statusBadge(selectedNode?.local_status, "")}
                </div>
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                  <span style={{ color: "#94a3b8", fontSize: 12 }}>Uplink</span>
                  {statusBadge(selectedNode?.uplink_status, "")}
                </div>
                {selectedNode?.cause_device_id ? (
                  <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
                    Cause device: <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{selectedNode.cause_device_id}</span>
                  </div>
                ) : null}
                {selectedNode?.counts ? (
                  <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
                    {selectedNode.counts.online}/{selectedNode.counts.total} online
                  </div>
                ) : null}
              </div>
            </div>

            {/* Devices */}
            <div style={{ padding: 10, borderRadius: 12, border: "1px solid #1f2937", background: "#0a1020" }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                <div>
                  <div style={{ fontWeight: 800 }}>Devices</div>
                  <div style={{ fontSize: 12, color: "#94a3b8" }}>Devices assigned to this location group.</div>
                </div>
                <div style={{ fontSize: 12, color: "#94a3b8" }}>{devices.length}</div>
              </div>

              {devices.length === 0 ? (
                <div style={{ marginTop: 8, color: "#94a3b8" }}>No devices in this location.</div>
              ) : (
                <div style={{ marginTop: 8, display: "grid", gap: 8 }}>
                  {devices.map((d) => (
                    <div key={d.mac} style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 8 }}>
                      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
	                        <div style={{ fontWeight: 800, fontSize: 13 }}>{d.name || "(no name)"}</div>
	                        <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
	                          {statusBadge(d.state || "UNKNOWN", "")}
	                          {dataFreshnessBadge(d.data_age_sec)}
	                          <button type="button" style={smallBtnStyle(false)} onClick={() => openWhy(d)}>
	                            Why?
	                          </button>
	                          <button type="button" style={smallBtnStyle(false)} onClick={() => openTimeline(d)}>
	                            Timeline
	                          </button>
	                        </div>
                      </div>
                      <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8", display: "grid", gap: 2 }}>
                        <div>
                          MAC: <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{d.mac}</span>
                        </div>
                        <div>IPv4: {d.ipv4 || "—"}</div>
                        {typeof d.avg_latency_ms === "number" ? <div>Avg RTT: {d.avg_latency_ms.toFixed(1)} ms</div> : null}
                        {typeof d.loss_rate === "number" ? <div>Loss: {(d.loss_rate * 100).toFixed(1)}%</div> : null}
                        {typeof d.confidence === "number" ? <div>Confidence: {d.confidence}</div> : null}
                        {d.state === "monitoring_issue" && (d as any).monitoring_evidence?.length ? (
                          <div title="Downstream devices online">
                            Evidence:{" "}
                            {((d as any).monitoring_evidence as string[])
                              .slice(0, 3)
                              .map((m) => deviceLabelByMac[m] || m)
                              .join(", ")}
                            {((d as any).monitoring_evidence as string[]).length > 3
                              ? ` (+${((d as any).monitoring_evidence as string[]).length - 3} more)`
                              : ""}
                          </div>
                        ) : null}
							{d.state === "flapping" && typeof (d as any).flap_transitions === "number" && (d as any).flap_transitions > 0 ? (
							  <div title="Frequent state transitions in recent window">
							    Flapping: {(d as any).flap_transitions} transitions
							  </div>
							) : null}

                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Trace */}
            <div style={{ padding: 10, borderRadius: 12, border: "1px solid #1f2937", background: "#0a1020" }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                <div>
                  <div style={{ fontWeight: 800 }}>Trace to Root</div>
                  <div style={{ fontSize: 12, color: "#94a3b8" }}>Follow the best inbound path (lowest priority).</div>
                </div>
                <div style={{ fontSize: 12, color: "#94a3b8" }}>{trace.length}</div>
              </div>

              {trace.length === 0 ? (
                <div style={{ marginTop: 8, color: "#94a3b8" }}>No trace available.</div>
              ) : (
                <div style={{ marginTop: 8, display: "grid", gap: 8 }}>
                  {trace.map((t, idx) => (
                    <div key={`${t.location_id}-${idx}`} style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 8 }}>
                      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                        <div style={{ fontWeight: 800 }}>{t.name || t.location_id}</div>
                        {statusBadge(t.status || "UNKNOWN", t.cause || "")}
                      </div>
                      <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
                        ID: <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{t.location_id}</span>
                      </div>
                      {t.via_upstream_device_mac ? (
                        <div style={{ marginTop: 4, fontSize: 12, color: "#94a3b8" }}>
	                          Uplink device: <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{t.via_upstream_device_mac}</span>
	                          {typeof t.via_priority === "number" ? <span> · priority {t.via_priority}</span> : null}
                        </div>
                      ) : null}
	                      {t.upstream_device_state ? (
	                        <div style={{ marginTop: 4, fontSize: 12, color: "#94a3b8" }}>
	                          Uplink health: <span style={{ fontWeight: 800 }}>{t.upstream_device_state}</span>
	                          {typeof t.upstream_device_confidence === "number" ? <span> · conf {t.upstream_device_confidence}</span> : null}
	                        </div>
	                      ) : null}
                      {idx < trace.length - 1 ? (
                        <div style={{ marginTop: 8, color: "#64748b", fontWeight: 900 }}>
                          ↑
                        </div>
                      ) : null}
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Inbound links */}
            <div style={{ padding: 10, borderRadius: 12, border: "1px solid #1f2937", background: "#0a1020" }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                <div>
                  <div style={{ fontWeight: 800 }}>Inbound Links</div>
                  <div style={{ fontSize: 12, color: "#94a3b8" }}>Parent(s) feeding this location.</div>
                </div>
                <div style={{ fontSize: 12, color: "#94a3b8" }}>{inboundLinks.length}</div>
              </div>
              {inboundLinks.length === 0 ? (
                <div style={{ marginTop: 8, color: "#94a3b8" }}>No inbound links.</div>
              ) : (
                <div style={{ marginTop: 8, display: "grid", gap: 8 }}>
                  {inboundLinks.map((l) => (
                    <div key={l.id} style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 8 }}>
                      <div style={{ fontSize: 12, color: "#94a3b8" }}>From</div>
                      <div style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{l.from_location_id}</div>
                      {l.upstream_device_mac ? (
                        <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
                          Upstream device: <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{l.upstream_device_mac}</span>
                        </div>
                      ) : null}
                      <div style={{ display: "flex", gap: 8, alignItems: "center", marginTop: 8 }}>
                        <span style={{ fontSize: 12, color: "#94a3b8" }}>Priority</span>
                        <input
                          value={l.priority}
                          onChange={(e) => changeLinkPriority(l, parseInt(e.target.value || "0", 10))}
                          type="number"
                          style={{
                            width: 90,
                            padding: "6px 8px",
                            borderRadius: 10,
                            border: "1px solid #334155",
                            background: "#0b1220",
                            color: "#fff",
                          }}
                        />
                        <label style={{ display: "flex", gap: 6, alignItems: "center", marginLeft: "auto" }}>
                          <input
                            type="checkbox"
                            checked={l.enabled}
                            onChange={(e) => toggleLinkEnabled(l, e.target.checked)}
                          />
                          <span style={{ fontSize: 12, color: "#e5e7eb" }}>Enabled</span>
                        </label>
                        <button type="button" style={smallBtnStyle(false)} onClick={() => startEditLink(l)}>
                          Edit
                        </button>
<button type="button" style={smallBtnStyle(false)} onClick={() => requestRemoveLink(l)}>
                          Delete
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>

            {/* Outbound links */}
            <div style={{ padding: 10, borderRadius: 12, border: "1px solid #1f2937", background: "#0a1020" }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                <div>
                  <div style={{ fontWeight: 800 }}>Outbound Links</div>
                  <div style={{ fontSize: 12, color: "#94a3b8" }}>Children locations fed by this location.</div>
                </div>
                <div style={{ fontSize: 12, color: "#94a3b8" }}>{outboundLinks.length}</div>
              </div>
              {outboundLinks.length === 0 ? (
                <div style={{ marginTop: 8, color: "#94a3b8" }}>No outbound links.</div>
              ) : (
                <div style={{ marginTop: 8, display: "grid", gap: 8 }}>
                  {outboundLinks.map((l) => (
                    <div key={l.id} style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 8 }}>
                      <div style={{ fontSize: 12, color: "#94a3b8" }}>To</div>
                      <div style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{l.to_location_id}</div>
                      {l.upstream_device_mac ? (
                        <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
                          Upstream device: <span style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace" }}>{l.upstream_device_mac}</span>
                        </div>
                      ) : null}
                      <div style={{ display: "flex", gap: 8, alignItems: "center", marginTop: 8 }}>
                        <span style={{ fontSize: 12, color: "#94a3b8" }}>Priority</span>
                        <input
                          value={l.priority}
                          onChange={(e) => changeLinkPriority(l, parseInt(e.target.value || "0", 10))}
                          type="number"
                          style={{
                            width: 90,
                            padding: "6px 8px",
                            borderRadius: 10,
                            border: "1px solid #334155",
                            background: "#0b1220",
                            color: "#fff",
                          }}
                        />
                        <label style={{ display: "flex", gap: 6, alignItems: "center", marginLeft: "auto" }}>
                          <input
                            type="checkbox"
                            checked={l.enabled}
                            onChange={(e) => toggleLinkEnabled(l, e.target.checked)}
                          />
                          <span style={{ fontSize: 12, color: "#e5e7eb" }}>Enabled</span>
                        </label>
                        <button type="button" style={smallBtnStyle(false)} onClick={() => startEditLink(l)}>
                          Edit
                        </button>
<button type="button" style={smallBtnStyle(false)} onClick={() => requestRemoveLink(l)}>
                          Delete
                        </button>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>

          {/* Add link modal */}
          {addOpen ? createPortal(
            <div className="cxTopologyBackdrop cxTopologyBackdrop--link"
              style={{
                position: "fixed",
                inset: 0,
                background: "rgba(0,0,0,0.6)",
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                padding: 16,

              }}
              onClick={() => { if (!busy) { setAddOpen(false); setEditLinkId(""); } }}
            >
              <div className="cxTopologyDialog cxTopologyDialog--link" role="dialog" aria-modal="true" aria-label={editLinkId ? "Edit Location Link" : "Add Location Link"} tabIndex={-1}
                style={{ width: 520, ...cardStyle() }}
                onClick={(e) => e.stopPropagation()}
              >
                <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                  <div style={{ fontWeight: 900, fontSize: 16 }}>{editLinkId ? "Edit Location Link" : "Add Location Link"}</div>
                  <button type="button" style={smallBtnStyle(false)} disabled={busy} onClick={() => { setAddOpen(false); setEditLinkId(""); }}>
                    Close
                  </button>
                </div>

                {error && <div role="alert" style={{ marginTop: 12, padding: 10, color: "#fecaca", background: "rgba(127,29,29,.22)", borderRadius: 10 }}>{error}</div>}
                <div style={{ marginTop: 12, display: "grid", gap: 10 }}>
                  <div style={{ color: "#94a3b8", fontSize: 12 }}>
                    This Location link affects site-level health and alerts. To connect one device to its parent, use Device connections in the Location details.
                  </div>
                  <div>
                    <div style={{ fontSize: 12, color: "#94a3b8" }}>From Location</div>
                    <div style={{ marginTop: 6 }}>
                      <strong>{locationNameById[fromId] || fromId}</strong> <span style={{ color: "#94a3b8", fontSize: 11 }}>({fromId})</span>
                    </div>
                  </div>

                  <div>
                    <div style={{ fontSize: 12, color: "#94a3b8" }}>To Location</div>
                    <select
                      value={toId}
                      onChange={(e) => setToId(e.target.value)}
                      style={{
                        marginTop: 6,
                        width: "100%",
                        padding: "8px 10px",
                        borderRadius: 10,
                        border: "1px solid #334155",
                        background: "#0b1220",
                        color: "#fff",
                      }}
                    >
                      <option value="">Select location...</option>
                      {flatLocations
                        .filter((l) => l.id !== fromId)
                        .map((l) => (
                          <option key={l.id} value={l.id}>
                            {l.name} ({l.id})
                          </option>
                        ))}
                    </select>
                  </div>


                  <div style={{ display: "flex", alignItems: "center", gap: 8, marginTop: 10 }}>
                    <input
                      type="checkbox"
                      checked={showAllDevices}
                      onChange={(e) => setShowAllDevices(e.target.checked)}
                    />
                    <div style={{ fontSize: 12, color: "#cbd5e1" }}>
                      Show devices from all locations
                    </div>
                  </div>

<div className="cxTopologyLinkDeviceGrid" style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 10 }}>
                    <div>
                      <div style={{ fontSize: 12, color: "#94a3b8" }}>Upstream Device (optional)</div>
                      <select
                        value={upstreamMac}
                        onChange={(e) => setUpstreamMac(e.target.value)}
                        style={{
                          marginTop: 6,
                          width: "100%",
                          padding: "8px 10px",
                          borderRadius: 10,
                          border: "1px solid #334155",
                          background: "#0b1220",
                          color: "#fff",
                        }}
                      >
                        <option value="">(none)</option>
                        {upstreamMac && !linkDeviceOptions.some(d => d.mac.toLowerCase() === upstreamMac.toLowerCase()) && <option value={upstreamMac}>Existing device · {upstreamMac}</option>}
                        {linkDeviceOptions.map((d) => (
                          <option key={d.mac} value={d.mac}>
                            {`${d.locationName} • ${d.name} — ${d.mac}`}
                          </option>
                        ))}
                      </select>
                      <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                        If set, the child becomes unreachable when this device is OFFLINE.
                      </div>
                    </div>

                    <div>
                      <div style={{ fontSize: 12, color: "#94a3b8" }}>Downstream Device (optional)</div>
                      <select
                        value={downstreamMac}
                        onChange={(e) => setDownstreamMac(e.target.value)}
                        style={{
                          marginTop: 6,
                          width: "100%",
                          padding: "8px 10px",
                          borderRadius: 10,
                          border: "1px solid #334155",
                          background: "#0b1220",
                          color: "#fff",
                        }}
                      >
                        <option value="">(none)</option>
                        {downstreamMac && !linkDeviceOptions.some(d => d.mac.toLowerCase() === downstreamMac.toLowerCase()) && <option value={downstreamMac}>Existing device · {downstreamMac}</option>}
                        {linkDeviceOptions.map((d) => (
                          <option key={d.mac} value={d.mac}>
                            {`${d.locationName} • ${d.name} — ${d.mac}`}
                          </option>
                        ))}
                      </select>
                      <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                        Optional child-side device (MAC). Used for visualization and future inference.
                      </div>
                    </div>
                  </div>

                  <div className="cxTopologyLinkOptionsGrid" style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 10 }}>
                    <div>
                      <div style={{ fontSize: 12, color: "#94a3b8" }}>Priority</div>
                      <input
                        value={priority}
                        onChange={(e) => setPriority(parseInt(e.target.value || "1", 10))}
                        type="number"
                        min={1}
                        style={{
                          marginTop: 6,
                          width: "100%",
                          padding: "8px 10px",
                          borderRadius: 10,
                          border: "1px solid #334155",
                          background: "#0b1220",
                          color: "#fff",
                        }}
                      />
                    </div>
                    <div>
                      <div style={{ fontSize: 12, color: "#94a3b8" }}>Enabled</div>
                      <label style={{ display: "flex", gap: 8, alignItems: "center", marginTop: 10 }}>
                        <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
                        <span>Enable this link</span>
                      </label>
                    </div>
                  </div>
                </div>

                <div style={{ display: "flex", justifyContent: "flex-end", gap: 8, marginTop: 16 }}>
                  <button type="button" style={smallBtnStyle(false)} disabled={busy} onClick={() => { setAddOpen(false); setEditLinkId(""); }}>
                    Cancel
                  </button>
                  <button
                    type="button"
                    style={smallBtnStyle(true)}
                    disabled={busy || !toId || toId === fromId}
                    onClick={saveLink}
                    title={toId === fromId ? "To cannot equal From" : ""}
                  >
                    Save
                  </button>
                </div>
              </div>
            </div>
          , document.body) : null}
          {/* Delete confirmation modal (Phase 1.2 Guardrails) */}
          {deleteOpen && deleteImpact ? createPortal(
            <div className="cxTopologyBackdrop cxTopologyBackdrop--delete"
              style={{
                position: "fixed",
                inset: 0,
                background: "rgba(0,0,0,0.55)",
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                padding: 16,

              }}
              onClick={() => {
                if (busy) return;
                setDeleteOpen(false);
                setDeleteLink(null);
                setDeleteImpact(null);
                setDeleteAck(false);
              }}
            >
              <div className="cxTopologyDialog cxTopologyDialog--delete" role="dialog" aria-modal="true" aria-label="Confirm link deletion" tabIndex={-1}
                style={{
                  width: 720,
                  maxWidth: "95vw",
                  borderRadius: 14,
                  border: "1px solid #1f2937",
                  background: "#060b16",
                  padding: 14,
                }}
                onClick={(e) => e.stopPropagation()}
              >
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
                  <div>
                    <div style={{ fontWeight: 900, fontSize: 18 }}>Confirm link deletion</div>
                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 4 }}>
                      This change may affect health attribution and alerts for downstream locations.
                    </div>
                  </div>
                  <button
                    type="button"
                    style={smallBtnStyle(false)}
                    disabled={busy}
                    onClick={() => {
                      setDeleteOpen(false);
                      setDeleteLink(null);
                      setDeleteImpact(null);
                      setDeleteAck(false);
                    }}
                  >
                    Close
                  </button>
                </div>

                {error && <div role="alert" style={{ marginTop: 12, padding: 10, color: "#fecaca", background: "rgba(127,29,29,.22)", borderRadius: 10 }}>{error}</div>}
                <div style={{ marginTop: 12, display: "grid", gap: 10 }}>
                  <div style={{ border: "1px solid #1f2937", borderRadius: 12, padding: 12, background: "#0a1020" }}>
                    <div style={{ fontWeight: 800, marginBottom: 6 }}>Link</div>
                    <div style={{ fontSize: 13, color: "#e5e7eb" }}>
                      <span style={{ color: "#94a3b8" }}>From:</span> {deleteImpact.parentName}{" "}
                      <span style={{ color: "#94a3b8" }}>→ To:</span> {deleteImpact.childName}
                    </div>
                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                      {deleteImpact.enabled ? "Enabled link" : "Disabled link"} • Priority: {deleteLink?.priority ?? "-"}
                    </div>
                    {deleteLink?.upstream_device_mac ? (
                      <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                        Upstream device: <span style={{ color: "#e5e7eb" }}>{deleteLink.upstream_device_mac}</span>
                      </div>
                    ) : null}
                    {deleteLink?.downstream_device_mac ? (
                      <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                        Downstream device: <span style={{ color: "#e5e7eb" }}>{deleteLink.downstream_device_mac}</span>
                      </div>
                    ) : null}
                  </div>

                  <div style={{ border: "1px solid #1f2937", borderRadius: 12, padding: 12, background: "#0a1020" }}>
                    <div style={{ fontWeight: 800, marginBottom: 6 }}>Impact preview</div>
                    <div style={{ fontSize: 13, color: "#e5e7eb" }}>
                      Detaches <b>{deleteImpact.childName}</b> and{" "}
                      <b>{Math.max(0, deleteImpact.affectedLocations - 1)}</b> descendant location(s) from the selected
                      path.
                    </div>
                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                      Direct outbound links under this child: {deleteImpact.affectedLinks}
                    </div>
                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 6 }}>
                      Tip: If you intend to rewire, consider adding the new link first, then deleting the old one.
                    </div>
                  </div>

                  <label style={{ display: "flex", gap: 10, alignItems: "flex-start" }}>
                    <input
                      type="checkbox"
                      checked={deleteAck}
                      onChange={(e) => setDeleteAck(e.target.checked)}
                      disabled={busy}
                      style={{ marginTop: 3 }}
                    />
                    <span style={{ fontSize: 13, color: "#e5e7eb" }}>
                      I understand this change can affect downstream health attribution and alerts.
                    </span>
                  </label>

                  <div style={{ display: "flex", justifyContent: "flex-end", gap: 10 }}>
                    <button
                      type="button"
                      style={smallBtnStyle(false)}
                      disabled={busy}
                      onClick={() => {
                        setDeleteOpen(false);
                        setDeleteLink(null);
                        setDeleteImpact(null);
                        setDeleteAck(false);
                      }}
                    >
                      Cancel
                    </button>
                    <button
                      type="button"
                      style={smallBtnStyle(true)}
                      disabled={busy || !deleteAck}
                      onClick={confirmRemoveLink}
                      title={!deleteAck ? "Please confirm you understand the impact first." : ""}
                    >
                      Delete link
                    </button>
                  </div>
                </div>
              </div>
            </div>
          , document.body) : null}


	          {/* Evidence modal (Sprint 6) */}
	          {whyOpen ? createPortal(
	            <div className="cxTopologyBackdrop cxTopologyBackdrop--evidence"
	              style={{
	                position: "fixed",
	                inset: 0,
	                background: "rgba(0,0,0,0.6)",
	                display: "flex",
	                alignItems: "center",
	                justifyContent: "center",
                padding: 16,

	              }}
	              onClick={() => setWhyOpen(false)}
	            >
	              <div className="cxTopologyDialog cxTopologyDialog--evidence" role="dialog" aria-modal="true" aria-label="Evidence" tabIndex={-1} style={{ width: 620, maxHeight: "80vh", overflow: "auto", ...cardStyle() }} onClick={(e) => e.stopPropagation()}>
	                <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
	                  <div>
	                    <div style={{ fontWeight: 900, fontSize: 16 }}>Why?</div>
	                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 4 }}>
	                      {whyDevice ? `${whyDevice.name || "(no name)"} — ${whyDevice.mac}` : ""}
	                    </div>
	                  </div>
	                  <button type="button" style={smallBtnStyle(false)} onClick={() => setWhyOpen(false)}>
	                    Close
	                  </button>
	                </div>

	                {whyDevice ? (
	                  <div style={{ marginTop: 12, display: "grid", gap: 10 }}>
	                    <div style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 10, background: "#0a1020" }}>
	                      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
	                        <div style={{ fontWeight: 800 }}>State</div>
	                        {statusBadge(whyDevice.state || "UNKNOWN", "")}
	                      </div>
	                      <div style={{ marginTop: 8, fontSize: 12, color: "#94a3b8", display: "grid", gap: 4 }}>
	                        {typeof whyDevice.confidence === "number" ? <div>Confidence: {whyDevice.confidence}</div> : null}
	                        {typeof whyDevice.avg_latency_ms === "number" ? <div>Avg RTT: {whyDevice.avg_latency_ms.toFixed(1)} ms</div> : null}
	                        {typeof whyDevice.loss_rate === "number" ? <div>Loss: {(whyDevice.loss_rate * 100).toFixed(1)}%</div> : null}
	                        {whyDevice.updated_at ? <div>Updated: {new Date(whyDevice.updated_at).toLocaleString()}</div> : null}
	                        {typeof whyDevice.data_age_sec === "number" ? <div>Data age: {whyDevice.data_age_sec}s</div> : null}
	                      </div>
	                    </div>

	                    {whyDevice.state === "monitoring_issue" && whyDevice.monitoring_evidence?.length ? (
	                      <div style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 10, background: "#0a1020" }}>
	                        <div style={{ fontWeight: 800 }}>Monitoring evidence</div>
	                        <div style={{ marginTop: 8, fontSize: 12, color: "#94a3b8", display: "grid", gap: 6 }}>
	                          {(whyDevice.monitoring_evidence as string[]).slice(0, 10).map((m) => (
	                            <div key={m}>• {deviceLabelByMac[m] || m}</div>
	                          ))}
	                          {(whyDevice.monitoring_evidence as string[]).length > 10 ? (
	                            <div>… +{(whyDevice.monitoring_evidence as string[]).length - 10} more</div>
	                          ) : null}
	                        </div>
	                      </div>
	                    ) : null}

	                    {whyDevice.state === "flapping" ? (
	                      <div style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 10, background: "#0a1020" }}>
	                        <div style={{ fontWeight: 800 }}>Flapping details</div>
	                        <div style={{ marginTop: 8, fontSize: 12, color: "#94a3b8", display: "grid", gap: 6 }}>
	                          <div>
	                            Frequent state changes detected in the <b>last 10 minutes</b>.
	                          </div>
	                          {typeof whyDevice.flap_transitions === "number" ? <div>Transitions: {whyDevice.flap_transitions}</div> : <div>Transitions: —</div>}
	                        </div>
	                      </div>
	                    ) : null}

	                    {(whyDevice.state === "offline" || whyDevice.state === "likely_offline" || !whyDevice.state || whyDevice.state === "unknown") ? (
	                      <div style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 10, background: "#0a1020" }}>
	                        <div style={{ fontWeight: 800 }}>Reachability</div>
	                        <div style={{ marginTop: 8, fontSize: 12, color: "#94a3b8", display: "grid", gap: 6 }}>
	                          {whyDevice.state === "offline" || whyDevice.state === "likely_offline" ? (
	                            <div>Ping indicates the device is not reachable.</div>
	                          ) : (
	                            <div>No recent health data is available for this device.</div>
	                          )}
	                          {typeof whyDevice.loss_rate === "number" ? (
	                            <div>Observed loss: {(whyDevice.loss_rate * 100).toFixed(1)}%</div>
	                          ) : (
	                            <div>Observed loss: —</div>
	                          )}
	                          <div>
	                            Downstream evidence: {whyDevice.monitoring_evidence?.length ? "present" : "none"}
	                          </div>
	                          {typeof whyDevice.data_age_sec === "number" && whyDevice.data_age_sec > 60 ? (
	                            <div>Note: data is {whyDevice.data_age_sec}s old and may be stale.</div>
	                          ) : null}
	                        </div>
	                      </div>
	                    ) : null}
	                  </div>
	                ) : (
	                  <div style={{ marginTop: 12, color: "#94a3b8" }}>No device selected.</div>
	                )}
	              </div>
	            </div>
	          , document.body) : null}

	          {/* Timeline modal (Sprint 3) */}
	          {timelineOpen ? createPortal(
	            <div className="cxTopologyBackdrop cxTopologyBackdrop--timeline"
	              style={{
	                position: "fixed",
	                inset: 0,
	                background: "rgba(0,0,0,0.6)",
	                display: "flex",
	                alignItems: "center",
	                justifyContent: "center",
                padding: 16,

	              }}
	              onClick={() => setTimelineOpen(false)}
	            >
	              <div className="cxTopologyDialog cxTopologyDialog--timeline" role="dialog" aria-modal="true" aria-label="Timeline" tabIndex={-1} style={{ width: 620, maxHeight: "80vh", overflow: "auto", ...cardStyle() }} onClick={(e) => e.stopPropagation()}>
	                <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
	                  <div>
	                    <div style={{ fontWeight: 900, fontSize: 16 }}>Device Timeline (last 24h)</div>
	                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 4 }}>
	                      {timelineDevice ? `${timelineDevice.name || "(no name)"} — ${timelineDevice.mac}` : ""}
	                    </div>
	                  </div>
	                  <button type="button" style={smallBtnStyle(false)} onClick={() => setTimelineOpen(false)}>
	                    Close
	                  </button>
	                </div>

	                {timelinePoints.length === 0 ? (
	                  <div style={{ marginTop: 12, color: "#94a3b8" }}>No timeline data available.</div>
	                ) : (
	                  <div style={{ marginTop: 12, display: "grid", gap: 8 }}>
	                    {timelinePoints.map((p, i) => (
	                      <div key={`${p.at}-${i}`} style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 8 }}>
	                        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
	                          <div style={{ fontWeight: 800 }}>{p.state}</div>
	                          <div style={{ fontSize: 12, color: "#94a3b8" }}>{new Date(p.at).toLocaleString()}</div>
	                        </div>
	                        <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8", display: "flex", gap: 12, flexWrap: "wrap" }}>
	                          <span>Conf {p.confidence}</span>
	                          <span>RTT {Number.isFinite(p.avgLatency) ? p.avgLatency.toFixed(1) : "—"} ms</span>
	                          <span>Loss {Number.isFinite(p.lossRate) ? (p.lossRate * 100).toFixed(1) : "—"}%</span>
	                        </div>
	                      </div>
	                    ))}
	                  </div>
	                )}
	              </div>
	            </div>
	          , document.body) : null}

          {/* Location Timeline modal (Sprint 3) */}
          {locTimelineOpen ? createPortal(
            <div className="cxTopologyBackdrop cxTopologyBackdrop--location-timeline"
              style={{
                position: "fixed",
                inset: 0,
                background: "rgba(0,0,0,0.6)",
                display: "flex",
                alignItems: "center",
                justifyContent: "center",
                padding: 16,

              }}
              onClick={() => setLocTimelineOpen(false)}
            >
              <div className="cxTopologyDialog cxTopologyDialog--location-timeline" role="dialog" aria-modal="true" aria-label="Location Timeline" tabIndex={-1} style={{ width: 720, maxHeight: "80vh", overflow: "auto", ...cardStyle() }} onClick={(e) => e.stopPropagation()}>
                <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                  <div>
                    <div style={{ fontWeight: 900, fontSize: 16 }}>Location Timeline (last 24h)</div>
                    <div style={{ fontSize: 12, color: "#94a3b8", marginTop: 4 }}>{selectedLocation ? `${selectedLocation.name} — ${selectedId}` : selectedId}</div>
                  </div>
                  <button type="button" style={smallBtnStyle(false)} onClick={() => setLocTimelineOpen(false)}>
                    Close
                  </button>
                </div>

                {locTimelineErr ? (
                  <div style={{ marginTop: 12, color: "#fca5a5", whiteSpace: "pre-wrap" }}>{locTimelineErr}</div>
                ) : null}

                {locTimelinePoints.length === 0 ? (
                  <div style={{ marginTop: 12, color: "#94a3b8" }}>No location timeline data available.</div>
                ) : (
                  <div style={{ marginTop: 12, display: "grid", gap: 8 }}>
                    {locTimelinePoints.map((p, i) => (
                      <div key={`${p.at}-${i}`} style={{ border: "1px solid #1f2937", borderRadius: 10, padding: 8 }}>
                        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                          <div style={{ fontWeight: 900, display: "flex", gap: 8, alignItems: "center" }}>
                            {statusBadge(p.effective_state || p.state, "")}
                            <span style={{ color: "#94a3b8", fontSize: 12 }}>({p.online + p.online_warning}/{p.total} online)</span>
                          </div>
                          <div style={{ fontSize: 12, color: "#94a3b8" }}>{new Date(p.at).toLocaleString()}</div>
                        </div>
                        <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8", display: "flex", gap: 12, flexWrap: "wrap" }}>
                          <span>Local: {p.local_state || "—"}</span>
                          <span>Uplink: {p.uplink_state || "—"}</span>
                          <span>Impact: {p.impact_source || "—"}</span>
                          {p.cause ? <span>Cause: {p.cause}{p.cause_device_id ? ` (${p.cause_device_id})` : ""}</span> : null}
                        </div>
                        <div style={{ marginTop: 8, fontSize: 12, color: "#94a3b8", display: "flex", gap: 12, flexWrap: "wrap" }}>
                          <span>Online {p.online}</span>
                          <span>Warn {p.online_warning}</span>
                          <span>Degraded {p.degraded}</span>
                          <span>Likely {p.likely_offline}</span>
                          <span>Offline {p.offline}</span>
                          <span>Avg RTT {Number.isFinite(p.avg_latency_ms) ? p.avg_latency_ms.toFixed(1) : "—"} ms</span>
                          <span>Avg Loss {Number.isFinite(p.avg_loss_rate) ? (p.avg_loss_rate * 100).toFixed(1) : "—"}%</span>
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>
          , document.body) : null}

        </div>
      </div>
    </div>
  );
}
