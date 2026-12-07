import React, { useEffect, useMemo, useRef, useState } from "react";
import { fetchAlertReadinessNow } from "../api/alerts.z4";
import type { AlertCandidate, AlertGroup, AlertReadinessSummary } from "../api/alerts.z4";
import { Link } from "react-router-dom";
import { ackIncident, createIncident, listIncidents, resolveIncident, type Incident, type IncidentEntity } from "../api/incidents.z4";

const RESOLVED_TTL_MS = 10 * 60 * 1000; // 10 minutes
const STALE_DATA_SEC = 120; // 2 minutes

type ResolvedItem = AlertCandidate & { resolved_at: number };

type IncidentMini = Pick<Incident, "id" | "root_cause_key" | "status" | "updated_at" | "resolved_at">;


function topologyHrefForCandidate(c: AlertCandidate): string {
  const kind = (c.kind || "").toLowerCase();
  if (kind === "location") {
    const loc = c.location_id || c.entity_id || "";
    return loc ? `/topology?loc=${encodeURIComponent(loc)}` : "/topology";
  }
  if (kind === "device") {
    const loc = c.location_id || "";
    const mac = c.entity_id || "";
    if (loc && mac) return `/topology?loc=${encodeURIComponent(loc)}&mac=${encodeURIComponent(mac)}`;
    if (loc) return `/topology?loc=${encodeURIComponent(loc)}`;
    if (mac) return `/topology?mac=${encodeURIComponent(mac)}`;
    return "/topology";
  }
  const loc = c.location_id || "";
  const id = c.entity_id || "";
  if (loc && id) return `/topology?loc=${encodeURIComponent(loc)}&mac=${encodeURIComponent(id)}`;
  if (loc) return `/topology?loc=${encodeURIComponent(loc)}`;
  return "/topology";
}

function topologyHrefForGroup(g: AlertGroup): string {
  const loc = g.location_id || "";
  const rootKind = (g.root_kind || "").toLowerCase();
  const rootID = g.root_entity_id || "";
  if (rootKind === "device" && rootID) {
    if (loc) return `/topology?loc=${encodeURIComponent(loc)}&mac=${encodeURIComponent(rootID)}`;
    return `/topology?mac=${encodeURIComponent(rootID)}`;
  }
  if (loc) return `/topology?loc=${encodeURIComponent(loc)}`;
  return "/topology";
}

function SevBadge({ sev }: { sev: string }) {
  const s = (sev || "").toLowerCase();
  const style: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    padding: "2px 10px",
    borderRadius: 999,
    fontSize: 12,
    lineHeight: "18px",
    border: "1px solid rgba(255,255,255,0.12)",
    background: "rgba(255,255,255,0.06)",
  };
  const dot: React.CSSProperties = {
    width: 8,
    height: 8,
    borderRadius: 99,
    background:
      s === "critical"
        ? "#ef4444"
        : s === "major"
        ? "#f97316"
        : s === "minor"
        ? "#eab308"
        : s === "warning"
        ? "#22c55e"
        : "#60a5fa",
  };
  return (
    <span style={style}>
      <span style={dot} />
      {sev}
    </span>
  );
}

function ResolvedBadge() {
  const style: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    padding: "2px 10px",
    borderRadius: 999,
    fontSize: 12,
    lineHeight: "18px",
    border: "1px solid rgba(34,197,94,0.35)",
    background: "rgba(34,197,94,0.10)",
    color: "rgba(187,247,208,0.95)",
  };
  const dot: React.CSSProperties = {
    width: 8,
    height: 8,
    borderRadius: 99,
    background: "#22c55e",
  };
  return (
    <span style={style} title="Recently resolved">
      <span style={dot} />
      Resolved
    </span>
  );
}

function IncidentStatusBadge({ status }: { status: string }) {
  const s = (status || "").toLowerCase();
  const style: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    padding: "2px 10px",
    borderRadius: 999,
    fontSize: 12,
    lineHeight: "18px",
    border:
      s === "resolved"
        ? "1px solid rgba(148,163,184,0.28)"
        : s === "ack"
        ? "1px solid rgba(245,158,11,0.35)"
        : "1px solid rgba(34,197,94,0.35)",
    background:
      s === "resolved" ? "rgba(148,163,184,0.10)" : s === "ack" ? "rgba(245,158,11,0.10)" : "rgba(34,197,94,0.10)",
    color: "rgba(226,232,240,0.95)",
  };
  const dot: React.CSSProperties = {
    width: 8,
    height: 8,
    borderRadius: 99,
    background: s === "resolved" ? "#94a3b8" : s === "ack" ? "#f59e0b" : "#22c55e",
  };
  const label = s === "ack" ? "Acknowledged" : s === "resolved" ? "Resolved" : "Open";
  return (
    <span style={style} title={`Incident status: ${label}`}>
      <span style={dot} />
      {label}
    </span>
  );
}

function ageFromRFC3339(ts?: string | null): number | null {
  if (!ts) return null;
  const t = Date.parse(ts);
  if (!Number.isFinite(t)) return null;
  const diff = Date.now() - t;
  if (diff < 0) return 0;
  return Math.floor(diff / 1000);
}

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

function DataFreshnessBadge({ ageSec }: { ageSec?: number }) {
  const isUnknown = typeof ageSec !== "number" || !Number.isFinite(ageSec) || ageSec < 0;
  const isStale = !isUnknown && ageSec > STALE_DATA_SEC;
  const style: React.CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: 6,
    padding: "2px 10px",
    borderRadius: 999,
    fontSize: 12,
    lineHeight: "18px",
    border: "1px solid rgba(255,255,255,0.12)",
    background: "rgba(255,255,255,0.06)",
    color: "rgba(226,232,240,0.95)",
  };
  const dot: React.CSSProperties = {
    width: 8,
    height: 8,
    borderRadius: 99,
    background: isUnknown ? "#94a3b8" : isStale ? "#f59e0b" : "#22c55e",
  };
  const label = isUnknown ? "Unknown" : isStale ? "Stale" : "Fresh";
  const title = isUnknown
    ? "No monitoring data received yet"
    : isStale
    ? `Last monitoring data is ${formatAgeSec(ageSec)}`
    : `Last monitoring data is ${formatAgeSec(ageSec)}`;
  return (
    <span style={style} title={title}>
      <span style={dot} />
      {label}: {formatAgeSec(ageSec)}
    </span>
  );
}


function SummaryRow({ summary }: { summary: AlertReadinessSummary }) {
  const box: React.CSSProperties = {
    display: "flex",
    flexWrap: "wrap",
    gap: 10,
    padding: 12,
    borderRadius: 12,
    border: "1px solid rgba(255,255,255,0.12)",
    background: "rgba(255,255,255,0.04)",
  };
  const pill: React.CSSProperties = {
    padding: "6px 10px",
    borderRadius: 999,
    border: "1px solid rgba(255,255,255,0.10)",
    background: "rgba(255,255,255,0.03)",
    fontSize: 12,
  };
  return (
    <div style={box}>
      <span style={pill}>Total: {summary.total}</span>
      <span style={pill}>Critical: {summary.critical}</span>
      <span style={pill}>Major: {summary.major}</span>
      <span style={pill}>Minor: {summary.minor}</span>
      <span style={pill}>Warning: {summary.warning}</span>
      <span style={pill}>Info: {summary.info}</span>
    </div>
  );
}

export default function AlertsReadinessPage() {
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [cands, setCands] = useState<AlertCandidate[]>([]);
  const [groups, setGroups] = useState<AlertGroup[]>([]);
  const [suppWaiting, setSuppWaiting] = useState<AlertCandidate[]>([]);
  const [suppPolicy, setSuppPolicy] = useState<AlertCandidate[]>([]);
  const [resolved, setResolved] = useState<ResolvedItem[]>([]);
  const prevCandsRef = useRef<AlertCandidate[]>([]);
  const [showSuppressed, setShowSuppressed] = useState(false);
  const autoOpenedSuppressedRef = useRef(false);

  // Incidents (Phase 2.2): create incident from a candidate/group.
  // We keep a small local map so the UI can show “Open incident” and lifecycle actions.
  const [creatingKey, setCreatingKey] = useState<string | null>(null);
  const [incidentByRootKey, setIncidentByRootKey] = useState<Record<string, IncidentMini>>({});

  function rootCauseKeyForCandidate(c: AlertCandidate): string {
    // Use deterministic candidate id. Backend compute may change contents, but id is the stable key we already have.
    return `alert:${c.id}`;
  }

  function rootCauseKeyForGroup(g: AlertGroup): string {
    return `group:${g.key}`;
  }

  function entitiesForCandidate(c: AlertCandidate): IncidentEntity[] {
    const ents: IncidentEntity[] = [];
    const kind = (c.kind || "").toLowerCase();

    if (kind === "device") {
      if (c.entity_id) ents.push({ entity_type: "device", entity_id: c.entity_id, role: "root" });
      if (c.location_id) ents.push({ entity_type: "location", entity_id: c.location_id, role: "affected" });
      return ents;
    }

    // location or other: treat location_id/entity_id as a location id.
    const loc = c.location_id || c.entity_id;
    if (loc) ents.push({ entity_type: "location", entity_id: loc, role: "root" });
    if (kind !== "location" && c.entity_id && c.location_id && c.entity_id !== c.location_id) {
      // Best-effort: if backend sent both, keep both.
      ents.push({ entity_type: "device", entity_id: c.entity_id, role: "affected" });
    }
    return ents;
  }

  function entitiesForGroup(g: AlertGroup): IncidentEntity[] {
    const ents: IncidentEntity[] = [];
    const seen = new Set<string>();
    const add = (entity_type: string, entity_id: string | undefined, role: string) => {
      const id = String(entity_id || "").trim();
      const type = String(entity_type || "").trim().toLowerCase();
      if (!id || !type) return;
      const key = `${type}|${type === "device" ? id.toLowerCase() : id}`;
      if (seen.has(key)) return;
      seen.add(key);
      ents.push({ entity_type: type, entity_id: id, role });
    };

    const basis = String(g.grouping_basis || "").toLowerCase();
    const rootKind = String(g.root_kind || "").toLowerCase();
    if ((rootKind === "device" || rootKind === "location") && g.root_entity_id) {
      add(rootKind, g.root_entity_id, basis === "cause" && rootKind === "device" ? "cause" : "root");
    }
    if (g.location_id) {
      add("location", g.location_id, basis === "location" ? "root" : "affected");
    }
    if (g.cause_device_id) add("device", g.cause_device_id, "cause");
    for (const id of g.branch?.locations || []) add("location", id, "affected");
    for (const device of g.branch?.confirmed || []) add("device", device.mac, "affected");
    for (const c of g.candidates || []) {
      if (String(c.kind || "").toLowerCase() === "device") add("device", c.entity_id, "affected");
    }
    return ents;
  }

  async function onCreateIncidentFromCandidate(c: AlertCandidate) {
    const rootKey = rootCauseKeyForCandidate(c);
    setCreatingKey(rootKey);
    try {
      const res = await createIncident({
        root_cause_key: rootKey,
        title: c.title,
        severity: c.severity,
        entities: entitiesForCandidate(c),
      });
      const it = res?.incident;
      if (it?.id) {
        setIncidentByRootKey((prev) => ({
          ...prev,
          [rootKey]: {
            id: it.id,
            root_cause_key: it.root_cause_key,
            status: it.status,
            updated_at: it.updated_at,
            resolved_at: it.resolved_at,
          },
        }));
      }
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setCreatingKey(null);
    }
  }

  async function onCreateIncidentFromGroup(g: AlertGroup) {
    const rootKey = rootCauseKeyForGroup(g);
    setCreatingKey(rootKey);
    try {
      const res = await createIncident({
        root_cause_key: rootKey,
        title: g.title,
        severity: g.severity,
        entities: entitiesForGroup(g),
      });
      const it = res?.incident;
      if (it?.id) {
        setIncidentByRootKey((prev) => ({
          ...prev,
          [rootKey]: {
            id: it.id,
            root_cause_key: it.root_cause_key,
            status: it.status,
            updated_at: it.updated_at,
            resolved_at: it.resolved_at,
          },
        }));
      }
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setCreatingKey(null);
    }
  }

  async function onAckIncident(rootKey: string, id: string) {
    setCreatingKey(rootKey);
    try {
      const res = await ackIncident(id);
      const it = res?.incident;
      if (it?.id) {
        setIncidentByRootKey((prev) => ({
          ...prev,
          [rootKey]: {
            id: it.id,
            root_cause_key: it.root_cause_key,
            status: it.status,
            updated_at: it.updated_at,
            resolved_at: it.resolved_at,
          },
        }));
      }
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setCreatingKey(null);
    }
  }

  async function onResolveIncident(rootKey: string, id: string) {
    setCreatingKey(rootKey);
    try {
      const res = await resolveIncident(id);
      const it = res?.incident;
      if (it?.id) {
        // Resolved incidents should no longer block creating a new one for the same root key.
        // So we remove it from the map.
        setIncidentByRootKey((prev) => {
          const next = { ...prev };
          delete next[rootKey];
          return next;
        });
      }
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setCreatingKey(null);
    }
  }

  // Simple client-side filters (UX polish only; backend remains source of truth).
  const [q, setQ] = useState("");
  const [kindFilter, setKindFilter] = useState<string>("all");
  const [sevFilter, setSevFilter] = useState<string>("all");
  const [summary, setSummary] = useState<AlertReadinessSummary>({
    total: 0,
    critical: 0,
    major: 0,
    minor: 0,
    warning: 0,
    info: 0,
  });

  async function load() {
    setLoading(true);
    setError(null);
    try {
      const [res, openRes, ackRes] = await Promise.all([
        fetchAlertReadinessNow(),
        listIncidents({ status: "open", limit: 500 }).catch(() => ({ ok: false, items: [] as Incident[] })),
        listIncidents({ status: "ack", limit: 500 }).catch(() => ({ ok: false, items: [] as Incident[] })),
      ]);

      // Build a root-key → incident mini map for only open/ack incidents.
      const nextIncidentByRoot: Record<string, IncidentMini> = {};
      for (const it of [...(openRes.items || []), ...(ackRes.items || [])]) {
        if (!it?.root_cause_key || !it?.id) continue;
        nextIncidentByRoot[it.root_cause_key] = {
          id: it.id,
          root_cause_key: it.root_cause_key,
          status: it.status,
          updated_at: it.updated_at,
          resolved_at: it.resolved_at,
        };
      }
      setIncidentByRootKey(nextIncidentByRoot);

      const nextCands = res.candidates || [];
      const nextIds = new Set((nextCands || []).map((c) => c.id));
      const now = Date.now();

      // Track recently resolved items (candidates that disappeared after a refresh).
      setResolved((prev) => {
        const stillValid = prev
          .filter((r) => now - r.resolved_at < RESOLVED_TTL_MS)
          .filter((r) => !nextIds.has(r.id)); // if it re-appears, remove from resolved

        const newlyResolved: ResolvedItem[] = (prevCandsRef.current || [])
          .filter((p) => p?.id && !nextIds.has(p.id))
          .map((p) => ({ ...p, resolved_at: now }));

        // newest first, cap list to avoid UI noise
        return [...newlyResolved, ...stillValid].slice(0, 50);
      });

      prevCandsRef.current = nextCands;

      setCands(nextCands);
      setGroups(res.groups || []);
      setSuppWaiting(res.suppressed_waiting || []);
      setSuppPolicy(res.suppressed_policy || []);
      setSummary(res.summary || summary);
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    const t = setInterval(() => {
      const now = Date.now();
      setResolved((prev) => prev.filter((r) => now - r.resolved_at < RESOLVED_TTL_MS));
    }, 60_000);
    return () => clearInterval(t);
  }, []);

  // If there are no candidates but there are suppressed items, auto-open the explanation once.
  useEffect(() => {
    if (loading || error) return;
    if (autoOpenedSuppressedRef.current) return;
    const hasSuppressed = (suppWaiting.length + suppPolicy.length) > 0;
    if (cands.length === 0 && hasSuppressed) {
      setShowSuppressed(true);
      autoOpenedSuppressedRef.current = true;
    }
  }, [loading, error, cands.length, suppWaiting.length, suppPolicy.length]);

  const byKind = useMemo(() => {
    const m: Record<string, number> = {};
    for (const c of cands) m[c.kind] = (m[c.kind] || 0) + 1;
    return m;
  }, [cands]);

  const normalizedQ = (q || "").trim().toLowerCase();

  function matchesFilters(c: AlertCandidate): boolean {
    if (kindFilter !== "all" && (c.kind || "").toLowerCase() !== kindFilter) return false;
    if (sevFilter !== "all" && (c.severity || "").toLowerCase() !== sevFilter) return false;
    if (!normalizedQ) return true;
    const hay = [c.title, c.message, c.location_id, c.entity_id, c.entity_name, c.cause_device_id, c.cause, c.impact]
      .filter(Boolean)
      .join(" ")
      .toLowerCase();
    return hay.includes(normalizedQ);
  }

  const filteredCands = useMemo(() => {
    return [...cands]
      .filter(matchesFilters)
      .sort((a, b) => (b.severity_rank || 0) - (a.severity_rank || 0));
  }, [cands, kindFilter, sevFilter, normalizedQ]);

  const filteredResolved = useMemo(() => {
    return [...resolved]
      .filter(matchesFilters)
      .sort((a, b) => (b.severity_rank || 0) - (a.severity_rank || 0));
  }, [resolved, kindFilter, sevFilter, normalizedQ]);

  const filteredSuppWaiting = useMemo(() => {
    return [...suppWaiting].filter(matchesFilters);
  }, [suppWaiting, kindFilter, sevFilter, normalizedQ]);

  const filteredSuppPolicy = useMemo(() => {
    return [...suppPolicy].filter(matchesFilters);
  }, [suppPolicy, kindFilter, sevFilter, normalizedQ]);

  function explainReason(r?: string, _sev?: string, age?: number) {
    if (!r) return "";
    if (r === "state_too_recent") {
      const a = typeof age === "number" && age > 0 ? `${age}s` : "recent";
      return `Waiting stabilization window (age ${a}).`;
    }
    if (r === "below_min_severity") return "Suppressed by min-severity policy.";
    if (r === "kind_disabled") return "Suppressed because this kind is disabled by policy.";
    if (r === "policies_disabled") return "Suppressed because alert policies are disabled.";
    if (r === "unknown_kind") return "Suppressed because kind is unknown.";
    return r;
  }

  return (
    <div className="trustedPage" style={{ padding: 16 }}>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
        <div>
          <div className="dashTitle3d">Alert Readiness</div>
          <div className="pageSubtitle">
            Preview potential alerts and readiness status before enabling notifications.
          </div>
          <div style={{ marginTop: 6, fontSize: 12, opacity: 0.75 }}>
            <Link to="/alerts/wizard" style={{ color: "#93c5fd", textDecoration: "none" }}>Open alert setup wizard</Link>
          </div>
        </div>
        <button
          onClick={load}
          style={{
            padding: "8px 12px",
            borderRadius: 10,
            border: "1px solid rgba(255,255,255,0.12)",
            background: "rgba(255,255,255,0.06)",
            color: "inherit",
            cursor: "pointer",
          }}
        >
          Refresh
        </button>
      </div>

      <div style={{ marginTop: 12 }}>{loading ? <div>Loading…</div> : null}</div>
      {error ? (
        <div style={{ marginTop: 12, color: "#ef4444" }}>Error: {error}</div>
      ) : null}

      {!loading && !error ? (
        <div style={{ marginTop: 12 }}>
          <SummaryRow summary={summary} />
          <div style={{ marginTop: 10, opacity: 0.85, fontSize: 12 }}>
            Breakdown: {Object.entries(byKind)
              .map(([k, v]) => `${k}=${v}`)
              .join(" • ")}
          </div>

          {/* UX controls (filters + suppressed summary) */}
          <div
            style={{
              marginTop: 12,
              display: "flex",
              flexWrap: "wrap",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 10,
              padding: 10,
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.10)",
              background: "rgba(255,255,255,0.03)",
            }}
          >
            <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10 }}>
              {(suppWaiting.length + suppPolicy.length) > 0 ? (
                <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap", fontSize: 12, opacity: 0.9 }}>
                  <span style={{ opacity: 0.8 }}>Suppressed:</span>
                  <span>waiting={suppWaiting.length}</span>
                  <span>policy={suppPolicy.length}</span>
                  <button
                    onClick={() => setShowSuppressed((v) => !v)}
                    style={{
                      padding: "4px 8px",
                      borderRadius: 10,
                      border: "1px solid rgba(255,255,255,0.12)",
                      background: "rgba(255,255,255,0.05)",
                      color: "inherit",
                      cursor: "pointer",
                      fontSize: 12,
                    }}
                  >
                    {showSuppressed ? "Hide details" : "Explain why"}
                  </button>
                </div>
              ) : (
                <div style={{ fontSize: 12, opacity: 0.7 }}>No suppression</div>
              )}
            </div>

            <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 10 }}>
              <input
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="Search…"
                style={{
                  padding: "6px 10px",
                  borderRadius: 10,
                  border: "1px solid rgba(255,255,255,0.12)",
                  background: "rgba(0,0,0,0.15)",
                  color: "inherit",
                  fontSize: 12,
                  minWidth: 180,
                }}
              />
              <select
                value={kindFilter}
                onChange={(e) => setKindFilter(e.target.value)}
                style={{
                  padding: "6px 10px",
                  borderRadius: 10,
                  border: "1px solid rgba(255,255,255,0.12)",
                  background: "rgba(0,0,0,0.15)",
                  color: "inherit",
                  fontSize: 12,
                }}
                title="Filter by kind"
              >
                <option value="all">All kinds</option>
                <option value="device">Device</option>
                <option value="location">Location</option>
              </select>
              <select
                value={sevFilter}
                onChange={(e) => setSevFilter(e.target.value)}
                style={{
                  padding: "6px 10px",
                  borderRadius: 10,
                  border: "1px solid rgba(255,255,255,0.12)",
                  background: "rgba(0,0,0,0.15)",
                  color: "inherit",
                  fontSize: 12,
                }}
                title="Filter by severity"
              >
                <option value="all">All severities</option>
                <option value="critical">Critical</option>
                <option value="major">Major</option>
                <option value="minor">Minor</option>
                <option value="warning">Warning</option>
                <option value="info">Info</option>
              </select>
            </div>
          </div>

          <div style={{ marginTop: 14, display: "grid", gap: 10 }}>

            {groups.length > 0 ? (
              <div style={{ marginBottom: 12 }}>
                <div style={{ fontWeight: 800, marginBottom: 6 }}>Root-cause Groups</div>
                <div style={{ display: "grid", gap: 8 }}>
                  {groups.map((g) => (
                    <div key={g.key} style={{ padding: 10, borderRadius: 12, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(255,255,255,0.03)" }}>
                      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                        <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                          <SevBadge sev={g.severity} />
                          <div style={{ fontWeight: 700 }}>{g.title}</div>
                          <div style={{ opacity: 0.75, fontSize: 12 }}>
                            {g.branch ? `${g.branch.confirmed.length} confirmed · ${g.branch.expected.length} potentially affected` : `× ${g.count}`}
                          </div>
                        </div>
                        <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                          {(() => {
                            const rootKey = rootCauseKeyForGroup(g);
                            const inc = incidentByRootKey[rootKey];
                            return (
                              <>
                                {inc ? (
                                  <>
                                    <IncidentStatusBadge status={inc.status} />
                                    <Link
                                      to={`/incidents?id=${encodeURIComponent(inc.id)}`}
                                      style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.95 }}
                                      title="Open incident"
                                    >
                                      Open incident
                                    </Link>
                                    <div style={{ opacity: 0.65, fontSize: 12 }} title={`updated: ${inc.updated_at}`}>Last update: {formatAgeSec(ageFromRFC3339(inc.updated_at) ?? undefined)}</div>
                                    <button
                                      onClick={() => onAckIncident(rootKey, inc.id)}
                                      disabled={creatingKey === rootKey || (inc.status || "").toLowerCase() !== "open"}
                                      style={{
                                        padding: "6px 10px",
                                        borderRadius: 10,
                                        border: "1px solid rgba(255,255,255,0.12)",
                                        background: "rgba(255,255,255,0.05)",
                                        color: "inherit",
                                        cursor: creatingKey === rootKey ? "not-allowed" : "pointer",
                                        fontSize: 12,
                                        opacity: (inc.status || "").toLowerCase() !== "open" ? 0.5 : 0.95,
                                      }}
                                      title="Acknowledge"
                                    >
                                      Ack
                                    </button>
                                    <button
                                      onClick={() => onResolveIncident(rootKey, inc.id)}
                                      disabled={creatingKey === rootKey}
                                      style={{
                                        padding: "6px 10px",
                                        borderRadius: 10,
                                        border: "1px solid rgba(255,255,255,0.12)",
                                        background: "rgba(255,255,255,0.05)",
                                        color: "inherit",
                                        cursor: creatingKey === rootKey ? "not-allowed" : "pointer",
                                        fontSize: 12,
                                        opacity: creatingKey === rootKey ? 0.7 : 0.95,
                                      }}
                                      title="Resolve"
                                    >
                                      Resolve
                                    </button>
                                  </>
                                ) : (
                                  <button
                                    onClick={() => onCreateIncidentFromGroup(g)}
                                    disabled={creatingKey === rootKey}
                                    style={{
                                      padding: "6px 10px",
                                      borderRadius: 10,
                                      border: "1px solid rgba(255,255,255,0.12)",
                                      background: "rgba(255,255,255,0.05)",
                                      color: "inherit",
                                      cursor: creatingKey === rootKey ? "not-allowed" : "pointer",
                                      fontSize: 12,
                                      opacity: creatingKey === rootKey ? 0.7 : 0.95,
                                    }}
                                    title="Create incident"
                                  >
                                    {creatingKey === rootKey ? "Creating…" : "Create incident"}
                                  </button>
                                )}
                              </>
                            );
                          })()}
                          <div style={{ opacity: 0.7, fontSize: 12 }}>{g.location_id || ""}</div>
                          <Link
                            to={topologyHrefForGroup(g)}
                            style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.9 }}
                            title="Open in Topology"
                          >
                            Open in Topology
                          </Link>
                        </div>
                      </div>
                      <div style={{ opacity: 0.85, fontSize: 12, marginTop: 6 }}>{g.message}</div>
                      <div style={{ opacity: 0.7, fontSize: 12, marginTop: 6 }}>
                        {g.impact ? `Impact: ${g.impact}` : null}
                        {g.cause ? ` • Cause: ${g.cause}` : null}
                        {g.cause_device_id ? ` • Device: ${g.cause_device_id}` : null}
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            ) : null}

            {filteredResolved.length > 0 ? (
              <div style={{ marginBottom: 12 }}>
                <div style={{ fontWeight: 800, marginBottom: 6 }}>Recently resolved</div>
                <div style={{ display: "grid", gap: 8 }}>
                  {filteredResolved.slice(0, 10).map((r) => (
                    <div
                      key={r.id}
                      style={{
                        padding: 10,
                        borderRadius: 12,
                        border: "1px solid rgba(34,197,94,0.22)",
                        background: "rgba(34,197,94,0.05)",
                      }}
                    >
                      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                        <div style={{ fontWeight: 700 }}>{r.title}</div>
                        <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                          <Link
                            to={topologyHrefForCandidate(r)}
                            style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.9 }}
                            title="Open in Topology"
                          >
                            Open in Topology
                          </Link>
                          <ResolvedBadge />
                        </div>
                      </div>
                      <div style={{ marginTop: 6, opacity: 0.85, fontSize: 12 }}>{r.message}</div>
                      <div style={{ marginTop: 8 }}>
                        <DataFreshnessBadge ageSec={r.data_age_sec} />
                      </div>
                      <div style={{ marginTop: 8, opacity: 0.75, fontSize: 12 }}>
                        {r.kind}{r.location_id ? ` • ${r.location_id}` : ""}{" "}
                        <span style={{ opacity: 0.65 }}>
                          • resolved {Math.max(0, Math.round((Date.now() - r.resolved_at) / 60_000))}m ago
                        </span>
                      </div>
                    </div>
                  ))}
                  {filteredResolved.length > 10 ? (
                    <div style={{ opacity: 0.65, fontSize: 12 }}>Showing most recent 10…</div>
                  ) : null}
                </div>
              </div>
            ) : null}

            {filteredCands.length === 0 ? (
              <div>
                <div>No alert candidates right now.</div>
                {normalizedQ || kindFilter !== "all" || sevFilter !== "all" ? (
                  <div style={{ marginTop: 6, opacity: 0.75, fontSize: 12 }}>
                    Filters may be hiding results. Clear filters to see everything.
                  </div>
                ) : null}
              </div>
            ) : null}

            {showSuppressed && (suppWaiting.length + suppPolicy.length) > 0 ? (
              <div style={{ display: "grid", gap: 12, marginTop: 10 }}>
                {suppWaiting.length > 0 ? (
                  <div>
                    <div style={{ fontWeight: 800, marginBottom: 6 }}>
                      Suppressed (Waiting)
                      <span style={{ marginLeft: 8, opacity: 0.7, fontSize: 12 }}>
                        ({Math.min(filteredSuppWaiting.length, 25)} of {suppWaiting.length})
                      </span>
                    </div>
                    {filteredSuppWaiting.length === 0 ? (
                      <div style={{ opacity: 0.7, fontSize: 12 }}>No matches for current filters.</div>
                    ) : (
                      <div style={{ display: "grid", gap: 8 }}>
                        {filteredSuppWaiting.slice(0, 25).map((c) => (
                          <div key={c.id} style={{ padding: 10, borderRadius: 12, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(255,255,255,0.03)" }}>
                            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                              <div style={{ fontWeight: 700 }}>{c.title}</div>
                              <SevBadge sev={c.severity} />
                            </div>
                            <div style={{ marginTop: 6, display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                              <div style={{ opacity: 0.75, fontSize: 12 }}>{c.kind}{c.location_id ? ` • ${c.location_id}` : ""}</div>
                              <Link
                                to={topologyHrefForCandidate(c)}
                                style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.9 }}
                                title="Open in Topology"
                              >
                                Open in Topology
                              </Link>
                            </div>
                            <div style={{ marginTop: 6, opacity: 0.85, fontSize: 12 }}>{c.message}</div>
                            <div style={{ marginTop: 8 }}>
                              <DataFreshnessBadge ageSec={c.data_age_sec} />
                            </div>
                            <div style={{ marginTop: 6, opacity: 0.75, fontSize: 12 }}>
                              {explainReason(c.suppressed_reason, c.severity, c.state_age_sec)}
                            </div>
                          </div>
                        ))}
                        {filteredSuppWaiting.length > 25 ? <div style={{ opacity: 0.65, fontSize: 12 }}>Showing first 25…</div> : null}
                      </div>
                    )}
                  </div>
                ) : null}

                {suppPolicy.length > 0 ? (
                  <div>
                    <div style={{ fontWeight: 800, marginBottom: 6 }}>
                      Suppressed (Policy)
                      <span style={{ marginLeft: 8, opacity: 0.7, fontSize: 12 }}>
                        ({Math.min(filteredSuppPolicy.length, 25)} of {suppPolicy.length})
                      </span>
                    </div>
                    {filteredSuppPolicy.length === 0 ? (
                      <div style={{ opacity: 0.7, fontSize: 12 }}>No matches for current filters.</div>
                    ) : (
                      <div style={{ display: "grid", gap: 8 }}>
                        {filteredSuppPolicy.slice(0, 25).map((c) => (
                          <div key={c.id} style={{ padding: 10, borderRadius: 12, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(255,255,255,0.03)" }}>
                            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                              <div style={{ fontWeight: 700 }}>{c.title}</div>
                              <SevBadge sev={c.severity} />
                            </div>
                            <div style={{ marginTop: 6, display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                              <div style={{ opacity: 0.75, fontSize: 12 }}>{c.kind}{c.location_id ? ` • ${c.location_id}` : ""}</div>
                              <Link
                                to={topologyHrefForCandidate(c)}
                                style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.9 }}
                                title="Open in Topology"
                              >
                                Open in Topology
                              </Link>
                            </div>
                            <div style={{ marginTop: 6, opacity: 0.85, fontSize: 12 }}>{c.message}</div>
                            <div style={{ marginTop: 8 }}>
                              <DataFreshnessBadge ageSec={c.data_age_sec} />
                            </div>
                            <div style={{ marginTop: 6, opacity: 0.75, fontSize: 12 }}>
                              {explainReason(c.suppressed_reason, c.severity, c.state_age_sec)}
                            </div>
                          </div>
                        ))}
                        {filteredSuppPolicy.length > 25 ? <div style={{ opacity: 0.65, fontSize: 12 }}>Showing first 25…</div> : null}
                      </div>
                    )}
                  </div>
                ) : null}
              </div>
            ) : null}
            {filteredCands.map((c) => (
              <div
                key={c.id}
                style={{
                  padding: 12,
                  borderRadius: 12,
                  border: "1px solid rgba(255,255,255,0.12)",
                  background: "rgba(255,255,255,0.04)",
                }}
              >
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
                  <div style={{ fontWeight: 600 }}>{c.title}</div>
                  <div style={{ display: "flex", alignItems: "center", gap: 10 }}>
                    {(() => {
                      const rootKey = rootCauseKeyForCandidate(c);
                      const inc = incidentByRootKey[rootKey];
                      return inc ? (
                        <>
                          <IncidentStatusBadge status={inc.status} />
                          <Link
                            to={`/incidents?id=${encodeURIComponent(inc.id)}`}
                            style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.9 }}
                            title="Open incident"
                          >
                            Open incident
                          </Link>
                          <div style={{ opacity: 0.65, fontSize: 12 }} title={`updated: ${inc.updated_at}`}>
                            Last update: {formatAgeSec(ageFromRFC3339(inc.updated_at) ?? undefined)}
                          </div>
                          <button
                            onClick={() => onAckIncident(rootKey, inc.id)}
                            disabled={creatingKey === rootKey || (inc.status || "").toLowerCase() !== "open"}
                            style={{
                              padding: "6px 10px",
                              borderRadius: 10,
                              border: "1px solid rgba(255,255,255,0.12)",
                              background: "rgba(255,255,255,0.05)",
                              color: "inherit",
                              cursor: creatingKey === rootKey ? "not-allowed" : "pointer",
                              fontSize: 12,
                              opacity: (inc.status || "").toLowerCase() !== "open" ? 0.5 : 0.95,
                            }}
                            title="Acknowledge"
                          >
                            Ack
                          </button>
                          <button
                            onClick={() => onResolveIncident(rootKey, inc.id)}
                            disabled={creatingKey === rootKey}
                            style={{
                              padding: "6px 10px",
                              borderRadius: 10,
                              border: "1px solid rgba(255,255,255,0.12)",
                              background: "rgba(255,255,255,0.05)",
                              color: "inherit",
                              cursor: creatingKey === rootKey ? "not-allowed" : "pointer",
                              fontSize: 12,
                              opacity: creatingKey === rootKey ? 0.7 : 0.95,
                            }}
                            title="Resolve"
                          >
                            Resolve
                          </button>
                        </>
                      ) : (
                        <button
                          onClick={() => onCreateIncidentFromCandidate(c)}
                          disabled={creatingKey === rootKey}
                          style={{
                            padding: "6px 10px",
                            borderRadius: 10,
                            border: "1px solid rgba(255,255,255,0.12)",
                            background: "rgba(255,255,255,0.05)",
                            color: "inherit",
                            cursor: creatingKey === rootKey ? "not-allowed" : "pointer",
                            fontSize: 12,
                            opacity: creatingKey === rootKey ? 0.7 : 0.95,
                          }}
                          title="Create incident"
                        >
                          {creatingKey === rootKey ? "Creating…" : "Create incident"}
                        </button>
                      );
                    })()}
                    <Link
                      to={topologyHrefForCandidate(c)}
                      style={{ color: "#93c5fd", textDecoration: "none", fontSize: 12, opacity: 0.9 }}
                      title="Open in Topology"
                    >
                      Open in Topology
                    </Link>
                    <SevBadge sev={c.severity} />
                  </div>
                </div>
                <div style={{ marginTop: 6, opacity: 0.85, fontSize: 12 }}>{c.message}</div>
                <div style={{ marginTop: 8 }}>
                  <DataFreshnessBadge ageSec={c.data_age_sec} />
                </div>
                <div style={{ marginTop: 8, display: "flex", flexWrap: "wrap", gap: 8, opacity: 0.75, fontSize: 12 }}>
                  <span>kind: {c.kind}</span>
                  <span>state: {c.state}</span>
                  {typeof c.state_age_sec === "number" ? <span>state_age: {Math.round(c.state_age_sec)}s</span> : null}
                  {c.location_id ? <span>location: {c.location_id}</span> : null}
                  {c.cause ? <span>cause: {c.cause}</span> : null}
                  {c.impact ? <span>impact: {c.impact}</span> : null}
                  {c.cause_device_id ? <span>cause_device: {c.cause_device_id}</span> : null}
                </div>
              </div>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}
