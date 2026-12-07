import {useNavigate} from "react-router-dom";
import { RebootOperationsPanel } from "../components/RebootOperationsPanel";
import { Fragment, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { useTranslation } from "react-i18next";
import { createPortal } from "react-dom";
import type { UiDevice } from "../models/UiDevice";
import { fetchTrustedReadZ4 } from "../api/trusted.read.z4";
import { fetchGroupsZ4, type Group } from "../api/groups.z4";
import { upsertTrustedV2Z4, upsertTrustedWithParent } from "../api/trusted.upsert_v2.z4";
import { removeTrustedZ4 } from "../api/trusted.remove.z4";
import { updateTrustedCommentZ4 } from "../api/trusted.comment.z4";
import { fetchPingHealthSummary, fetchPingProfile, fetchPingSamples, type PingHealthSummaryRow } from "../api/ping.z4";
import { createIncident } from "../api/incidents.z4";
import { fetchMuteMap, muteAlerts, unmuteAlerts } from "../api/alerts_mute.z4";
import { fetchTopologyLinks, fetchTopologyLocationTraceHops, type LocationTraceHop, type TopologyLink } from "../api/topology.z4";
import { normalizeMac } from "../api/adapters/normalize";
import { fromAnnouncedDeviceZ4 } from "../api/adapters/announcementAdapter.z4";
import { fetchRebootCapability, fetchRebootHistory, fetchRebootStatus, startReboot, type RebootCapability, type RebootHistory, type RebootJob } from "../api/deviceActions";

import { rebootAccess } from "../lib/rebootAccess";

import { TrustedModal } from "../components/TrustedModal";
import { ManagementAccessModal } from "../components/ManagementAccessModal";
import { QuickActions, type MoreMenuItem } from "../components/QuickActions";
import { InlineComment } from "../components/InlineComment";
import { GroupMultiSelect } from "../components/GroupMultiSelect";
import { GroupSingleSelect } from "../components/GroupSingleSelect";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { LivePingWindow } from "../components/LivePingWindow";
import { StatusPill } from "../components/StatusPill";
import { Modal, formatUptimeDuration, useToast } from "../components/ui";

type ColumnKey = "device" | "firmware" | "mac" | "ip" | "groups" | "notes" | "status" | "actions";
type Align = "left" | "center" | "right";

function safeParseJson<T>(raw: string | null): T | null {
  if (!raw) return null;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return null;
  }
}

function TopologyTreeIcon({ mark }: { mark?: { up?: boolean; down?: boolean } | null }) {
  if (!mark?.up && !mark?.down) return null;
  const label = mark.up && mark.down ? "Topology: upstream & downstream" : mark.up ? "Topology: upstream" : "Topology: downstream";
  // Keep it dependency-free: emoji tree + small arrows.
  const arrows = mark.up && mark.down ? "↑↓" : mark.up ? "↑" : "↓";
  return (
    <span
      title={label}
      style={{
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        gap: 2,
        padding: "2px 6px",
        borderRadius: 999,
        border: "1px solid rgba(148,163,184,0.35)",
        background: "rgba(15,23,42,0.65)",
        color: "#e5e7eb",
        fontSize: 12,
        fontWeight: 800,
        lineHeight: 1,
      }}
    >
      <span aria-hidden>🌳</span>
      <span aria-hidden style={{ fontSize: 11, opacity: 0.9 }}>
        {arrows}
      </span>
    </span>
  );
}

function PriorityIcon({ priority }: { priority?: string | null }) {
  // Keep mapping tolerant to unknown values (Zero-crash)
  const p = String(priority || "").toUpperCase();
  const ui =
    p === "HIGH"
      ? { sym: "▲", label: "High", color: "#ef4444" }
      : p === "NORMAL" || p === "MED" || p === "MEDIUM"
      ? { sym: "●", label: "Normal", color: "#f59e0b" }
      : p === "LOW"
      ? { sym: "▼", label: "Low", color: "#60a5fa" }
      : { sym: "●", label: "Unknown", color: "#64748b" };

  return (
    <span
      title={`Priority: ${ui.label}`}
      style={{
        display: "inline-flex",
        alignItems: "center",
        justifyContent: "center",
        width: 18,
        height: 18,
        borderRadius: 999,
        border: `1px solid ${ui.color}`,
        color: ui.color,
        fontSize: 11,
        fontWeight: 900,
        lineHeight: "18px",
      }}
      aria-label={`Priority ${ui.label}`}
    >
      {ui.sym}
    </span>
  );
}

function rowSeverityStyle(d: UiDevice): CSSProperties {
  const st = d.status || "unknown";
  const p = String(d.effectivePriority || "").toUpperCase();

  // Base
  const base: React.CSSProperties = {
    borderBottom: "1px solid #1f2937",
  };

  // A live AP-reported LOOP is operationally important even when ICMP is still
  // online. Keep Core-X monitoring status intact, but make the row impossible to
  // miss while the discovery observation reports LOOP.
  if (d.loopStatus === "LOOP") {
    return {
      ...base,
      background: "rgba(127, 29, 29, 0.16)",
      borderInlineStart: "4px solid rgba(239, 68, 68, 0.9)",
    };
  }

  if (st === "offline" && p === "HIGH") {
    return {
      ...base,
      background: "rgba(239, 68, 68, 0.08)",
      borderInlineStart: "3px solid rgba(239, 68, 68, 0.65)",
    };
  }

  if (st === "offline") {
    return {
      ...base,
      background: "rgba(245, 158, 11, 0.06)",
      borderInlineStart: "3px solid rgba(245, 158, 11, 0.45)",
    };
  }

  if (st === "attention") {
    return {
      ...base,
      background: "rgba(249, 115, 22, 0.05)",
      borderInlineStart: "3px solid rgba(249, 115, 22, 0.35)",
    };
  }

  return base;
}

function StatusBadge({ status }: { status?: UiDevice["status"] }) {
  const s = status || "unknown";
  const ui =
    s === "online"
      ? { label: "online", bg: "#22c55e", fg: "#000" }
      : s === "offline"
      ? { label: "offline", bg: "#ef4444", fg: "#fff" }
      : s === "attention"
      ? { label: "attention", bg: "#f97316", fg: "#000" }
      : { label: "unknown", bg: "#facc15", fg: "#000" };

  return (
    <span
      style={{
        padding: "2px 10px",
        borderRadius: 999,
        background: ui.bg,
        color: ui.fg,
        fontSize: 12,
        fontWeight: 600,
      }}
    >
      {ui.label}
    </span>
  );

}

function MonitoringBadge({ state }: { state?: UiDevice["monitorState"] }) {
  const { t } = useTranslation();
  const st = state || "unknown";
  if (st === "fresh") return <StatusPill tone="ok" compact>{t("status.monitoring")}</StatusPill>;
  if (st === "stale") return <StatusPill tone="stale" compact title={t("monitoringUx.no_recent")}>{t("status.stale")}</StatusPill>;
  if (st === "error") return <StatusPill tone="error" compact title={t("monitoringUx.source_failed")}>{t("status.error")}</StatusPill>;
  return <StatusPill tone="unknown" compact title={t("monitoringUx.no_data")}>{t("status.unknown")}</StatusPill>;
}

function RttBadge({ ms, level }: { ms?: number; level?: "good" | "warn" | "danger" | "critical" }) {
  if (ms == null || !Number.isFinite(ms)) return null;
  const val = Math.round(ms);
  const label = val < 1 ? '<1ms' : `${val}ms`;
  const ui =
    level === "good"
      ? { bg: "#22c55e", fg: "#000" }
      : level === "warn"
      ? { bg: "#facc15", fg: "#000" }
      : level === "danger"
      ? { bg: "#f97316", fg: "#000" }
      : { bg: "#ef4444", fg: "#fff" };
  return (
    <span
      style={{
        padding: "2px 10px",
        borderRadius: 999,
        background: ui.bg,
        color: ui.fg,
        fontSize: 12,
        fontWeight: 700,
      }}
    >
      {label}
    </span>
  );
}

function GroupChip({ name, color }: { name: string; color?: string }) {
  return (
    <span
      style={{
        padding: "2px 8px",
        borderRadius: 999,
        background: color || "#374151",
        color: "#fff",
        fontSize: 12,
        fontWeight: 700,
        whiteSpace: "nowrap",
      }}
    >
      {name}
    </span>
  );
}

function formatDate(v?: number | string) {
  if (v === undefined || v === null || v === "") return "-";
  const d = typeof v === "number" ? new Date(v) : new Date(String(v));
  return isNaN(d.getTime()) ? String(v) : d.toLocaleString();
}


function formatDbTime(s: string): string {
  const v = String(s || "").trim();
  if (!v) return "-";
  // Backend often returns "YYYY-MM-DD HH:MM:SS"
  const iso = v.includes("T") ? v : v.replace(" ", "T");
  const d = new Date(iso);
  if (!Number.isFinite(d.getTime())) return v; // fallback to raw
  return d.toLocaleString();
}

export function TrustedPage() {
  const navigate = useNavigate();
  useEffect(() => {
    if (new URLSearchParams(window.location.search).get("reboot") === "schedules") navigate("/reboot-operations?reboot=schedules", {replace: true});
  }, [navigate]);
  const { t } = useTranslation();
  const toast = useToast();
  const [items, setItems] = useState<UiDevice[]>([]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [modalOpen, setModalOpen] = useState(false);
  const [editItem, setEditItem] = useState<UiDevice | null>(null);
  const [managementAccessTarget, setManagementAccessTarget] = useState<UiDevice | null>(null);
  const [, setManagementAccessResumePreflight] = useState(false);
  const [detailsItem, setDetailsItem] = useState<UiDevice | null>(null);
  const [detailsTrace, setDetailsTrace] = useState<LocationTraceHop[]>([]);
  const [detailsPingStats, setDetailsPingStats] = useState<{
    avgRttMs: number | null;
    lossPct: number | null;
    last5: boolean[];
    sampleCount: number;
  }>({ avgRttMs: null, lossPct: null, last5: [], sampleCount: 0 });
  const [detailsLoading, setDetailsLoading] = useState(false);
  const [detailsRebootHistory, setDetailsRebootHistory] = useState<RebootHistory[]>([]);
  const [rebootTarget, setRebootTarget] = useState<UiDevice | null>(null);
  const [rebootCapability, setRebootCapability] = useState<RebootCapability | null>(null);
  const rebootAccessInfo = rebootAccess(rebootCapability);
  const [rebootUsername, setRebootUsername] = useState("");
  const [rebootPassword, setRebootPassword] = useState("");
  const [rebootTransport, setRebootTransport] = useState("https");
  const [rebootSaveCredential, setRebootSaveCredential] = useState(true);
  const [rebootBusy, setRebootBusy] = useState(false);
  const [rebootJob, setRebootJob] = useState<RebootJob | null>(null);
  const rebootPollRef = useRef<number | null>(null);
  const [rebootErr, setRebootErr] = useState("");
  const [err, setErr] = useState("");
  // Optional deep-link support (UI-only):
  // - /trusted?q=<text> will pre-fill the search box.
  // - If q matches exactly one device (MAC/IP/name), the Details panel will open.
  const initialQuery = (() => {
    try {
      if (typeof window === "undefined") return "";
      return new URLSearchParams(window.location.search).get("q") || "";
    } catch {
      return "";
    }
  })();
  const [query, setQuery] = useState(initialQuery);

  const deepLinkHandledRef = useRef(false);
  const [compact, setCompact] = useState(false);

  // Table alignment (manual per-column). Stored locally (no backend impact).
  const COL_ALIGN_KEY = "trusted_table_col_align_v1";
  const [showAlignPanel, setShowAlignPanel] = useState(false);
  const [colAlign, setColAlign] = useState<Record<ColumnKey, Align>>(() => {
    const saved = safeParseJson<Partial<Record<ColumnKey, Align>>>(
      typeof window !== "undefined" ? window.localStorage.getItem(COL_ALIGN_KEY) : null
    );
    const base: Record<ColumnKey, Align> = {
      device: "left",
      firmware: "left",
      mac: "left",
      ip: "left",
      groups: "left",
      notes: "left",
      status: "left",
      actions: "left",
    };
    return { ...base, ...(saved || {}) };
  });

  const setOneAlign = (k: ColumnKey, v: Align) => {
    setColAlign((prev) => {
      const next = { ...prev, [k]: v };
      try {
        window.localStorage.setItem(COL_ALIGN_KEY, JSON.stringify(next));
      } catch {
        // ignore storage errors (Zero-crash)
      }
      return next;
    });
  };


// Bulk selection mode (show checkboxes)
const [bulkMode, setBulkMode] = useState(false);

// Bulk Actions beta warning
// Bulk Actions: stable multi-select toolbar

// Bulk selection + actions
const [selectedMacs, setSelectedMacs] = useState<string[]>([]);
const [selectionMode, setSelectionMode] = useState<"manual" | "all_filtered">("manual");
const [selectionExcluded, setSelectionExcluded] = useState<string[]>([]);
const excludedSet = useMemo(() => new Set(selectionExcluded), [selectionExcluded]);
const selectedSet = useMemo(() => new Set(selectedMacs), [selectedMacs]);
const [bulkOpen, setBulkOpen] = useState(false);
const [bulkKind, setBulkKind] = useState<"location" | "role" | "firmware" | "tag_add" | "tag_remove" | "delete" | "mute" | "unmute" | "none">("none");
const [bulkTargetGroupId, setBulkTargetGroupId] = useState<string>("");
const [bulkTagGroupIds, setBulkTagGroupIds] = useState<string[]>([]);
const [bulkDeleteTyped, setBulkDeleteTyped] = useState<string>("");

const [bulkMuteMinutes, setBulkMuteMinutes] = useState<number>(15);
const [bulkBusy, setBulkBusy] = useState(false);
const [bulkErr, setBulkErr] = useState("");
const [bulkConfirm, setBulkConfirm] = useState(false);





  // Filters + Grouping (client-side)
  const [filterLocationId, setFilterLocationId] = useState<string>("");
  const [filterRoleIds, setFilterRoleIds] = useState<string[]>([]);
  const [filterFirmwareIds, setFilterFirmwareIds] = useState<string[]>([]);
  const [filterTechnology, setFilterTechnology] = useState<"all" | "has" | "upstream" | "downstream">("all");
  const [groupBy, setGroupBy] = useState<"none" | "location" | "role" | "firmware">("none");
  const [sortBy, setSortBy] = useState<"priority" | "name" | "last_seen" | "added_at">("priority");

  type TrustedFiltersState = {
    filterLocationId: string;
    filterRoleIds: string[];
    filterFirmwareIds: string[];
    filterTechnology: "all" | "has" | "upstream" | "downstream";
    groupBy: "none" | "location" | "role" | "firmware";
    sortBy: "priority" | "name" | "last_seen" | "added_at";
  };

  type FilterPreset = { name: string; state: TrustedFiltersState; savedAt: number };
  const PRESETS_KEY = "trusted_filter_presets_v1";
  const [presetPanelOpen, setPresetPanelOpen] = useState(false);
  const FILTER_PANEL_KEY = "trusted_filter_panel_open_v1";
  const [filterPanelOpen, setFilterPanelOpen] = useState<boolean>(() => {
    try {
      return localStorage.getItem(FILTER_PANEL_KEY) === "1";
    } catch {
      return false;
    }
  });
  const [presetName, setPresetName] = useState("");
  const [presets, setPresets] = useState<FilterPreset[]>([]);
  const [presetDirty, setPresetDirty] = useState(false);
  const lastAppliedPreset = useRef<TrustedFiltersState | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<UiDevice | null>(null);
  const [muteMap, setMuteMap] = useState<Record<string, string>>({}); // mac -> mute_until
  const [topoMarks, setTopoMarks] = useState<Record<string, { up: boolean; down: boolean }>>({});
  // Draggable Live Ping windows (max 5, unique per device)
  const [pingWindows, setPingWindows] = useState<
    { deviceId: string; title: string; ip?: string; x: number; y: number; z: number }[]
  >([]);
  const nextZ = useRef(1100);

  const groupMetaById = useMemo(() => {
    const m = new Map<string, Group>();
    for (const g of Array.isArray(groups) ? groups : []) {
      m.set(String((g as any)?.id), g);
    }
    return m;
  }, [groups]);

  const getGroupMeta = (id?: string | null) => {
    if (!id) return undefined;
    return groupMetaById.get(String(id));
  };

  async function loadAll() {
    const [t, g, h, p, mm, links, announcedRaw] = await Promise.all([
      fetchTrustedReadZ4(),
      fetchGroupsZ4().catch(() => []),
      fetchPingHealthSummary()
        .then((value) => ({ ok: true as const, value }))
        .catch((error): { ok: false; value: PingHealthSummaryRow[]; error: unknown } => ({ ok: false, value: [], error })),
      fetchPingProfile().catch(() => ({ byRole: {} } as any)),
      fetchMuteMap().catch(() => ({ mutes: {} })),
      fetchTopologyLinks().catch(() => [] as TopologyLink[]),
      fetch("/api/devices/announced")
        .then(async (r) => (r.ok ? await r.json() : { devices: [] }))
        .catch(() => ({ devices: [] })),
    ]);

    // Live announcement evidence keyed by MAC. This enriches Managed devices
    // with protocol sources and AP-reported LOOP/NORMAL state without changing
    // Core-X health/alert semantics. Alert integration remains a separate phase.
    const announcedByMac = new Map<string, UiDevice>();
    const announcedList = Array.isArray((announcedRaw as any)?.devices)
      ? (announcedRaw as any).devices.map(fromAnnouncedDeviceZ4)
      : [];
    for (const row of announcedList) {
      const k = normalizeMac(row.mac);
      if (k) announcedByMac.set(k, row);
    }

    // health summary is keyed by deviceId == MAC (per ping.db schema)
    const healthByMac = new Map<string, any>();
    const healthLoadError = !h.ok;
    const healthRows: PingHealthSummaryRow[] = h.ok && Array.isArray(h.value) ? h.value : [];
    for (const row of healthRows) {
      const k = normalizeMac((row as any).deviceId);
      if (!k) continue;
      healthByMac.set(k, row);
    }

    const byRole: Record<string, any> = (p as any)?.byRole || {};
    const thresholdsFor = (role?: string) => {
      const rs: any = role ? byRole[role] : undefined;
      return {
        good: Number(rs?.LatencyGoodMaxMs ?? 50),
        warn: Number(rs?.LatencyWarnMaxMs ?? 150),
        danger: Number(rs?.LatencyDangerMaxMs ?? 500),
      };
    };

    const classifyRtt = (ms: number, role?: string) => {
      const t = thresholdsFor(role);
      if (ms <= t.good) return "good" as const;
      if (ms <= t.warn) return "warn" as const;
      if (ms <= t.danger) return "danger" as const;
      return "critical" as const;
    };

    const withStatus = (Array.isArray(t) ? t : []).map((d) => {
      const macKey = normalizeMac(d.mac);
      const raw = macKey ? healthByMac.get(macKey) : undefined;
      const st = String((raw as any)?.state || "").trim().toLowerCase();
      const status: UiDevice["status"] =
        st === "online"
          ? "online"
          : st === "offline"
          ? "offline"
          : st === "degraded" || st === "likely_offline" || st === "online_warning" || st === "monitoring_issue"
          ? "attention"
          : "unknown";

	    const rttMs = Number((raw as any)?.lastLatency ?? 0);
      const role = String((raw as any)?.role || "");
      const rttLevel = rttMs > 0 ? classifyRtt(rttMs, role) : undefined;

	    // Last Seen (user meaning): last time the device actually responded successfully.
	    // Server provides lastSuccessAt (success=1) and lastSampleAt (last probe attempt). We prefer success time.
	    const lastSeenRaw =
	      (raw as any)?.lastSuccessAt ?? (raw as any)?.last_success_at ?? (raw as any)?.lastOkAt ?? (raw as any)?.last_ok_at;
	    const lastSampleRaw = (raw as any)?.lastSampleAt ?? (raw as any)?.last_sample_at;
	    const updatedAtRaw = (raw as any)?.updatedAt ?? (raw as any)?.updated_at;
	    const parseTime = (v: any) =>
	      typeof v === "number" ? v : typeof v === "string" ? Date.parse(v) : NaN;
	    const parsedLastSeen = parseTime(lastSeenRaw);
	    const parsedFallback = Number.isFinite(parsedLastSeen)
	      ? parsedLastSeen
	      : (() => {
	          const p1 = parseTime(lastSampleRaw);
	          if (Number.isFinite(p1)) return p1;
	          const p2 = parseTime(updatedAtRaw);
	          return Number.isFinite(p2) ? p2 : (d as any).lastSeenAt;
	        })();
	    const lastSeenAt = parsedFallback;
      const parsedLastSample = parseTime(lastSampleRaw);
      const parsedUpdatedAt = parseTime(updatedAtRaw);
      const freshnessBase = Number.isFinite(parsedLastSample) ? parsedLastSample : parsedUpdatedAt;
      const monitorState: UiDevice["monitorState"] = healthLoadError
        ? "error"
        : !raw || !Number.isFinite(freshnessBase)
          ? "unknown"
          : Date.now() - freshnessBase > 5 * 60 * 1000
            ? "stale"
            : "fresh";

      const observed = macKey ? announcedByMac.get(macKey) : undefined;

	    return {
        ...d,
        status,
        monitorState,
        monitorUpdatedAt: Number.isFinite(parsedUpdatedAt) ? parsedUpdatedAt : undefined,
        monitorLastSampleAt: Number.isFinite(parsedLastSample) ? parsedLastSample : undefined,
        rttMs: rttMs > 0 ? rttMs : undefined,
        rttLevel,
        lastSeenAt,
        vendor: observed?.vendor ?? d.vendor,
        model: observed?.model ?? d.model,
        platform: observed?.platform ?? d.platform,
        version: observed?.version ?? d.version,
        firmware: observed?.firmware ?? d.firmware,
        capabilities: observed?.capabilities ?? d.capabilities,
        sources: observed?.sources,
        loopStatus: observed?.loopStatus,
        loopDetail: observed?.loopDetail,
      };
    });

    setItems(withStatus);
    setGroups(Array.isArray(g) ? g : []);
    const rawMutes: Record<string, string> = ((mm as any)?.mutes || {}) as any;
    const normalized: Record<string, string> = {};
    for (const [k, v] of Object.entries(rawMutes)) {
      const nk = normalizeMac(k);
      if (!nk) continue;
      normalized[nk] = v;
    }
    setMuteMap(normalized);

    // Mark devices that participate in Technology topology (as upstream or downstream device)
    const m: Record<string, { up: boolean; down: boolean }> = {};
    for (const l of Array.isArray(links) ? links : []) {
      if (!(l as any)?.enabled) continue;
      const up = normalizeMac(String((l as any)?.upstream_device_mac || ""));
      const down = normalizeMac(String((l as any)?.downstream_device_mac || ""));
      if (up) m[up] = { up: true, down: m[up]?.down || false };
      if (down) m[down] = { up: m[down]?.up || false, down: true };
    }
    setTopoMarks(m);
  }

  // Load extra info for Details Panel (Ping samples + Topology path)
  useEffect(() => {
    let alive = true;
    async function run() {
      if (!detailsItem) {
        setDetailsTrace([]);
        setDetailsPingStats({ avgRttMs: null, lossPct: null, last5: [], sampleCount: 0 });
	        setDetailsLoading(false);
	        return;
      }
      setDetailsLoading(true);
      try {
        const deviceId = normalizeMac(detailsItem.mac || "") || "";
        const samples = deviceId ? await fetchPingSamples(deviceId) : [];
        if (!alive) return;
        // Compute Ping Summary
        const total = samples.length;
        const failed = samples.filter((s) => !s.success).length;
        const lossPct = total > 0 ? Math.round((failed / total) * 1000) / 10 : null;
        const okLat = samples.filter((s) => s.success && typeof s.latencyMs === "number").map((s) => s.latencyMs);
        const avgRttMs = okLat.length ? Math.round((okLat.reduce((a, b) => a + b, 0) / okLat.length) * 10) / 10 : null;
        const last5 = samples.slice(0, 5).map((s) => !!s.success);
        setDetailsPingStats({ avgRttMs, lossPct, last5, sampleCount: total });

        // Topology Path: best-effort from device.raw.groups where kind=="location"
        const raw: any = (detailsItem as any).raw;
        const loc = Array.isArray(raw?.groups) ? raw.groups.find((g: any) => (g?.kind || "").toLowerCase() === "location") : null;
        if (loc?.id) {
          const trace = await fetchTopologyLocationTraceHops(String(loc.id));
          if (!alive) return;
          setDetailsTrace(trace);
        } else {
          setDetailsTrace([]);
        }
      } catch (e) {
        // Keep Details usable even if extra endpoints fail
        if (!alive) return;
        setDetailsTrace([]);
        setDetailsPingStats({ avgRttMs: null, lossPct: null, last5: [], sampleCount: 0 });
      } finally {
        if (alive) setDetailsLoading(false);
      }
    }
    run();
    return () => { alive = false; };
  }, [detailsItem?.mac]);

  useEffect(() => {
    let alive = true;
    (async () => {
      if (!detailsItem?.mac) { setDetailsRebootHistory([]); return; }
      try {
        const rows = await fetchRebootHistory(detailsItem.mac, 8);
        if (alive) setDetailsRebootHistory(Array.isArray(rows) ? rows : []);
      } catch {
        if (alive) setDetailsRebootHistory([]);
      }
    })();
    return () => { alive = false; };
  }, [detailsItem?.mac]);

  function stopRebootPolling() {
    if (rebootPollRef.current != null) {
      window.clearInterval(rebootPollRef.current);
      rebootPollRef.current = null;
    }
  }

  function isRebootTerminal(state: string) {
    return ["verified", "already_rebooted", "accepted_unverified", "no_recovery", "failed", "interrupted"].includes(state);
  }

  function watchRebootJob(initial: RebootJob) {
    stopRebootPolling();
    setRebootJob(initial);
    if (isRebootTerminal(initial.state)) return;
    rebootPollRef.current = window.setInterval(async () => {
      try {
        const cur = await fetchRebootStatus(initial.id);
        setRebootJob(cur);
        if (isRebootTerminal(cur.state)) {
          stopRebootPolling();
          if (detailsItem?.mac && normalizeMac(detailsItem.mac) === normalizeMac(cur.mac)) {
            fetchRebootHistory(cur.mac, 8).then(setDetailsRebootHistory).catch(() => {});
          }
        }
      } catch {
        stopRebootPolling();
      }
    }, 2000);
  }

  function closeRebootDialog() {
    stopRebootPolling();
    setRebootPassword("");
    setRebootUsername("");
    setRebootTarget(null);
  }

  useEffect(() => () => {
    if (rebootPollRef.current != null) window.clearInterval(rebootPollRef.current);
  }, []);

  async function openReboot(d: UiDevice) {
    stopRebootPolling();
    setRebootTarget(d);
    setRebootCapability(null);
    setRebootJob(null);
    setRebootErr("");
    setRebootPassword("");
    try {
      const cap = await fetchRebootCapability(String(d.mac || ""));
      setRebootCapability(cap);
      setRebootUsername("");
      setRebootTransport(rebootAccess(cap).transport);
      if (cap.active_job) watchRebootJob(cap.active_job);
    } catch (e: unknown) {
      setRebootErr(e instanceof Error ? e.message : String(e));
    }
  }

  async function submitReboot() {
    if (!rebootTarget?.mac || !rebootCapability) return;
    if (!rebootCapability.supported) { setRebootErr(rebootCapability.reason || "Reboot is not configured for this Firmware group."); return; }
    const { needsUsername: needsUser, needsPassword: needsPass } = rebootAccessInfo;
    if (needsUser && !rebootUsername.trim()) { setRebootErr("An effective username is missing. Enter one for this reboot or configure a Firmware Group default/device override."); return; }
    setRebootBusy(true); setRebootErr("");
    try {
      const job = await startReboot({
        mac: rebootTarget.mac,
        ...(needsUser ? { username: rebootUsername.trim() } : {}),
        ...(needsPass ? { password: rebootPassword } : {}), // empty string is an intentional one-time empty password
        ...((needsUser || needsPass) ? { transport: rebootTransport, save_credential: rebootSaveCredential } : {}),
      });
      watchRebootJob(job);
      setRebootPassword("");
    } catch (e: unknown) { setRebootErr(e instanceof Error ? e.message : String(e)); }
    finally { setRebootBusy(false); }
  }


  useEffect(() => {
    loadAll().catch(e => setErr(String(e?.message || e)));
  }, []);

  // Keep announcement-only state live without reloading the heavier Trusted,
  // Ping, Groups and Topology datasets. UBNT/MNDP active discovery runs every
  // ~10s, so a 10s lightweight refresh keeps LOOP/NORMAL and model evidence in
  // the Managed table current while preserving all existing Core-X monitoring
  // behavior.
  useEffect(() => {
    let alive = true;

    const refreshAnnouncementState = async () => {
      try {
        const r = await fetch("/api/devices/announced");
        if (!r.ok) return;
        const body = await r.json();
        if (!alive) return;
        const rows = Array.isArray((body as any)?.devices)
          ? (body as any).devices.map(fromAnnouncedDeviceZ4)
          : [];
        const byMac = new Map<string, UiDevice>();
        for (const row of rows) {
          const k = normalizeMac(row.mac);
          if (k) byMac.set(k, row);
        }

        setItems((prev) =>
          prev.map((d) => {
            const k = normalizeMac(d.mac);
            const observed = k ? byMac.get(k) : undefined;
            return {
              ...d,
              vendor: observed?.vendor ?? d.vendor,
              model: observed?.model ?? d.model,
              platform: observed?.platform ?? d.platform,
              version: observed?.version ?? d.version,
              firmware: observed?.firmware ?? d.firmware,
              capabilities: observed?.capabilities ?? d.capabilities,
              sources: observed?.sources,
              // Clearing these when no current observation exists is intentional:
              // LOOP is live AP-reported state, never a sticky historical flag.
              loopStatus: observed?.loopStatus,
              loopDetail: observed?.loopDetail,
            };
          })
        );
      } catch {
        // Best-effort live enrichment only. Existing Managed data remains usable.
      }
    };

    const id = window.setInterval(refreshAnnouncementState, 10_000);
    return () => {
      alive = false;
      window.clearInterval(id);
    };
  }, []);

  // If we were opened via /trusted?q=..., attempt to open Details automatically when the data arrives.
  useEffect(() => {
    if (deepLinkHandledRef.current) return;
    const q = String(initialQuery || "").trim();
    if (!q) return;
    if (!Array.isArray(items) || items.length === 0) return;

    const qMac = normalizeMac(q);
    const qLower = q.toLowerCase();
    const matches = items.filter((d) => {
      const mac = normalizeMac(d.mac || "");
      if (qMac && mac && qMac === mac) return true;
      const ip = String(d.ip || "");
      if (ip && ip === q) return true;
      const name = String((d as any).displayName || (d as any).name || "");
      if (name && name.toLowerCase() === qLower) return true;
      return false;
    });

    if (matches.length === 1) {
      deepLinkHandledRef.current = true;
      setDetailsItem(matches[0]);
      return;
    }

    // If multiple/no exact matches, keep the pre-filled query only.
    deepLinkHandledRef.current = true;
  }, [items, initialQuery]);

  // Load saved filter presets from localStorage once
  useEffect(() => {
    try {
      const raw = localStorage.getItem(PRESETS_KEY);
      if (!raw) return;
      const arr = JSON.parse(raw);
      if (!Array.isArray(arr)) return;
      const cleaned: FilterPreset[] = arr
        .filter((x) => x && typeof x.name === "string" && x.state)
        .map((x) => ({
          name: String(x.name),
          savedAt: Number(x.savedAt || Date.now()),
          state: {
            filterLocationId: String(x.state.filterLocationId || ""),
            filterRoleIds: Array.isArray(x.state.filterRoleIds) ? x.state.filterRoleIds.map(String) : [],
            filterFirmwareIds: Array.isArray(x.state.filterFirmwareIds) ? x.state.filterFirmwareIds.map(String) : [],
            filterTechnology: (x.state.filterTechnology || "all") as any,
            groupBy: (x.state.groupBy || "none") as any,
            sortBy: (x.state.sortBy || "priority") as any,
          },
        }));
      setPresets(cleaned.slice(0, 50));
    } catch {
      // ignore corrupted storage
    }
  }, []);

  // Track whether current filters differ from last applied preset
  useEffect(() => {
    const base = lastAppliedPreset.current;
    if (!base) return;
    const now: TrustedFiltersState = {
      filterLocationId,
      filterRoleIds,
      filterFirmwareIds,
      filterTechnology,
      groupBy,
      sortBy,
    };
    const same =
      base.filterLocationId === now.filterLocationId &&
      base.filterTechnology === now.filterTechnology &&
      base.groupBy === now.groupBy &&
      base.sortBy === now.sortBy &&
      JSON.stringify(base.filterRoleIds) === JSON.stringify(now.filterRoleIds) &&
      JSON.stringify(base.filterFirmwareIds) === JSON.stringify(now.filterFirmwareIds);
    setPresetDirty(!same);
  }, [filterLocationId, filterRoleIds, filterFirmwareIds, filterTechnology, groupBy, sortBy]);

  function readGroupIdsByType(d: UiDevice, t: "location" | "role" | "firmware" | "tag"): string[] {
    const raw: any = (d as any).raw;
    const rg = Array.isArray(raw?.groups) ? raw.groups : [];
    const out: string[] = [];
    for (const g of rg) {
      const gt = String((g as any)?.group_type || (g as any)?.kind || "").toLowerCase();
      if (gt !== t) continue;
      const id = String((g as any)?.id || "");
      if (id) out.push(id);
    }
    return out;
  }

  function readAddedAt(d: UiDevice): number {
    const raw: any = (d as any).raw;
    const v = raw?.created_at ?? raw?.createdAt ?? raw?.added_at ?? raw?.addedAt;
    const ts = typeof v === "number" ? v : typeof v === "string" ? Date.parse(v) : NaN;
    return Number.isFinite(ts) ? ts : 0;
  }

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();

    // 1) Search
    let base = !q
      ? items
      : items.filter((d) => `${d.displayName} ${d.mac} ${d.ip} ${d.type}`.toLowerCase().includes(q));

    // 2) Filters: Location / Role / Firmware / Technology
    if (filterLocationId) {
      base = base.filter((d) => readGroupIdsByType(d, "location").includes(filterLocationId));
    }
    if (filterRoleIds.length) {
      base = base.filter((d) => {
        const ids = readGroupIdsByType(d, "role");
        return ids.some((id) => filterRoleIds.includes(id));
      });
    }
    if (filterFirmwareIds.length) {
      base = base.filter((d) => {
        const ids = readGroupIdsByType(d, "firmware");
        return ids.some((id) => filterFirmwareIds.includes(id));
      });
    }

    if (filterTechnology !== "all") {
      base = base.filter((d) => {
        const mk = normalizeMac(d.mac);
        const m = mk ? topoMarks[mk] : undefined;
        if (!m) return false;
        if (filterTechnology === "has") return !!m.up || !!m.down;
        if (filterTechnology === "upstream") return !!m.up;
        if (filterTechnology === "downstream") return !!m.down;
        return true;
      });
    }

    // 3) Sort
    const score = (p?: string) => (p === "HIGH" ? 3 : p === "LOW" ? 1 : 2);
    const out = [...base].sort((a, b) => {
      if (sortBy === "priority") {
        const pa = score(a.effectivePriority);
        const pb = score(b.effectivePriority);
        if (pa !== pb) return pb - pa;
      }

      if (sortBy === "last_seen") {
        const la = Number(a.lastSeenAt || 0);
        const lb = Number(b.lastSeenAt || 0);
        if (la !== lb) return lb - la;
      }

      if (sortBy === "added_at") {
        const aa = readAddedAt(a);
        const ab = readAddedAt(b);
        if (aa !== ab) return ab - aa;
      }

      // default / name
      return (a.displayName || "").localeCompare(b.displayName || "");
    });

    return out;
  }, [items, query, filterLocationId, filterRoleIds, filterFirmwareIds, filterTechnology, sortBy, topoMarks]);

  const locationGroups = useMemo(() => {
    return groups
      .filter((g) => String(g.group_type || "").toLowerCase() === "location")
      .map((g) => ({ id: g.id, name: g.name, color: g.color, description: g.description, priority: g.priority }));
  }, [groups]);

  const roleGroups = useMemo(() => {
    return groups
      .filter((g) => String(g.group_type || "").toLowerCase() === "role")
      .map((g) => ({ id: g.id, name: g.name, color: g.color, description: g.description, priority: g.priority }));
  }, [groups]);

  const firmwareGroups = useMemo(() => {
    return groups
      .filter((g) => String(g.group_type || "").toLowerCase() === "firmware")
      .map((g) => ({ id: g.id, name: g.name, color: g.color, description: g.description, priority: g.priority }));
  }, [groups]);

  const tagGroups = useMemo(() => {
    return groups
      .filter((g) => String(g.group_type || "").toLowerCase() === "tag")
      .map((g) => ({ id: g.id, name: g.name, color: g.color, description: g.description, priority: g.priority }));
  }, [groups]);


  const grouped = useMemo(() => {
    if (groupBy === "none") {
      return [{ key: "__all__", label: "", devices: filtered }];
    }

    const type = groupBy;
    const map = new Map<string, UiDevice[]>();
    for (const d of filtered) {
      const ids = readGroupIdsByType(d, type);
      const id = ids[0] || "__none__";
      const arr = map.get(id) || [];
      arr.push(d);
      map.set(id, arr);
    }

    const nameById: Record<string, string> = {};
    const src = type === "location" ? locationGroups : type === "role" ? roleGroups : firmwareGroups;
    for (const g of src) nameById[g.id] = g.name;
    nameById["__none__"] = "(none)";

    const out = [...map.entries()].map(([id, devices]) => ({
      key: id,
      label: nameById[id] || id,
      devices,
    }));

    out.sort((a, b) => {
      if (a.key === "__none__") return 1;
      if (b.key === "__none__") return -1;
      return a.label.localeCompare(b.label);
    });
    return out;
  }, [filtered, groupBy, locationGroups, roleGroups, firmwareGroups]);


const allFilteredMacs = useMemo(() => {
  const out: string[] = [];
  for (const d of filtered) {
    const mk = normalizeMac(d.mac);
    if (mk) out.push(mk);
  }
  return out;
}, [filtered]);

const allFilteredSet = useMemo(() => new Set(allFilteredMacs), [allFilteredMacs]);

const visibleMacs = useMemo(() => {
  const out: string[] = [];
  for (const b of grouped) {
    for (const d of b.devices) {
      const mk = normalizeMac(d.mac);
      if (mk) out.push(mk);
    }
  }
  return out;
}, [grouped]);

const effectiveSelectedMacs = useMemo(() => {
  if (selectionMode === "all_filtered") {
    return allFilteredMacs.filter((m) => !excludedSet.has(m));
  }
  return selectedMacs;
}, [selectionMode, allFilteredMacs, excludedSet, selectedMacs]);

const isMacSelected = (mac?: string) => {
  const mk = normalizeMac(mac);
  if (!mk) return false;
  if (selectionMode === "all_filtered") return !excludedSet.has(mk) && allFilteredSet.has(mk);
  return selectedSet.has(mk);
};

const effectiveSelectedCount = effectiveSelectedMacs.length;

const toggleSelectAllVisible = () => {
  const vis = visibleMacs;
  if (vis.length === 0) return;

  if (selectionMode === "all_filtered") {
    // In all_filtered mode, toggling "select all visible" means include/exclude the visible subset.
    const allVisibleSelected = vis.every((m) => !excludedSet.has(m));
    if (allVisibleSelected) {
      setSelectionExcluded((prev) => {
        const s = new Set(prev);
        for (const m of vis) s.add(m);
        return Array.from(s);
      });
    } else {
      setSelectionExcluded((prev) => {
        const s = new Set(prev);
        for (const m of vis) s.delete(m);
        return Array.from(s);
      });
    }
    return;
  }

  // manual mode
  const allSelected = vis.every((m) => selectedSet.has(m));
  if (allSelected) {
    setSelectedMacs((prev) => prev.filter((m) => !vis.includes(m)));
  } else {
    setSelectedMacs((prev) => {
      const s = new Set(prev);
      for (const m of vis) s.add(m);
      return Array.from(s);
    });
  }
};

const toggleSelectOne = (mac?: string) => {
  const mk = normalizeMac(mac);
  if (!mk) return;

  if (selectionMode === "all_filtered") {
    // In all_filtered mode: toggle exclusion
    setSelectionExcluded((prev) => {
      const s = new Set(prev);
      if (s.has(mk)) s.delete(mk);
      else s.add(mk);
      return Array.from(s);
    });
    return;
  }

  // manual mode
  setSelectedMacs((prev) => (prev.includes(mk) ? prev.filter((x) => x !== mk) : [...prev, mk]));
};

const clearSelection = () => {
  setSelectedMacs([]);
  setSelectionExcluded([]);
  setSelectionMode("manual");
};

const selectAllFiltered = () => {
  setSelectionMode("all_filtered");
  setSelectedMacs([]);
  setSelectionExcluded([]);
};

const buildMembershipsFromDevice = (d: UiDevice): Record<string, string[]> => {
  const byId: Record<string, Group> = {};
  for (const g of groups) byId[g.id] = g;
  const mem: Record<string, string[]> = {};
  for (const ug of d.groups || []) {
    const full = byId[ug.id];
    const kind = String((full as any)?.group_type || (full as any)?.kind || "").trim().toLowerCase();
    if (!kind) continue;
    mem[kind] = mem[kind] || [];
    if (!mem[kind].includes(ug.id)) mem[kind].push(ug.id);
  }
  mem["role"] = mem["role"] || [];
  mem["location"] = mem["location"] || [];
  mem["firmware"] = mem["firmware"] || [];
  mem["tag"] = mem["tag"] || [];
  mem["software"] = mem["software"] || [];
  return mem;
};

const applyBulkAction = async () => {
  const macs = effectiveSelectedMacs;
  if (macs.length === 0) return;
  setBulkBusy(true);
  setBulkErr("");
  const errors: string[] = [];
  try {
    if (bulkKind === "mute") {
      for (const mac of macs) {
        try {
          await muteAlerts(mac, bulkMuteMinutes);
        } catch (e) {
          errors.push(`${mac}: ${String(e)}`);
        }
      }
    } else if (bulkKind === "unmute") {
      for (const mac of macs) {
        try {
          await unmuteAlerts(mac);
        } catch (e) {
          errors.push(`${mac}: ${String(e)}`);
        }
      }
    } else if (bulkKind === "delete") {
      // Bulk delete Trusted devices (best-effort)
      for (const mac of macs) {
        try {
          await removeTrustedZ4(mac);
        } catch (e) {
          errors.push(`${mac}: ${String(e)}`);
        }
      }
    } else if (bulkKind === "tag_add" || bulkKind === "tag_remove") {
      if (bulkTagGroupIds.length === 0) throw new Error("Select one or more tag groups first.");
      for (const mac of macs) {
        try {
          const d = items.find((x) => normalizeMac(x.mac) === mac);
          if (!d) continue;
          const ipv4 = String(d.ip || "").trim();
          if (!ipv4) continue;

          const mem = buildMembershipsFromDevice(d);
          const cur = new Set<string>(mem["tag"] || []);
          if (bulkKind === "tag_add") {
            for (const id of bulkTagGroupIds) cur.add(id);
          } else {
            for (const id of bulkTagGroupIds) cur.delete(id);
          }
          mem["tag"] = Array.from(cur);

          const raw: any = d.raw as any;
          const name = String(raw?.name || d.displayName || "").trim();
          const dtype = String(raw?.dtype || d.type || "").trim();
          const comment = String(d.comment || "").trim();

          await upsertTrustedV2Z4({
            device: { mac, ipv4, name, dtype, comment },
            memberships: mem,
          });
        } catch (e) {
          errors.push(`${mac}: ${String(e)}`);
        }
      }
    } else if (bulkKind === "location" || bulkKind === "role" || bulkKind === "firmware") {
      if (!bulkTargetGroupId) throw new Error("Select a target group first.");
      for (const mac of macs) {
        try {
          const d = items.find((x) => normalizeMac(x.mac) === mac);
          if (!d) continue;
          const ipv4 = String(d.ip || "").trim();
          if (!ipv4) continue;

          const mem = buildMembershipsFromDevice(d);
          mem[bulkKind] = [bulkTargetGroupId];

          const raw: any = d.raw as any;
          const name = String(raw?.name || d.displayName || "").trim();
          const dtype = String(raw?.dtype || d.type || "").trim();
          const comment = String(d.comment || "").trim();

          await upsertTrustedV2Z4({
            device: { mac, ipv4, name, dtype, comment },
            memberships: mem,
          });
        } catch (e) {
          errors.push(`${mac}: ${String(e)}`);
        }
      }
    }

    await loadAll();

    // Close dialog even if we had partial failures; keep report in the UI.
    setBulkOpen(false);
    setBulkKind("none");
    setBulkTargetGroupId("");

    if (errors.length > 0) {
      const max = 12;
      const head = errors.slice(0, max);
      const more = errors.length > max ? `
...and ${errors.length - max} more` : "";
      setBulkErr(`Bulk action completed with ${errors.length} error(s):
${head.join('\n')}${more}`);
    } else {
      clearSelection();
    }
  } catch (e) {
    setBulkErr(String(e));
  } finally {
    setBulkBusy(false);
  }
};



  if (err) return <div style={{ color: "#f87171" }}>Error: {err}</div>;

  const currentFiltersState: TrustedFiltersState = {
    filterLocationId,
    filterRoleIds,
    filterFirmwareIds,
    filterTechnology,
    groupBy,
    sortBy,
  };

  const activeFilterCount =
    (filterLocationId ? 1 : 0) +
    (filterRoleIds.length ? filterRoleIds.length : 0) +
    (filterFirmwareIds.length ? filterFirmwareIds.length : 0) +
    (filterTechnology !== "all" ? 1 : 0);

  function savePresetsToStorage(next: FilterPreset[]) {
    setPresets(next);
    try {
      localStorage.setItem(PRESETS_KEY, JSON.stringify(next));
    } catch {
      // ignore
    }
  }

  function applyPreset(p: FilterPreset) {
    setFilterLocationId(p.state.filterLocationId || "");
    setFilterRoleIds(Array.isArray(p.state.filterRoleIds) ? p.state.filterRoleIds : []);
    setFilterFirmwareIds(Array.isArray(p.state.filterFirmwareIds) ? p.state.filterFirmwareIds : []);
    setFilterTechnology((p.state.filterTechnology || "all") as any);
    setGroupBy((p.state.groupBy || "none") as any);
    setSortBy((p.state.sortBy || "priority") as any);
    lastAppliedPreset.current = { ...p.state };
    setPresetDirty(false);
    setPresetPanelOpen(false);
  }

  function saveCurrentAsPreset() {
    const name = presetName.trim();
    if (!name) return;
    const now = Date.now();
    const next: FilterPreset[] = [
      { name, savedAt: now, state: currentFiltersState },
      ...presets.filter((x) => x.name.toLowerCase() !== name.toLowerCase()),
    ].slice(0, 50);
    savePresetsToStorage(next);
    lastAppliedPreset.current = { ...currentFiltersState };
    setPresetDirty(false);
    setPresetName("");
    setPresetPanelOpen(false);
  }

  function deletePreset(name: string) {
    const next = presets.filter((p) => p.name !== name);
    savePresetsToStorage(next);
  }


  return (
    <div className="trustedPage" style={{ display: "grid", gap: 14 }}>
      {/* Header */}
      <div className="cxManagedHero" style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 12, flexWrap: "wrap" }}>
        <div className="cxManagedHeroCopy">
          <div className="dashTitle3d" style={{ fontSize: 30, fontWeight: 900, lineHeight: 1.05 }}>
            {t("managed.title")}
          </div>
          <div
            style={{
              marginTop: 6,
              color: "#9ca3af",
              fontSize: 12,
              letterSpacing: 0.2,
            }}
          >
            {t("managed.subtitle")}
          </div>
        </div>

        <div className="cxStateRail" aria-label="Managed device workflow safety">
          <span className="cxStateRailLabel">{t("managed.control")}</span>
          <StatusPill tone="info">{t("managed.inventory")}</StatusPill>
          <StatusPill tone="ok">{t("managed.required")}</StatusPill>
          <StatusPill tone="stale">{t("managed.freshness")}</StatusPill>
        </div>

        <div className="cxManagedCommandBar" style={{ display: "flex", gap: 10, alignItems: "center", position: "relative" }}>
          {/* Filters toggle */}

          {/* Bulk actions */}
          <button
            onClick={() => {
              // Toggle bulk mode
              setBulkMode((v) => {
                const nv = !v;
                if (!nv) { setSelectedMacs([]); setSelectionMode("manual"); setSelectionExcluded([]); }
                return nv;
              });
            }}
            style={{
              padding: "8px 12px",
              borderRadius: 8,
              background: bulkMode ? "#f59e0b" : "#1f2937",
              color: bulkMode ? "#111827" : "#fff",
              border: "1px solid #334155",
              cursor: "pointer",
              fontWeight: 700,
              display: "inline-flex",
              alignItems: "center",
              gap: 8,
            }}
            title={bulkMode ? "Exit bulk actions" : "Bulk actions (multi-select)"}
          >
            Bulk Actions
            {bulkMode && effectiveSelectedCount > 0 ? (
              <span
                style={{
                  minWidth: 22,
                  height: 22,
                  borderRadius: 999,
                  background: "#111827",
                  border: "1px solid #334155",
                  display: "inline-flex",
                  alignItems: "center",
                  justifyContent: "center",
                  fontSize: 12,
                  fontWeight: 900,
                }}
              >
                {effectiveSelectedCount}
              </span>
            ) : null}
          </button>

          <button
            onClick={() => {
              setFilterPanelOpen((v) => !v);
              setPresetPanelOpen(false);
            }}
            style={{
              padding: "8px 12px",
              borderRadius: 8,
              background: filterPanelOpen ? "#2563eb" : "#1f2937",
              color: "#fff",
              border: "1px solid #334155",
              cursor: "pointer",
              fontWeight: 700,
              display: "inline-flex",
              alignItems: "center",
              gap: 8,
            }}
            title="Toggle filters"
          >
            Filter
            {activeFilterCount > 0 ? (
              <span
                style={{
                  minWidth: 22,
                  height: 22,
                  borderRadius: 999,
                  background: "#111827",
                  border: "1px solid #334155",
                  display: "inline-flex",
                  alignItems: "center",
                  justifyContent: "center",
                  fontSize: 12,
                  fontWeight: 900,
                }}
              >
                {activeFilterCount}
              </span>
            ) : null}
          </button>

          {/* Presets */}
          <button
            onClick={() => setPresetPanelOpen((v) => !v)}
            style={{
              padding: "8px 12px",
              borderRadius: 8,
              background: presetPanelOpen ? "#2563eb" : "#1f2937",
              color: "#fff",
              border: "1px solid #334155",
              cursor: "pointer",
              fontWeight: 700,
              display: "inline-flex",
              alignItems: "center",
              gap: 8,
            }}
            type="button"
            aria-haspopup="dialog"
            aria-expanded={presetPanelOpen}
            title="Filter presets"
          >
            Presets
            {presetDirty ? <span style={{ color: "#facc15" }}>●</span> : null}
          </button>

          {presetPanelOpen ? createPortal(
            <Modal open={presetPanelOpen} title="Filter Presets" size="sm" onClose={() => setPresetPanelOpen(false)}>
              <div style={{ display: "grid", gap: 8, marginBottom: 12 }}>
                <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 700 }}>Save current filters</div>
                <div style={{ display: "flex", gap: 8 }}>
                  <input
                    value={presetName}
                    onChange={(e) => setPresetName(e.target.value)}
                    placeholder="Preset name..."
                    aria-label="Preset name"
                    style={{
                      flex: 1,
                      minWidth: 0,
                      padding: "8px 10px",
                      borderRadius: 8,
                      border: "1px solid #334155",
                      background: "#0b1220",
                      color: "#e5e7eb",
                    }}
                  />
                  <button
                    onClick={saveCurrentAsPreset}
                    disabled={!presetName.trim()}
                    style={{
                      padding: "8px 12px",
                      borderRadius: 8,
                      background: presetName.trim() ? "#22c55e" : "#1f2937",
                      color: presetName.trim() ? "#000" : "#94a3b8",
                      border: "1px solid #334155",
                      cursor: presetName.trim() ? "pointer" : "not-allowed",
                      fontWeight: 800,
                    }}
                  >
                    Save
                  </button>
                </div>
              </div>

              <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 700, marginBottom: 6 }}>Saved presets</div>
              <div style={{ maxHeight: 240, overflow: "auto", border: "1px solid #334155", borderRadius: 10 }}>
                {presets.length === 0 ? (
                  <div style={{ padding: 10, color: "#94a3b8" }}>No presets saved yet.</div>
                ) : (
                  presets.map((p) => (
                    <div
                      key={p.name}
                      style={{
                        display: "flex",
                        justifyContent: "space-between",
                        alignItems: "center",
                        padding: "10px 10px",
                        borderBottom: "1px solid #1f2937",
                      }}
                    >
                      <div style={{ display: "grid", minWidth: 0, overflowWrap: "anywhere" }}>
                        <span style={{ fontWeight: 800 }}>{p.name}</span>
                        <span style={{ fontSize: 12, color: "#64748b" }}>{new Date(p.savedAt).toLocaleString()}</span>
                      </div>
                      <div style={{ display: "flex", gap: 8 }}>
                        <button
                          onClick={() => applyPreset(p)}
                          style={{
                            padding: "6px 10px",
                            borderRadius: 8,
                            background: "#2563eb",
                            color: "#fff",
                            border: "1px solid #334155",
                            cursor: "pointer",
                            fontWeight: 800,
                          }}
                        >
                          Load
                        </button>
                        <button
                          onClick={() => deletePreset(p.name)}
                          style={{
                            padding: "6px 10px",
                            borderRadius: 8,
                            background: "#111827",
                            color: "#f87171",
                            border: "1px solid #334155",
                            cursor: "pointer",
                            fontWeight: 800,
                          }}
                        >
                          Delete
                        </button>
                      </div>
                    </div>
                  ))
                )}
              </div>
            </Modal>,
            document.body,
          ) : null}

          {/* Add manual */}
          <button
            onClick={() => {
              setEditItem(null);
              setModalOpen(true);
            }}
            style={{ padding: "8px 16px", fontWeight: 700 }}
          >
            + Add Manual
          </button>
        </div>
      </div>

      <div className="cxManagedKpis" aria-label="Managed inventory overview">
        <div className="cxManagedKpi"><span>{t("uxR7.managed_kpis.managed")}</span><strong>{items.length}</strong><small>{t("uxR7.managed_kpis.total_inventory")}</small></div>
        <div className="cxManagedKpi"><span>{t("uxR7.managed_kpis.visible")}</span><strong>{filtered.length}</strong><small>{activeFilterCount > 0 ? `${activeFilterCount} ${t(activeFilterCount === 1 ? "uxR7.managed_kpis.active_filter" : "uxR7.managed_kpis.active_filters")}` : t("uxR7.managed_kpis.no_filters")}</small></div>
        <div className="cxManagedKpi isHealthy"><span>{t("uxR7.managed_kpis.monitoring_fresh")}</span><strong>{items.filter((d) => d.monitorState === "fresh").length}</strong><small>{t("uxR7.managed_kpis.current_monitoring")}</small></div>
        <div className="cxManagedKpi isAttention"><span>{t("uxR7.managed_kpis.needs_attention")}</span><strong>{items.filter((d) => d.monitorState === "stale" || d.monitorState === "unknown" || d.monitorState === "error").length}</strong><small>{t("uxR7.managed_kpis.attention_hint")}</small></div>
      </div>

      {/* Filter summary bar (always visible when filters active) */}
      {activeFilterCount > 0 ? (
        <div
          style={{
            display: "flex",
            flexWrap: "wrap",
            gap: 8,
            alignItems: "center",
            background: "#0b1220",
            border: "1px solid #1f2937",
            borderRadius: 10,
            padding: "10px 12px",
          }}
        >
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 800, marginRight: 6 }}>Filters:</div>

          {filterLocationId ? (
            <span
              style={{
                display: "inline-flex",
                alignItems: "center",
                gap: 8,
                background: "#111827",
                border: "1px solid #334155",
                padding: "4px 10px",
                borderRadius: 999,
                color: "#e5e7eb",
                fontSize: 12,
                fontWeight: 800,
              }}
            >
              Location: {locationGroups.find((g) => g.id === filterLocationId)?.name || filterLocationId}
              <button
                onClick={() => setFilterLocationId("")}
                style={{ background: "transparent", border: "none", color: "#94a3b8", cursor: "pointer", fontWeight: 900 }}
                title="Clear location"
              >
                ✕
              </button>
            </span>
          ) : null}

          {filterRoleIds.map((id) => (
            <span
              key={`role:${id}`}
              style={{
                display: "inline-flex",
                alignItems: "center",
                gap: 8,
                background: "#111827",
                border: "1px solid #334155",
                padding: "4px 10px",
                borderRadius: 999,
                color: "#e5e7eb",
                fontSize: 12,
                fontWeight: 800,
              }}
            >
              Role: {roleGroups.find((g) => g.id === id)?.name || id}
              <button
                onClick={() => setFilterRoleIds((prev) => prev.filter((x) => x !== id))}
                style={{ background: "transparent", border: "none", color: "#94a3b8", cursor: "pointer", fontWeight: 900 }}
                title="Remove role"
              >
                ✕
              </button>
            </span>
          ))}

          {filterFirmwareIds.map((id) => (
            <span
              key={`firmware:${id}`}
              style={{
                display: "inline-flex",
                alignItems: "center",
                gap: 8,
                background: "#111827",
                border: "1px solid #334155",
                padding: "4px 10px",
                borderRadius: 999,
                color: "#e5e7eb",
                fontSize: 12,
                fontWeight: 800,
              }}
            >
              Firmware: {firmwareGroups.find((g) => g.id === id)?.name || id}
              <button
                onClick={() => setFilterFirmwareIds((prev) => prev.filter((x) => x !== id))}
                style={{ background: "transparent", border: "none", color: "#94a3b8", cursor: "pointer", fontWeight: 900 }}
                title="Remove firmware"
              >
                ✕
              </button>
            </span>
          ))}

          {filterTechnology !== "all" ? (
            <span
              style={{
                display: "inline-flex",
                alignItems: "center",
                gap: 8,
                background: "#111827",
                border: "1px solid #334155",
                padding: "4px 10px",
                borderRadius: 999,
                color: "#e5e7eb",
                fontSize: 12,
                fontWeight: 800,
              }}
            >
              Technology: {filterTechnology}
              <button
                onClick={() => setFilterTechnology("all")}
                style={{ background: "transparent", border: "none", color: "#94a3b8", cursor: "pointer", fontWeight: 900 }}
                title="Clear technology"
              >
                ✕
              </button>
            </span>
          ) : null}

          <div style={{ flex: 1 }} />

          <button
            onClick={() => {
              setFilterLocationId("");
              setFilterRoleIds([]);
              setFilterFirmwareIds([]);
              setFilterTechnology("all");
              setGroupBy("none");
              setSortBy("priority");
              lastAppliedPreset.current = null;
              setPresetDirty(false);
            }}
            style={{
              padding: "6px 10px",
              borderRadius: 8,
              background: "#1f2937",
              color: "#fff",
              border: "1px solid #334155",
              cursor: "pointer",
              fontWeight: 800,
            }}
          >
            Clear all
          </button>
        </div>
      ) : null}

      {/* Filters */}
      {filterPanelOpen ? (
      <div
        style={{
          display: "grid",
          gridTemplateColumns: "repeat(6, minmax(0, 1fr))",
          gap: 12,
          alignItems: "start",
          background: "#0b1220",
          border: "1px solid #1f2937",
          borderRadius: 10,
          padding: 12,
        }}
      >
        {/* Location (single) */}
        <div style={{ display: "grid", gap: 6 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600 }}>Location</div>
          <select
            value={filterLocationId}
            onChange={(e) => setFilterLocationId(e.target.value)}
            style={{
              padding: "8px 10px",
              borderRadius: 8,
              border: "1px solid #334155",
              background: "#0b1220",
              color: "#e5e7eb",
            }}
          >
            <option value="">All locations</option>
            {locationGroups.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>
        </div>

        {/* Role (multi) */}
        <div style={{ display: "grid", gap: 6 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600 }}>Role</div>
          <div style={{ maxHeight: 148, overflow: "auto", padding: 8, borderRadius: 8, border: "1px solid #334155" }}>
            <GroupMultiSelect groups={roleGroups as any} value={filterRoleIds} onChange={setFilterRoleIds} />
          </div>
        </div>

        {/* Firmware (multi) */}
        <div style={{ display: "grid", gap: 6 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600 }}>Firmware</div>
          <div style={{ maxHeight: 148, overflow: "auto", padding: 8, borderRadius: 8, border: "1px solid #334155" }}>
            <GroupMultiSelect groups={firmwareGroups as any} value={filterFirmwareIds} onChange={setFilterFirmwareIds} />
          </div>
        </div>

        {/* Technology */}
        <div style={{ display: "grid", gap: 6 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600 }}>Technology</div>
          <select
            value={filterTechnology}
            onChange={(e) => setFilterTechnology(e.target.value as any)}
            style={{
              padding: "8px 10px",
              borderRadius: 8,
              border: "1px solid #334155",
              background: "#0b1220",
              color: "#e5e7eb",
            }}
          >
            <option value="all">All</option>
            <option value="has">Has Technology</option>
            <option value="upstream">Upstream only</option>
            <option value="downstream">Downstream only</option>
          </select>
        </div>

        {/* Group + Sort */}
        <div style={{ display: "grid", gap: 6 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600 }}>Group by</div>
          <select
            value={groupBy}
            onChange={(e) => setGroupBy(e.target.value as any)}
            style={{
              padding: "8px 10px",
              borderRadius: 8,
              border: "1px solid #334155",
              background: "#0b1220",
              color: "#e5e7eb",
            }}
          >
            <option value="none">None</option>
            <option value="location">Location</option>
            <option value="role">Role</option>
            <option value="firmware">Firmware</option>
          </select>

          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600, marginTop: 8 }}>Sort by</div>
          <select
            value={sortBy}
            onChange={(e) => setSortBy(e.target.value as any)}
            style={{
              padding: "8px 10px",
              borderRadius: 8,
              border: "1px solid #334155",
              background: "#0b1220",
              color: "#e5e7eb",
            }}
          >
            <option value="priority">Priority</option>
            <option value="name">Name</option>
            <option value="last_seen">Last Seen</option>
            <option value="added_at">Added At</option>
          </select>
        </div>

        {/* Clear */}
        <div style={{ display: "grid", gap: 6 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 600 }}>Actions</div>
          <button
            onClick={() => {
              setFilterLocationId("");
              setFilterRoleIds([]);
              setFilterFirmwareIds([]);
              setFilterTechnology("all");
              setGroupBy("none");
              setSortBy("priority");
            }}
            style={{
              padding: "8px 10px",
              borderRadius: 8,
              background: "#1f2937",
              color: "#fff",
              border: "1px solid #334155",
              cursor: "pointer",
              height: 40,
              alignSelf: "start",
            }}
          >
            Clear all
          </button>

          <div style={{ fontSize: 12, color: "#64748b" }}>
            Showing <b>{filtered.length}</b> devices
          </div>
        </div>
	    </div>
	  ) : null}

	  {/* Toolbar: Search + Compact + Alignment */}
      <div
        style={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
          gap: 12,
        }}
      >
        <input
          placeholder="Search devices..."
          value={query}
          onChange={e => setQuery(e.target.value)}
          style={{
            padding: "10px 12px",
            borderRadius: 8,
            width: 320,
            border: "1px solid #334155",
            background: "#0b1220",
            color: "#e5e7eb",
          }}
        />

        <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
          <div style={{ position: "relative" }}>
            <button
              title="Table alignment"
              onClick={() => setShowAlignPanel((v) => !v)}
              style={{
                padding: "8px 12px",
                borderRadius: 8,
                background: showAlignPanel ? "#2563eb" : "#1f2937",
                color: "#fff",
                border: "1px solid #334155",
                cursor: "pointer",
                fontWeight: 800,
              }}
            >
              Align
            </button>

            {showAlignPanel ? (
              <div
                style={{
                  position: "absolute",
                  right: 0,
                  top: "calc(100% + 10px)",
                  width: 320,
                  padding: 12,
                  borderRadius: 12,
                  border: "1px solid rgba(51,65,85,0.9)",
                  background: "rgba(9,13,22,0.98)",
                  boxShadow: "0 18px 60px rgba(0,0,0,0.45)",
                  zIndex: 50,
                }}
              >
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", marginBottom: 10 }}>
                  <div style={{ fontWeight: 900, color: "#e5e7eb" }}>Alignment</div>
                  <button
                    onClick={() => {
                      const base: Record<ColumnKey, Align> = {
                        device: "left",
                        firmware: "left",
                        mac: "left",
                        ip: "left",
                        groups: "left",
                        notes: "left",
                        status: "left",
                        actions: "left",
                      };
                      try {
                        window.localStorage.setItem(COL_ALIGN_KEY, JSON.stringify(base));
                      } catch {
                        // ignore
                      }
                      setColAlign(base);
                    }}
                    style={{
                      padding: "6px 10px",
                      borderRadius: 10,
                      border: "1px solid #334155",
                      background: "#0b1220",
                      color: "#e5e7eb",
                      fontWeight: 800,
                      cursor: "pointer",
                    }}
                    title="Reset alignments"
                  >
                    Reset
                  </button>
                </div>

                {(
                  [
                    { key: "device" as const, label: "Device" },
                    { key: "firmware" as const, label: "Firmware" },
                    { key: "mac" as const, label: "MAC" },
                    { key: "ip" as const, label: "IP" },
                    { key: "groups" as const, label: "Groups" },
                    { key: "notes" as const, label: "Notes" },
                    { key: "status" as const, label: "Status" },
                    { key: "actions" as const, label: "Actions" },
                  ]
                ).map((c) => (
                  <div key={c.key} style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10, marginTop: 8 }}>
                    <div style={{ color: "#94a3b8", fontWeight: 700, fontSize: 12 }}>{c.label}</div>
                    <select
                      value={colAlign[c.key]}
                      onChange={(e) => setOneAlign(c.key, e.target.value as Align)}
                      style={{
                        padding: "6px 10px",
                        borderRadius: 10,
                        border: "1px solid #334155",
                        background: "#0b1220",
                        color: "#e5e7eb",
                        fontWeight: 800,
                        width: 160,
                      }}
                    >
                      <option value="left">Left</option>
                      <option value="center">Center</option>
                      <option value="right">Right</option>
                    </select>
                  </div>
                ))}

                <div style={{ marginTop: 10, fontSize: 12, color: "#64748b" }}>Saved locally in your browser.</div>
              </div>
            ) : null}
          </div>

          <button
          title="Compact view"
          onClick={() => setCompact(v => !v)}
          style={{
            padding: "8px 12px",
            borderRadius: 8,
            background: compact ? "#2563eb" : "#1f2937",
            color: "#fff",
            border: "1px solid #334155",
            cursor: "pointer",
          }}
        >
          ☰
        </button>

        </div>
	  </div>



{/* Bulk Actions */}
{bulkMode ? (
  <div
    style={{
      marginTop: 12,
      marginBottom: 8,
      padding: "10px 12px",
      borderRadius: 10,
      border: "1px solid #334155",
      background: "#0f172a",
      display: "flex",
      alignItems: "center",
      justifyContent: "space-between",
      gap: 12,
      flexWrap: "wrap",
    }}
  >
    <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
      <span style={{ fontWeight: 900 }}>{effectiveSelectedCount}</span>
      <span style={{ color: "#94a3b8", fontWeight: 700 }}>selected</span>
      <span style={{ color: "#64748b", fontWeight: 800 }}>• {selectionMode === "all_filtered" ? "All filtered" : "Manual"}</span>
      <button
        onClick={selectAllFiltered}
        style={{ padding: "6px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e5e7eb", fontWeight: 800 }}
        title="Select all devices matching current filters (across all pages)"
      >
        Select all filtered ({filtered.length})
      </button>
      <button
        onClick={toggleSelectAllVisible}
        style={{ padding: "6px 10px", borderRadius: 8, border: "1px solid #334155", background: "#111827", color: "#e5e7eb", fontWeight: 800 }}
        title="Toggle select all visible rows"
      >
        Select all visible
      </button>
      <button
        onClick={clearSelection}
        style={{ padding: "6px 10px", borderRadius: 8, border: "1px solid #334155", background: "#111827", color: "#e5e7eb", fontWeight: 800 }}
        title="Clear selection"
      >
        Clear
      </button>
    </div>

    <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
      <button
        onClick={() => {
          setBulkKind("mute");
          setBulkMuteMinutes(15);
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#1f2937", border: "1px solid #334155", color: "#e5e7eb", fontWeight: 800 }}
      >
        Mute 15m
      </button>
      <button
        onClick={() => {
          setBulkKind("mute");
          setBulkMuteMinutes(60);
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#1f2937", border: "1px solid #334155", color: "#e5e7eb", fontWeight: 800 }}
      >
        Mute 1h
      </button>
      <button
        onClick={() => {
          setBulkKind("mute");
          setBulkMuteMinutes(1440);
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#1f2937", border: "1px solid #334155", color: "#e5e7eb", fontWeight: 800 }}
      >
        Mute 24h
      </button>
      <button
        onClick={() => {
          setBulkKind("unmute");
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#1f2937", border: "1px solid #334155", color: "#e5e7eb", fontWeight: 800 }}
      >
        Unmute
      </button>

      <button
        onClick={() => {
          setBulkKind("tag_add");
          setBulkTagGroupIds([]);
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#111827", border: "1px solid #334155", color: "#e5e7eb", fontWeight: 800 }}
      >
        Tags +
      </button>
      <button
        onClick={() => {
          setBulkKind("tag_remove");
          setBulkTagGroupIds([]);
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#111827", border: "1px solid #334155", color: "#e5e7eb", fontWeight: 800 }}
      >
        Tags -
      </button>
      <button
        onClick={() => {
          if (!effectiveSelectedMacs.length) return;
          navigate("/reboot-operations", {state: {selectedMacs: effectiveSelectedMacs}});
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#7c3aed", border: "1px solid #6d28d9", color: "#fff", fontWeight: 900 }}
      >
        Reboot selected
      </button>

      <button
        onClick={() => {
          setBulkKind("delete");
          setBulkDeleteTyped("");
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#3b0a0a", border: "1px solid #7f1d1d", color: "#fecaca", fontWeight: 900 }}
      >
        Delete
      </button>

      <button
        onClick={() => {
          setBulkKind("location");
          setBulkTargetGroupId("");
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#2563eb", border: "1px solid #334155", color: "#fff", fontWeight: 900 }}
      >
        Set Location
      </button>
      <button
        onClick={() => {
          setBulkKind("role");
          setBulkTargetGroupId("");
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#2563eb", border: "1px solid #334155", color: "#fff", fontWeight: 900 }}
      >
        Set Role
      </button>
      <button
        onClick={() => {
          setBulkKind("firmware");
          setBulkTargetGroupId("");
          setBulkOpen(true);
          setBulkConfirm(false);
          setBulkErr("");
        }}
        style={{ padding: "6px 10px", borderRadius: 8, background: "#2563eb", border: "1px solid #334155", color: "#fff", fontWeight: 900 }}
      >
        Set Firmware
      </button>
    </div>
  </div>
) : null}

{/* Bulk Action Dialog */}
{bulkOpen ? (
  <div
    onClick={() => {
      if (bulkBusy) return;
      setBulkOpen(false);
      setBulkErr("");
    }}
    style={{
      position: "fixed",
      inset: 0,
      background: "rgba(0,0,0,0.6)",
      display: "flex",
      alignItems: "center",
      justifyContent: "center",
      zIndex: 1200,
      padding: 16,
    }}
  >
    <div
      onClick={(e) => e.stopPropagation()}
      style={{
        width: "min(560px, 100%)",
        background: "#0a1020",
        border: "1px solid #1f2937",
        borderRadius: 14,
        padding: 16,
        color: "#e5e7eb",
        boxShadow: "0 20px 60px rgba(0,0,0,0.45)",
      }}
    >
      <div style={{ display: "flex", justifyContent: "space-between", gap: 12 }}>
        <div style={{ fontSize: 16, fontWeight: 900 }}>
          {bulkKind === "mute"
            ? `Bulk mute (${bulkMuteMinutes} minutes)`
            : bulkKind === "unmute"
            ? "Bulk unmute alerts"
            : bulkKind === "location"
            ? "Bulk set location"
            : bulkKind === "role"
            ? "Bulk set role"
            : bulkKind === "firmware"
            ? "Bulk set firmware"
            : "Bulk action"}
        </div>
        <button
          onClick={() => {
            if (bulkBusy) return;
            setBulkOpen(false);
            setBulkConfirm(false);
            setBulkErr("");
          }}
        >
          ✕
        </button>
      </div>

      <div style={{ marginTop: 10, color: "#cbd5e1" }}>
        Apply to <b>{effectiveSelectedCount}</b> device(s)
      </div>

      <div style={{ marginTop: 10, padding: 10, border: "1px solid #1f2937", borderRadius: 12, background: "#0b1220" }}>
        <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 800, marginBottom: 6 }}>Selection preview</div>
        <div style={{ fontSize: 13, color: "#e5e7eb" }}>
          Mode: <b>{selectionMode === "all_filtered" ? "All filtered" : "Manual"}</b>
        </div>
        <div style={{ fontSize: 12, color: "#cbd5e1", marginTop: 6, lineHeight: 1.6 }}>
          Examples: {effectiveSelectedMacs.slice(0, 5).map((m) => (
            <code key={m} style={{ padding: "2px 6px", border: "1px solid #334155", borderRadius: 8, marginRight: 6, background: "#0a1020" }}>
              {m}
            </code>
          ))}
          {effectiveSelectedCount > 5 ? (
            <span style={{ color: "#94a3b8", fontWeight: 700 }}>… +{effectiveSelectedCount - 5} more</span>
          ) : null}
        </div>
        {selectionMode === "all_filtered" ? (
          <div style={{ marginTop: 8, fontSize: 12, color: "#94a3b8" }}>
            Tip: You can uncheck individual devices to exclude them from the action.
          </div>
        ) : null}
      </div>


      {bulkKind === "location" ? (
        <div style={{ marginTop: 12 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 800, marginBottom: 6 }}>Location</div>
          <GroupSingleSelect
            groups={locationGroups}
            value={bulkTargetGroupId ? [bulkTargetGroupId] : []}
            onChange={(id) => setBulkTargetGroupId(id)}
            placeholder="Select location"
          />
        </div>
      ) : null}

      {bulkKind === "role" ? (
        <div style={{ marginTop: 12 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 800, marginBottom: 6 }}>Role</div>
          <GroupSingleSelect
            groups={roleGroups}
            value={bulkTargetGroupId ? [bulkTargetGroupId] : []}
            onChange={(id) => setBulkTargetGroupId(id)}
            placeholder="Select role"
          />
        </div>
      ) : null}

      {bulkKind === "firmware" ? (
        <div style={{ marginTop: 12 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 800, marginBottom: 6 }}>Firmware</div>
          <GroupSingleSelect
            groups={firmwareGroups}
            value={bulkTargetGroupId ? [bulkTargetGroupId] : []}
            onChange={(id) => setBulkTargetGroupId(id)}
            placeholder="Select firmware"
          />
        </div>
      ) : null}

      {(bulkKind === "tag_add" || bulkKind === "tag_remove") ? (
        <div style={{ marginTop: 12 }}>
          <div style={{ fontSize: 12, color: "#94a3b8", fontWeight: 800, marginBottom: 6 }}>
            Tags ({bulkKind === "tag_add" ? "Add" : "Remove"})
          </div>
          <GroupMultiSelect groups={tagGroups} value={bulkTagGroupIds} onChange={setBulkTagGroupIds} />
          <div style={{ marginTop: 6, fontSize: 12, color: "#94a3b8" }}>
            Select one or more tag groups.
          </div>
        </div>
      ) : null}

      {bulkKind === "delete" ? (
        <div style={{ marginTop: 12 }}>
          <div style={{ fontSize: 12, color: "#fca5a5", fontWeight: 900, marginBottom: 6 }}>Danger Zone</div>
          <div style={{ fontSize: 12, color: "#cbd5e1", lineHeight: 1.6 }}>
            This will permanently remove the selected devices from Trusted.
          </div>
          <div style={{ marginTop: 8, fontSize: 12, color: "#cbd5e1" }}>
            Type <b>DELETE</b> to confirm:
          </div>
          <input
            value={bulkDeleteTyped}
            onChange={(e) => setBulkDeleteTyped(e.target.value)}
            placeholder="DELETE"
            style={{ width: "100%", marginTop: 6, padding: "8px 10px", borderRadius: 10, border: "1px solid #334155", background: "#0b1220", color: "#e5e7eb", fontWeight: 800 }}
          />
        </div>
      ) : null}

      {bulkErr ? (
        <div style={{ marginTop: 12, color: "#f87171", whiteSpace: "pre-wrap" }}>{bulkErr}</div>
      ) : null}

      <div style={{ marginTop: 12, display: "flex", alignItems: "center", gap: 8, color: "#cbd5e1" }}>
        <input
          type="checkbox"
          checked={bulkConfirm}
          onChange={(e) => setBulkConfirm(e.target.checked)}
          disabled={bulkBusy}
        />
        <div style={{ fontSize: 12 }}>I understand this will update multiple devices.</div>
      </div>

      <div style={{ display: "flex", justifyContent: "flex-end", gap: 10, marginTop: 14 }}>
        <button
          onClick={() => {
            if (bulkBusy) return;
            setBulkOpen(false);
            setBulkConfirm(false);
            setBulkErr("");
          }}
        >
          Cancel
        </button>
        <button
          onClick={() => {
            if (bulkBusy) return;
            applyBulkAction();
          }}
          style={{
            background: "#2563eb",
            border: "1px solid rgba(255,255,255,0.12)",
            color: "#fff",
            fontWeight: 900,
          }}
          disabled={
            bulkBusy ||
            !bulkConfirm ||
            (bulkKind === "delete" && bulkDeleteTyped.trim().toUpperCase() !== "DELETE") ||
            ((bulkKind === "tag_add" || bulkKind === "tag_remove") && bulkTagGroupIds.length === 0)
          }
        >
          {bulkBusy ? "Working..." : "Apply"}
        </button>
      </div>
    </div>
  </div>
) : null}


      {/* Table */}
      <div className="trustedTableOuter">
        <div className="trustedTableScroll">
          <table className={`trustedTable ${compact ? "trustedTableCompact" : ""}`}>
            <thead>
              <tr>
                {bulkMode ? (
                  <th className="trustedTh trustedThCheck" style={{ width: 38 }}>
                    <input
                      type="checkbox"
                      checked={visibleMacs.length > 0 && visibleMacs.every((m) => isMacSelected(m))}
                      onChange={toggleSelectAllVisible}
                      title="Select all visible"
                    />
                  </th>
                ) : null}


				{(
				  [
					{ key: "device" as const, label: "Device" },
					{ key: "firmware" as const, label: "Firmware / Priority" },
					{ key: "mac" as const, label: "MAC Address" },
					{ key: "ip" as const, label: "IP Address" },
					{ key: "groups" as const, label: "Groups" },
					{ key: "notes" as const, label: "Notes" },
					{ key: "status" as const, label: "Status" },
					{ key: "actions" as const, label: "Actions" },
				  ]
				).map((c) => (
				  <th key={c.key} className="trustedTh" style={{ textAlign: colAlign[c.key] }}>
					{c.label}
				  </th>
				))}
              </tr>
            </thead>

          <tbody>
            {grouped.map((bucket) => (
              <Fragment key={bucket.key}>
                {bucket.label ? (
                  <tr>
                    <td colSpan={bulkMode ? 9 : 8} className="trustedBucketCell">
                      {bucket.label} <span className="trustedBucketCount">({bucket.devices.length})</span>
                    </td>
                  </tr>
                ) : null}

                {bucket.devices.map((d) => {
                  const mk = normalizeMac(d.mac);
                  const muteUntil = mk ? muteMap[mk] : undefined;
                  const muteUntilMs = muteUntil ? Date.parse(String(muteUntil)) : NaN;
                  const isMuted = !!muteUntil && Number.isFinite(muteUntilMs) && muteUntilMs > Date.now();
                  return (
                    <tr key={d.mac} className="trustedRow" style={rowSeverityStyle(d)}>
                      {bulkMode ? (
                      <td>
                        <input type="checkbox" checked={isMacSelected(mk)} onChange={() => toggleSelectOne(d.mac)} />
                      </td>
                    ) : null}
					  <td style={{ textAlign: colAlign.device }}>
                        <div>{d.displayName || "-"}</div>
                        {d.loopStatus === "LOOP" && (
                          <div style={{ marginTop: 3, fontSize: 11, fontWeight: 900, color: "#ff7a86" }}>
                            ⚠ AP REPORTED LOOP{d.loopDetail ? ` · ${d.loopDetail}` : ""}
                          </div>
                        )}
                      </td>
					  <td style={{ textAlign: colAlign.firmware }}>
						<div
						  className="trustedFwCell"
						  style={{
							justifyContent: colAlign.firmware === "right" ? "flex-end" : colAlign.firmware === "center" ? "center" : "flex-start",
						  }}
						>
                          <span className="trustedFwName">{(() => {
                            const fwIds = readGroupIdsByType(d, "firmware");
                            const fw = fwIds?.[0] ? getGroupMeta(fwIds[0]) : undefined;
                            return fw?.name || "—";
                          })()}</span>
						  {(() => {
							const k = normalizeMac(d.mac);
							const mark = k ? topoMarks[k] : undefined;
							return <TopologyTreeIcon mark={mark} />;
						  })()}
                          <PriorityIcon priority={d.effectivePriority} />

                          {/* Tag groups (type=tag) are shown here (with Firmware/Priority) to keep the table compact. */}
                          {(() => {
                            const tagIds = readGroupIdsByType(d, "tag");
                            if (!tagIds || tagIds.length === 0) return null;
                            return (
                              <div className="trustedTagInline">
                                {tagIds.map((id) => {
                                  const meta = getGroupMeta(id);
                                  const name = meta?.name || String(id);
                                  return <GroupChip key={`tag-inline-${d.mac}-${id}`} name={name} color={meta?.color} />;
                                })}
                              </div>
                            );
                          })()}
                        </div>
                      </td>
				  <td style={{ textAlign: colAlign.mac }}>{d.mac}</td>
				  <td style={{ textAlign: colAlign.ip }}>{d.ip || "-"}</td>

                  {/* Group read-only */}
				  <td className="trustedGroupsCell" style={{ textAlign: colAlign.groups }}>
                    {(() => {
                      const roleIds = readGroupIdsByType(d, "role");
                      const locationIds = readGroupIdsByType(d, "location");

                      const renderKind = (label: string, ids: string[], labelColor: string) => {
                        if (!ids || ids.length === 0) return null;
                        return (
                          <div className="trustedGroupRow">
                            <span className="trustedGroupLabel" style={{ color: labelColor }}>
                              {label}
                            </span>
                            <div className="trustedGroupChips">
                              {ids.map((id) => {
                                const meta = getGroupMeta(id);
                                const name = meta?.name || String(id);
                                return <GroupChip key={`${label}-${id}`} name={name} color={meta?.color} />;
                              })}
                            </div>
                          </div>
                        );
                      };

                      const hasAny = (roleIds?.length || 0) + (locationIds?.length || 0) > 0;
                      if (!hasAny) return "-";

                      return (
                        <div className="trustedGroupsStack">
                          {renderKind("ROLE", roleIds, "#93c5fd")}
                          {renderKind("LOCATION", locationIds, "#6ee7b7")}
                        </div>
                      );
                    })()}
                  </td>

				  <td className="trustedNotesCell" style={{ textAlign: colAlign.notes }}>
                    <InlineComment
                      value={d.comment}
                      onSave={async c => {
                        await updateTrustedCommentZ4(d.mac!, c);
                        await loadAll();
                      }}
                    />
                  </td>

				                  <td style={{ textAlign: colAlign.status }}>
			                    <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
			                      {d.loopStatus === "LOOP" ? (
			                        <span
			                          title={d.loopDetail ? `AP reported LOOP: ${d.loopDetail}` : "AP reported LOOP"}
			                          style={{
			                            padding: "3px 10px",
			                            borderRadius: 999,
			                            background: "#dc2626",
			                            border: "1px solid #fca5a5",
			                            boxShadow: "0 0 14px rgba(239,68,68,0.35)",
			                            color: "#fff",
			                            fontSize: 12,
			                            fontWeight: 950,
			                          }}
			                        >
			                          ⚠ LOOP{d.loopDetail ? ` · ${d.loopDetail}` : ""}
			                        </span>
			                      ) : d.loopStatus === "NORMAL" ? (
			                        <span
			                          title="AP reported NORMAL"
			                          style={{
			                            padding: "2px 8px",
			                            borderRadius: 999,
			                            border: "1px solid rgba(34,197,94,0.35)",
			                            background: "rgba(34,197,94,0.10)",
			                            color: "#86efac",
			                            fontSize: 11,
			                            fontWeight: 800,
			                          }}
			                        >
			                          ✓ NORMAL
			                        </span>
			                      ) : null}
			                      <StatusBadge status={d.status} />
                              <MonitoringBadge state={d.monitorState} />
			                      <RttBadge ms={d.rttMs} level={d.rttLevel} />
			                      {isMuted ? (
			                        <span
			                          title={muteUntil ? `Muted until ${new Date(muteUntilMs).toLocaleString()}` : "Muted"}
			                          style={{
			                            padding: "2px 10px",
			                            borderRadius: 999,
			                            background: "#64748b",
			                            color: "#fff",
			                            fontSize: 12,
			                            fontWeight: 700,
			                          }}
			                        >
			                          Muted
			                        </span>
			                      ) : null}
			                    </div>
			                  </td>

				  <td style={{ textAlign: colAlign.actions }}>
					<div
					  style={{
						display: "flex",
						justifyContent: colAlign.actions === "right" ? "flex-end" : colAlign.actions === "center" ? "center" : "flex-start",
					  }}
					>
			    <QuickActions
                      ip={d.ip}
                      mac={d.mac!}
                      disableCopy
                      onPing={() => {
                        const deviceId = d.mac!;
                        setPingWindows((prev) => {
                          // already open? just focus
                          const idx = prev.findIndex((w) => w.deviceId === deviceId);
                          if (idx >= 0) {
                            const z = ++nextZ.current;
                            const next = [...prev];
                            next[idx] = { ...next[idx], z };
                            return next;
                          }
                          if (prev.length >= 5) {
                            toast.warning("You can open up to 5 live graphs at the same time.");
                            return prev;
                          }
                          const z = ++nextZ.current;
                          const x = 24 + (prev.length % 5) * 28;
                          const y = 96 + (prev.length % 5) * 18;
                          return [...prev, { deviceId, title: d.displayName || "Live Ping", ip: d.ip, x, y, z }];
                        });
                      }}
                      moreItems={
                        [
                          {
                            label: "Open in Topology",
                            onClick: () => {
                              const mac = d.mac || "";
                              if (!mac) return;
                              window.location.assign(`/topology?mac=${encodeURIComponent(mac)}`);
                            },
                          },
                          {
                            label: "Details",
                            onClick: () => setDetailsItem(d),
                          },
                          {
                            label: "Management Access",
                            onClick: () => {
                              setManagementAccessResumePreflight(false);
                              setManagementAccessTarget(d);
                            },
                          },
                          {
                            label: "Reboot…",
                            onClick: () => openReboot(d),
                          },
                          { type: "divider" },
                          {
                            label: "Create Incident (Manual)",
                            onClick: async () => {
                              try {
                                const mac = d.mac || "";
                                const title = `Manual incident: ${d.displayName || mac}`;
                                const res = await createIncident({
                                  root_cause_key: mac || `manual:${Date.now()}`,
                                  title,
                                  severity: "medium",
                                  entities: [{ entity_type: "device", entity_id: mac, role: "primary" }],
                                } as any);
                                const id = (res as any)?.incident?.id;
                                if (id) window.location.assign(`/incidents?id=${encodeURIComponent(id)}`);
                                else window.location.assign(`/incidents`);
                              } catch (e) {
                                toast.error(String(e));
                              }
                            },
                          },
                          // Mute/Unmute (conditional)
                          ...(isMuted
                            ? ([
                                {
                                  label: `Unmute Alerts${muteUntil ? ` (until ${new Date(muteUntilMs).toLocaleTimeString()})` : ""}`,
                                  onClick: async () => {
                                    try {
                                      await unmuteAlerts(String(d.mac || ""));
                                      await loadAll();
                                    } catch (e) {
                                      toast.error(String(e));
                                    }
                                  },
                                },
                              ] as MoreMenuItem[])
                            : ([
                                {
                                  type: "submenu",
                                  label: "Mute Alerts",
                                  items: [
                                    {
                                      label: "15 minutes",
                                      onClick: async () => {
                                        try {
                                          await muteAlerts(String(d.mac || ""), 15);
                                          await loadAll();
                                        } catch (e) {
                                          toast.error(String(e));
                                        }
                                      },
                                    },
                                    {
                                      label: "1 hour",
                                      onClick: async () => {
                                        try {
                                          await muteAlerts(String(d.mac || ""), 60);
                                          await loadAll();
                                        } catch (e) {
                                          toast.error(String(e));
                                        }
                                      },
                                    },
                                    {
                                      label: "24 hours",
                                      onClick: async () => {
                                        try {
                                          await muteAlerts(String(d.mac || ""), 1440);
                                          await loadAll();
                                        } catch (e) {
                                          toast.error(String(e));
                                        }
                                      },
                                    },
                                  ],
                                },
                              ] as MoreMenuItem[])),
                          { type: "divider" },
                          {
                            label: "Edit",
                            onClick: () => {
                              setEditItem(d);
                              setModalOpen(true);
                            },
                          },
                          {
                            label: "Remove",
                            danger: true,
                            onClick: () => setDeleteTarget(d),
                          },
                        ] as MoreMenuItem[]
                      }
			    />
					</div>
                  </td>
                    </tr>
                  );
                })}
              </Fragment>
            ))}
          </tbody>
        </table>
      </div>
    </div>

      {/* Confirm delete */}
      <ConfirmDialog
        open={!!deleteTarget}
        title="Remove trusted device"
        message="This will remove the device from the Trusted list. This action cannot be undone."
        danger
        confirmText="Remove"
        cancelText="Cancel"
        details={
          deleteTarget
            ? [
                { label: "Name", value: deleteTarget.displayName || "-" },
                { label: "MAC", value: deleteTarget.mac || "-" },
                { label: "IP", value: deleteTarget.ip || "-" },
              ]
            : []
        }
        onCancel={() => setDeleteTarget(null)}
        onConfirm={async () => {
          const t = deleteTarget;
          if (!t) return;
          setDeleteTarget(null);
          await removeTrustedZ4(t.mac!);
          await loadAll();
        }}
      />

      {detailsItem && (
        <div
          style={{
            position: "fixed",
            inset: 0,
            background: "rgba(0,0,0,0.55)",
            zIndex: 70,
            display: "flex",
            alignItems: "center",
            justifyContent: "center",
            padding: 16,
          }}
          onMouseDown={() => setDetailsItem(null)}
        >
          <div
            style={{
              width: 520,
              maxWidth: "95vw",
              background: "rgba(20,20,22,0.98)",
              border: "1px solid rgba(255,255,255,0.10)",
              borderRadius: 14,
              padding: 14,
              boxShadow: "0 18px 60px rgba(0,0,0,0.45)",
            }}
            onMouseDown={(e) => e.stopPropagation()}
          >
            <div style={{ display: "flex", alignItems: "center", gap: 10, marginBottom: 10 }}>
              <div style={{ fontWeight: 800, fontSize: 15 }}>Device Details</div>
              <div style={{ flex: 1 }} />
              <button
                onClick={() => setDetailsItem(null)}
                style={{
                  padding: "6px 10px",
                  borderRadius: 10,
                  border: "1px solid rgba(255,255,255,0.10)",
                  background: "rgba(255,255,255,0.06)",
                  color: "#e5e7eb",
                  cursor: "pointer",
                }}
              >
                Close
              </button>
            </div>

            <RebootOperationsPanel mac={detailsItem.mac} />
            <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 10 }}>
              {(() => {
                const raw: any = (detailsItem as any).raw;
                const rawGroups: any[] = Array.isArray(raw?.groups) ? raw.groups : [];
                const namesBy = (t: "role" | "location" | "firmware" | "tag") =>
                  rawGroups
                    .filter((g) => {
                      const gt = String((g as any)?.group_type || (g as any)?.kind || "").toLowerCase();
                      return gt === t;
                    })
                    .map((g) => String((g as any)?.name || "").trim())
                    .filter((n) => !!n);

                const roleNames = namesBy("role");
                const locationNames = namesBy("location");
                const firmwareNames = namesBy("firmware");
                const tagNames = namesBy("tag");

                const rttText =
                  detailsItem.rttMs != null
                    ? `${detailsItem.rttMs} ms`
                    : detailsItem.status === "online"
                    ? "No sample yet"
                    : "-";

                return (
                  <>
                    <InfoBox label="Name" value={detailsItem.displayName || "-"} />
                    <InfoBox label="Type" value={detailsItem.type || "-"} />
                    <InfoBox label="IP" value={detailsItem.ip || "-"} mono />
                    <InfoBox label="MAC" value={detailsItem.mac || "-"} mono />
                    <InfoBox label="Status" value={detailsItem.status || "unknown"} />
                    <InfoBox label={t("monitoringUx.data")} value={t(`status.${detailsItem.monitorState === "fresh" ? "monitoring" : detailsItem.monitorState || "unknown"}`)} />
                    <InfoBox label={t("monitoringUx.last_probe")} value={formatDate(detailsItem.monitorLastSampleAt)} />
                    <InfoBox label="Discovery Sources" value={(detailsItem.sources || []).join(" + ") || "-"} />
                    <InfoBox label="AP Reported State" value={detailsItem.loopStatus === "LOOP" ? `LOOP${detailsItem.loopDetail ? ` · ${detailsItem.loopDetail}` : ""}` : detailsItem.loopStatus === "NORMAL" ? "NORMAL" : "-"} />
                    <InfoBox label="RTT" value={rttText} />
                    <InfoBox label="Last Seen (success)" value={formatDate(detailsItem.lastSeenAt)} />
                    <InfoBox label="Role" value={roleNames.join(", ") || "-"} />
                    <InfoBox label="Location" value={locationNames.join(", ") || "-"} />
                    {firmwareNames.length > 0 && <InfoBox label="Firmware" value={firmwareNames.join(", ")} />}
                    {tagNames.length > 0 && <InfoBox label="Tags" value={tagNames.join(", ")} />}
                  </>
                );
              })()}
              {(() => {
                const mk = normalizeMac(detailsItem.mac || "");
                const u = mk ? muteMap[mk] : undefined;
                const ms = u ? Date.parse(String(u)) : NaN;
                const active = !!u && Number.isFinite(ms) && ms > Date.now();
                return active ? <InfoBox label="Muted Until" value={new Date(ms).toLocaleString()} /> : null;
              })()}
            </div>

            {/* Lifecycle + Ping Summary + Path */}
            {(() => {
              const raw: any = (detailsItem as any).raw;
              const addedAt = raw?.first_seen || raw?.firstSeen || "";
              const updatedAt = raw?.last_seen || raw?.lastSeen || "";
              const loc = Array.isArray(raw?.groups) ? raw.groups.find((g: any) => (g?.kind || "").toLowerCase() === "location") : null;
              const locName = loc?.name || "";
              const traceText = detailsTrace && detailsTrace.length ? detailsTrace.map((t) => t.locationName).join(" → ") : "";
              return (
                <div style={{ marginTop: 12, display: "grid", gridTemplateColumns: "1fr 1fr", gap: 10 }}>
                  <div style={{ padding: 10, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 12 }}>
                    <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>Lifecycle</div>
                    <div style={{ display: "grid", gridTemplateColumns: "1fr", gap: 6 }}>
                      <RowKV k="Added At" v={addedAt ? formatDbTime(addedAt) : "-"} />
                      <RowKV k="Updated At" v={updatedAt ? formatDbTime(updatedAt) : "-"} />
                    </div>
                  </div>

                  <div style={{ padding: 10, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 12 }}>
                    <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>Ping Summary (last 24h)</div>
                    <div style={{ display: "grid", gridTemplateColumns: "1fr", gap: 6 }}>
                      <RowKV
                        k="Avg RTT"
                        v={
                          detailsPingStats.avgRttMs != null
                            ? `${detailsPingStats.avgRttMs} ms`
                            : detailsPingStats.sampleCount === 0 && !detailsLoading
                            ? "No samples yet"
                            : "-"
                        }
                      />
                      <RowKV
                        k="Loss"
                        v={
                          detailsPingStats.lossPct != null
                            ? `${detailsPingStats.lossPct}%`
                            : detailsPingStats.sampleCount === 0 && !detailsLoading
                            ? "No samples yet"
                            : "-"
                        }
                      />
                      <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                        <div style={{ width: 90, fontSize: 12, opacity: 0.7 }}>Last 5</div>
                        <div style={{ display: "flex", gap: 6 }}>
                          {(detailsPingStats.last5 || []).map((ok, idx) => (
                            <span
                              key={idx}
                              title={ok ? "Success" : "Fail"}
                              style={{
                                width: 10,
                                height: 10,
                                borderRadius: 999,
                                display: "inline-block",
                                background: ok ? "rgba(34,197,94,0.95)" : "rgba(239,68,68,0.95)",
                                border: "1px solid rgba(255,255,255,0.18)",
                              }}
                            />
                          ))}
                          {detailsLoading && <span style={{ fontSize: 12, opacity: 0.7 }}>loading…</span>}
                          {!detailsLoading && detailsPingStats.sampleCount === 0 && (
                            <span style={{ fontSize: 12, opacity: 0.7 }}>No samples yet</span>
                          )}
                        </div>
                      </div>
                    </div>
                  </div>

                  <div style={{ gridColumn: "1 / -1", padding: 10, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 12 }}>
                    <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 6 }}>Path</div>
                    <div style={{ display: "grid", gridTemplateColumns: "1fr", gap: 6 }}>
                      <RowKV k="Location Group" v={locName || "Not set"} />
                      <RowKV k="Topology Path" v={traceText || "Not in topology map"} />
                    </div>
                  </div>
                </div>
              );
            })()}


            <div style={{ marginTop: 12, padding: 10, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 12 }}>
              <div style={{ display: "flex", alignItems: "center", gap: 8, marginBottom: 8 }}>
                <div style={{ fontSize: 12, opacity: 0.75, fontWeight: 800 }}>Reboot History</div>
                <div style={{ flex: 1 }} />
                <button onClick={() => openReboot(detailsItem)} style={{ padding: "5px 9px", borderRadius: 8, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(124,58,237,0.20)", color: "#ddd6fe", cursor: "pointer" }}>Reboot…</button>
              </div>
              {detailsRebootHistory.length === 0 ? (
                <div style={{ fontSize: 12, opacity: 0.6 }}>No Core-X reboot history for this device.</div>
              ) : (
                <div style={{ display: "grid", gap: 7 }}>
                  {detailsRebootHistory.slice(0, 5).map((h) => (
                    <div key={h.id} style={{ display: "grid", gridTemplateColumns: "150px 110px 1fr", gap: 8, fontSize: 12, padding: "6px 8px", borderRadius: 8, background: "rgba(255,255,255,0.035)" }}>
                      <span>{formatDbTime(h.requested_at)}</span>
                      <span style={{ fontWeight: 800 }}>{h.status}</span>
                      <span style={{ opacity: 0.8 }}>by {h.requested_by || "system"}{h.method_id ? ` · ${h.method_id}${h.method_type ? ` (${h.method_type})` : ""}` : ""} · {h.verification || "unverified"}{h.post_uptime_sec != null ? ` · uptime ${formatUptimeDuration(h.post_uptime_sec)}` : ""}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>

            <div style={{ marginTop: 12, display: "flex", gap: 10, flexWrap: "wrap" }}>
              <button
                onClick={() => {
                  const mac = detailsItem.mac || "";
                  if (!mac) return;
                  window.location.assign(`/topology?mac=${encodeURIComponent(mac)}`);
                }}
                style={{
                  padding: "8px 12px",
                  borderRadius: 10,
                  border: "1px solid rgba(255,255,255,0.10)",
                  background: "rgba(255,255,255,0.06)",
                  color: "#e5e7eb",
                  cursor: "pointer",
                }}
              >
                Open in Topology
              </button>

              <button
                onClick={() => openReboot(detailsItem)}
                style={{
                  padding: "8px 12px", borderRadius: 10, border: "1px solid rgba(124,58,237,0.45)",
                  background: "rgba(124,58,237,0.18)", color: "#ddd6fe", cursor: "pointer", fontWeight: 800,
                }}
              >
                Reboot…
              </button>

              <button
                onClick={() => {
                  // Focus or open ping window for the selected device
                  const deviceId = detailsItem.mac!;
                  setPingWindows((prev) => {
                    const idx = prev.findIndex((w) => w.deviceId === deviceId);
                    if (idx >= 0) {
                      const z = ++nextZ.current;
                      const next = [...prev];
                      next[idx] = { ...next[idx], z };
                      return next;
                    }
                    if (prev.length >= 5) {
                      toast.warning("You can open up to 5 live graphs at the same time.");
                      return prev;
                    }
                    const z = ++nextZ.current;
                    const x = 24 + (prev.length % 5) * 28;
                    const y = 96 + (prev.length % 5) * 18;
                    return [...prev, { deviceId, title: detailsItem.displayName || "Live Ping", ip: detailsItem.ip, x, y, z }];
                  });
                }}
                style={{
                  padding: "8px 12px",
                  borderRadius: 10,
                  border: "1px solid rgba(255,255,255,0.10)",
                  background: "rgba(255,255,255,0.06)",
                  color: "#e5e7eb",
                  cursor: "pointer",
                }}
              >
                Live Ping
              </button>
            </div>
          </div>
        </div>
      )}

      {rebootTarget && (
        <div style={{ position: "fixed", inset: 0, zIndex: 1400, background: "rgba(0,0,0,0.62)", display: "flex", alignItems: "center", justifyContent: "center", padding: 16 }} onMouseDown={() => !rebootBusy && closeRebootDialog()}>
          <div style={{ width: 520, maxWidth: "96vw", background: "#0a1020", border: "1px solid #273244", borderRadius: 14, padding: 16 }} onMouseDown={(e) => e.stopPropagation()}>
            <div style={{ fontSize: 16, fontWeight: 900, marginBottom: 4 }}>Managed Reboot</div>
            <div style={{ fontSize: 12, opacity: 0.65, marginBottom: 10 }}>{rebootTarget.displayName || rebootTarget.mac} · {rebootTarget.ip}</div>
            <div className="cxStateRail" style={{marginBottom:12}}>
              <StatusPill tone={rebootCapability?.supported ? "ok" : "warning"}>{rebootCapability?.supported ? t("rebootUx.control_ready") : t("status.not_ready")}</StatusPill>
              <StatusPill tone={rebootAccessInfo.ready ? "ok" : "unknown"}>{t("status.credentials")}</StatusPill>
              <StatusPill tone="info">{t("rebootUx.verification_required")}</StatusPill>
            </div>
            {rebootCapability ? (
              <>
                <div style={{ padding: 10, borderRadius: 10, background: "rgba(255,255,255,0.04)", marginBottom: 10, fontSize: 12 }}>
                  <div><b>Firmware group:</b> {rebootCapability.firmware_group_name || "—"}</div>
                  <div><b>Methods:</b> {rebootCapability.capability?.methods?.filter(m => m.enabled).map(m => `${m.id} (${m.type})`).join(" → ") || "—"}</div>
                  <div><b>Credentials:</b> user={rebootCapability.credential?.username_source || "missing"} · password={rebootCapability.credential?.password_source || "missing"}{rebootCapability.credential?.password_empty ? " (empty)" : ""}</div>
                </div>
                {!rebootCapability.supported && <div style={{ color: "#fca5a5", marginBottom: 10 }}>{rebootCapability.reason || "Reboot not configured."}</div>}
                {rebootCapability.supported && !rebootAccessInfo.ready && !window.isSecureContext && (
                  <div style={{ color: "#fbbf24", marginBottom: 10, fontSize: 12 }}>Core-X is open over HTTP. Use HTTPS (or localhost) before sending device credentials across the LAN.</div>
                )}
                {rebootCapability.supported && !rebootAccessInfo.ready && (
                  <div style={{ display: "grid", gap: 9, marginBottom: 10 }}>
                    {rebootAccessInfo.needsUsername && <input className="trustedModalField" placeholder="One-time device username" value={rebootUsername} onChange={(e) => setRebootUsername(e.target.value)} />}
                    {rebootAccessInfo.needsPassword && <input className="trustedModalField" type="password" placeholder="One-time device password (empty is allowed)" value={rebootPassword} onChange={(e) => setRebootPassword(e.target.value)} autoComplete="new-password" />}
                    <select className="trustedModalSelect" value={rebootTransport} onChange={(e) => setRebootTransport(e.target.value)}>
                      <option value="https">HTTPS</option><option value="auto">Auto (HTTPS → HTTP)</option><option value="http">HTTP</option>
                    </select>
                    <label style={{ display: "flex", gap: 8, alignItems: "center", fontSize: 12 }}><input type="checkbox" checked={rebootSaveCredential} onChange={(e) => setRebootSaveCredential(e.target.checked)} /> Save encrypted for this device</label>
                  </div>
                )}
                {rebootJob && (
                  <div style={{ padding: 10, border: "1px solid rgba(34,197,94,0.22)", borderRadius: 10, marginBottom: 10, fontSize: 12 }}>
                    <div><b>Status:</b> {rebootJob.state}</div><div>{rebootJob.message || ""}</div>
                    <div><b>Verification:</b> {rebootJob.verification || "pending"}</div>
                    {rebootJob.pre_uptime_sec != null && <div>Uptime before: {formatUptimeDuration(rebootJob.pre_uptime_sec)}</div>}
                    {rebootJob.post_uptime_sec != null && <div>Uptime after: {formatUptimeDuration(rebootJob.post_uptime_sec)}</div>}
                  </div>
                )}
              </>
            ) : <div style={{ opacity: 0.65, marginBottom: 10 }}>Loading reboot configuration…</div>}
            {rebootErr && <div style={{ color: "#fca5a5", marginBottom: 10, fontSize: 12 }}>{rebootErr}</div>}
            <div style={{ display: "flex", justifyContent: "flex-end", gap: 8 }}>
              <button
                disabled={rebootBusy}
                onClick={() => {
                  if (!rebootTarget) return;
                  setManagementAccessResumePreflight(false);
                  setManagementAccessTarget(rebootTarget);
                }}
              >
                Management Access
              </button>
              <button disabled={rebootBusy} onClick={closeRebootDialog}>Close</button>
              <button disabled={rebootBusy || !rebootCapability?.supported || !!(rebootJob && !isRebootTerminal(rebootJob.state))} onClick={submitReboot} style={{ background: "#7c3aed", color: "white", borderRadius: 8, padding: "7px 12px" }}>{rebootBusy ? "Sending…" : "Reboot"}</button>
            </div>
          </div>
        </div>
      )}

      <ManagementAccessModal
        open={!!managementAccessTarget}
        device={managementAccessTarget ? { mac: String(managementAccessTarget.mac || ""), name: managementAccessTarget.displayName, ip: managementAccessTarget.ip } : null}
        onClose={() => { setManagementAccessTarget(null); setManagementAccessResumePreflight(false); }}
        onSaved={async () => {
          if (rebootTarget && managementAccessTarget && normalizeMac(rebootTarget.mac || "") === normalizeMac(managementAccessTarget.mac || "")) {
            try { setRebootCapability(await fetchRebootCapability(String(rebootTarget.mac || ""))); } catch { /* keep dialog usable */ }
          }

        }}
      />

      {/* Live ping windows (draggable, up to 5) */}
      {pingWindows.map((w) => (
        <LivePingWindow
          key={w.deviceId}
          title={w.title}
          deviceId={w.deviceId}
          ip={w.ip}
          initial={{ x: w.x, y: w.y }}
          zIndex={w.z}
          onFocus={() => {
            const z = ++nextZ.current;
            setPingWindows((prev) => prev.map((p) => (p.deviceId === w.deviceId ? { ...p, z } : p)));
          }}
          onClose={() => setPingWindows((prev) => prev.filter((p) => p.deviceId !== w.deviceId))}
        />
      ))}

      {/* Modal */}
      <TrustedModal
        open={modalOpen}
        isEdit={!!editItem}
        onClose={() => setModalOpen(false)}
        onSave={async (data) => {
          const { groupIds, ...legacy } = data as any;

          // Build memberships map by group_type (Trusted V2 contract).
          const memberships: Record<string, string[]> = {
            role: [],
            location: [],
            firmware: [],
            tag: [],
          };

          const byId = new Map<string, any>(groups.map((g) => [g.id, g]));
          for (const id of Array.isArray(groupIds) ? groupIds : []) {
            const g = byId.get(id);
            const gt = String((g as any)?.group_type ?? "tag").toLowerCase();
            if (gt === "role") memberships.role.push(id);
            else if (gt === "location") memberships.location.push(id);
            else if (gt === "firmware") memberships.firmware.push(id);
            else memberships.tag.push(id);
          }

          await upsertTrustedWithParent({
            device: {
              mac: legacy.mac,
              ipv4: legacy.ipv4,
              name: legacy.name,
              dtype: legacy.dtype,
              comment: legacy.comment,
              group: legacy.group,
            },
            memberships,
          }, { changed: data.parentChanged, mac: data.parentMac });

          await loadAll();
        }}

        groups={groups}
        devices={items}
        initial={
          editItem
            ? {
                mac: editItem.mac,
		                ipv4: editItem.ip || "",
                name: editItem.displayName,
		                dtype: editItem.type || "",
                group: editItem.groupName || "",
                comment: editItem.comment || "",
				groups: editItem.groups || [],
              }
            : undefined
        }
      />
    </div>
  );
}


function RowKV({ k, v }: { k: string; v: any }) {
  return (
    <div style={{ display: "flex", gap: 10, alignItems: "baseline" }}>
      <div style={{ width: 120, fontSize: 12, opacity: 0.7 }}>{k}</div>
      <div style={{ fontWeight: 700, fontSize: 13 }}>{String(v)}</div>
    </div>
  );
}


function InfoBox({ label, value, mono }: { label: string; value: any; mono?: boolean }) {
  return (
    <div style={{ padding: 10, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 12 }}>
      <div style={{ fontSize: 12, opacity: 0.7, marginBottom: 4 }}>{label}</div>
      <div style={{ fontWeight: 700, fontFamily: mono ? "monospace" : undefined }}>{String(value)}</div>
    </div>
  );
}
