import React, { useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { ackIncident, commentIncident, fetchIncident, listIncidents, resolveIncident, type Incident, type IncidentEntity, type IncidentEvent } from "../api/incidents.z4";
import { Button } from "../components/ui";

function Pill({ children }: { children: React.ReactNode }) {
  return (
    <span
      style={{
        padding: "2px 10px",
        borderRadius: 999,
        border: "1px solid rgba(255,255,255,0.12)",
        background: "rgba(255,255,255,0.06)",
        fontSize: 12,
        opacity: 0.95,
      }}
    >
      {children}
    </span>
  );
}

function fmtTime(s?: string | null) {
  if (!s) return "";
  // RFC3339 from backend; keep readable.
  return s.replace("T", " ").replace("Z", "");
}

function firstEntityId(entities: IncidentEntity[], entityType: string): string {
  const t = entityType.toLowerCase();
  const hit = entities.find((e) => String((e as any).entity_type || "").toLowerCase() === t);
  return hit ? String((hit as any).entity_id || "") : "";
}

function explainIncident(it: Incident): string {
  const title = String(it.title || "");
  const key = String(it.root_cause_key || "");
  const code = title.includes(":") ? title.split(":").slice(1).join(":").trim() : "";
  const hay = `${code} ${key}`.toUpperCase();

  // Keep this mapping small and safe; expand later if needed.
  if (hay.includes("UNREACHABLE_UPSTREAM") || (hay.includes("UPSTREAM") && hay.includes("UNREACHABLE"))) {
    if (hay.includes("ANCESTOR_DOWN") || hay.includes("DESCEND")) {
      return "Upstream connectivity loss is causing this location (and its descendants) to be unreachable.";
    }
    return "Upstream connectivity loss is preventing this location from being reached.";
  }
  if (hay.includes("LOCAL_DOWN")) {
    return "Local connectivity appears down at this location (the issue is within the site).";
  }
  if (hay.includes("UPLINK") && (hay.includes("DOWN") || hay.includes("UNREACHABLE"))) {
    return "The uplink is down or unreachable, affecting downstream reachability for this location.";
  }
  if (hay.includes("DEVICE_DOWN") || hay.includes("HOST_DOWN") || (hay.includes("PING") && hay.includes("FAIL"))) {
    return "A device is not responding, which may indicate it is offline or unreachable.";
  }
  if (hay.includes("LOSS") || hay.includes("PACKET")) {
    return "Packet loss is detected, which may degrade connectivity and service.";
  }

  const m = title.match(/:\s*([A-Z0-9_\-|]+)\s*$/i);
  const suffix = m?.[1] ? String(m[1]).toUpperCase() : "";
  if (suffix) return `Incident detected: ${suffix.replace(/\|/g, " / ")}`;

  return "Incident detected. Use Topology to analyze the root cause.";
}


export default function IncidentsPage() {
  const [searchParams] = useSearchParams();
  const selectedId = searchParams.get("id") || "";

  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [items, setItems] = useState<Incident[]>([]);
  const [status, setStatus] = useState<string>("all");

  const [detailLoading, setDetailLoading] = useState(false);
  const [incident, setIncident] = useState<Incident | null>(null);
  const [events, setEvents] = useState<IncidentEvent[]>([]);
  const [entities, setEntities] = useState<IncidentEntity[]>([]);
  const [commentText, setCommentText] = useState<string>("");
  const [commentBusy, setCommentBusy] = useState(false);

  async function loadList() {
    setLoading(true);
    setError(null);
    try {
      const res = await listIncidents({ status: status === "all" ? "" : status, limit: 200 });
      setItems(res.items || []);
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }

  async function loadDetail(id: string) {
    if (!id) {
      setIncident(null);
      setEvents([]);
      setEntities([]);
      return;
    }
    setDetailLoading(true);
    setError(null);
    try {
      const res = await fetchIncident(id);
      setIncident(res.incident || null);
      setEvents(res.events || []);
      setEntities(res.entities || []);
      setCommentText("");
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setDetailLoading(false);
    }
  }

  useEffect(() => {
    loadList();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [status]);

  useEffect(() => {
    loadDetail(selectedId);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId]);

  const selected = useMemo(() => {
    return selectedId ? items.find((x) => x.id === selectedId) || incident : null;
  }, [items, selectedId, incident]);

  const topologyHref = useMemo(() => {
    const locId = firstEntityId(entities, "location");
    if (locId) return `/topology?loc=${encodeURIComponent(locId)}`;
    const mac = firstEntityId(entities, "device");
    if (mac) return `/topology?mac=${encodeURIComponent(mac)}`;
    return "";
  }, [entities]);

  async function doAck() {
    if (!selectedId) return;
    setDetailLoading(true);
    try {
      await ackIncident(selectedId);
      await loadDetail(selectedId);
      await loadList();
    } finally {
      setDetailLoading(false);
    }
  }

  async function doResolve() {
    if (!selectedId) return;
    setDetailLoading(true);
    try {
      await resolveIncident(selectedId);
      await loadDetail(selectedId);
      await loadList();
    } finally {
      setDetailLoading(false);
    }
  }

  async function doComment() {
    if (!selectedId) return;
    const msg = commentText.trim();
    if (!msg) return;
    setCommentBusy(true);
    setError(null);
    try {
      await commentIncident(selectedId, msg);
      setCommentText("");
      await loadDetail(selectedId);
      await loadList();
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setCommentBusy(false);
    }
  }

  return (
    <div className="trustedPage" style={{ padding: 16 }}>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
        <div>
          <div className="dashTitle3d">Incidents</div>
          <div className="pageSubtitle">
            Review and manage connectivity incidents across your network.
          </div>
        </div>
        <button
          onClick={() => loadList()}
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

      {error ? <div style={{ marginTop: 12, color: "#ef4444" }}>Error: {error}</div> : null}

      <div style={{ marginTop: 12, display: "grid", gridTemplateColumns: "minmax(320px, 420px) 1fr", gap: 12 }}>
        <div style={{ padding: 12, borderRadius: 12, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(255,255,255,0.04)" }}>
          <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
            <div style={{ fontWeight: 800 }}>List</div>
            <select
              value={status}
              onChange={(e) => setStatus(e.target.value)}
              style={{
                padding: "6px 10px",
                borderRadius: 10,
                border: "1px solid rgba(255,255,255,0.12)",
                background: "rgba(0,0,0,0.15)",
                color: "inherit",
                fontSize: 12,
              }}
              title="Filter by status"
            >
              <option value="all">All</option>
              <option value="open">Open</option>
              <option value="ack">Ack</option>
              <option value="resolved">Resolved</option>
            </select>
          </div>
          <div style={{ marginTop: 10, opacity: 0.75, fontSize: 12 }}>{loading ? "Loading…" : `${items.length} incident(s)`}</div>

          <div style={{ marginTop: 10, display: "grid", gap: 8 }}>
            {items.map((it) => (
              <Link
                key={it.id}
                to={`/incidents?id=${encodeURIComponent(it.id)}`}
                style={{
                  textDecoration: "none",
                  color: "inherit",
                  padding: 10,
                  borderRadius: 12,
                  border: it.id === selectedId ? "1px solid rgba(147,197,253,0.45)" : "1px solid rgba(255,255,255,0.10)",
                  background: it.id === selectedId ? "rgba(147,197,253,0.06)" : "rgba(255,255,255,0.03)",
                }}
              >
                <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                  <div style={{ fontWeight: 700, fontSize: 13, lineHeight: "16px" }}>{it.title}</div>
                  <Pill>{it.status}</Pill>
                </div>
                <div style={{ marginTop: 6, display: "flex", flexWrap: "wrap", gap: 8, opacity: 0.75, fontSize: 12 }}>
                  <Pill>{it.severity}</Pill>
                  <span style={{ opacity: 0.8 }}>updated: {fmtTime(it.updated_at)}</span>
                </div>
              </Link>
            ))}
            {!loading && items.length === 0 ? <div style={{ opacity: 0.7, fontSize: 12 }}>No incidents.</div> : null}
          </div>
        </div>

        <div style={{ padding: 12, borderRadius: 12, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(255,255,255,0.04)" }}>
          {!selectedId ? (
            <div style={{ opacity: 0.75 }}>Select an incident from the list.</div>
          ) : detailLoading ? (
            <div>Loading…</div>
          ) : !selected ? (
            <div style={{ opacity: 0.75 }}>Incident not found.</div>
          ) : (
            <>
              <div style={{ display: "flex", alignItems: "flex-start", justifyContent: "space-between", gap: 12 }}>
                <div>
                  <div style={{ fontWeight: 800, fontSize: 18 }}>{selected.title}</div>
                  <div style={{ marginTop: 8, display: "flex", flexWrap: "wrap", gap: 8 }}>
                    <Pill>status: {selected.status}</Pill>
                    <Pill>severity: {selected.severity}</Pill>
                    <Pill>created: {fmtTime(selected.created_at)}</Pill>
                    <Pill>updated: {fmtTime(selected.updated_at)}</Pill>
                    {selected.resolved_at ? <Pill>resolved: {fmtTime(selected.resolved_at)}</Pill> : null}
                  </div>
                  <div style={{ marginTop: 10, padding: 10, borderRadius: 12, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(0,0,0,0.12)" }}>
                    <div style={{ fontWeight: 800, fontSize: 12, marginBottom: 6 }}>Explanation</div>
                    <div style={{ opacity: 0.85, fontSize: 12, lineHeight: "16px" }}>{explainIncident(selected)}</div>
                    <div style={{ marginTop: 8, opacity: 0.65, fontSize: 11 }}>Root-cause key: {selected.root_cause_key}</div>
                  </div>
                </div>
                <div style={{ display: "flex", gap: 10 }}>
                  {topologyHref ? (
                    <Link
                      to={topologyHref}
                      style={{
                        padding: "8px 12px",
                        borderRadius: 10,
                        border: "1px solid rgba(255,255,255,0.12)",
                        background: "rgba(255,255,255,0.06)",
                        color: "inherit",
                        textDecoration: "none",
                        display: "inline-flex",
                        alignItems: "center",
                        justifyContent: "center",
                      }}
                      title="Open this incident context in Topology"
                    >
                      Open in Topology
                    </Link>
                  ) : null}
                  <Button
                    variant="secondary"
                    onClick={doAck}
                    disabled={selected.status !== "open"}
                    style={{
                      padding: "8px 12px",
                      borderRadius: 10,
                      border: "1px solid rgba(255,255,255,0.12)",
                      background: selected.status === "open" ? "rgba(255,255,255,0.06)" : "rgba(255,255,255,0.03)",
                      color: "inherit",
                      cursor: selected.status === "open" ? "pointer" : "not-allowed",
                    }}
                  >
                    Ack
                  </Button>
                  <Button
                    variant="danger"
                    onClick={doResolve}
                    disabled={selected.status === "resolved"}
                    style={{
                      padding: "8px 12px",
                      borderRadius: 10,
                      border: "1px solid rgba(255,255,255,0.12)",
                      background: selected.status !== "resolved" ? "rgba(255,255,255,0.06)" : "rgba(255,255,255,0.03)",
                      color: "inherit",
                      cursor: selected.status !== "resolved" ? "pointer" : "not-allowed",
                    }}
                  >
                    Resolve
                  </Button>
                </div>
              </div>

              <div style={{ marginTop: 14, display: "grid", gridTemplateColumns: "1fr 1fr", gap: 12 }}>
                <div style={{ padding: 12, borderRadius: 12, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(0,0,0,0.10)" }}>
                  <div style={{ fontWeight: 800, marginBottom: 8 }}>Entities</div>
                  {entities.length === 0 ? (
                    <div style={{ opacity: 0.75, fontSize: 12 }}>No entities.</div>
                  ) : (
                    <div style={{ display: "grid", gap: 8 }}>
                      {entities.map((e, idx) => (
                        <div key={idx} style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                          <div style={{ fontSize: 12, opacity: 0.9 }}>{e.entity_type}: {e.entity_id}</div>
                          <Pill>{e.role}</Pill>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                <div style={{ padding: 12, borderRadius: 12, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(0,0,0,0.10)" }}>
                  <div style={{ fontWeight: 800, marginBottom: 8 }}>Timeline</div>
                  {events.length === 0 ? (
                    <div style={{ opacity: 0.75, fontSize: 12 }}>No events.</div>
                  ) : (
                    <div style={{ display: "grid", gap: 8 }}>
                      {events.map((ev) => (
                        <div key={ev.id} style={{ display: "flex", alignItems: "flex-start", justifyContent: "space-between", gap: 10 }}>
                          <div style={{ fontSize: 12, opacity: 0.9 }}>
                            <div style={{ fontWeight: 700 }}>{ev.type}</div>
                            <div style={{ opacity: 0.75, whiteSpace: "pre-wrap" }}>{ev.message}</div>
                          </div>
                          <Pill>{fmtTime(ev.at)}</Pill>
                        </div>
                      ))}
                    </div>
                  )}

                  <div style={{ marginTop: 12, borderTop: "1px solid rgba(255,255,255,0.08)", paddingTop: 12 }}>
                    <div style={{ fontWeight: 800, marginBottom: 8 }}>Add comment</div>
                    <textarea
                      value={commentText}
                      onChange={(e) => setCommentText(e.target.value)}
                      placeholder="Write a short comment…"
                      rows={3}
                      style={{
                        width: "100%",
                        resize: "vertical",
                        padding: 10,
                        borderRadius: 10,
                        border: "1px solid rgba(255,255,255,0.12)",
                        background: "rgba(0,0,0,0.15)",
                        color: "inherit",
                        fontSize: 12,
                        lineHeight: "16px",
                      }}
                    />
                    <div style={{ marginTop: 8, display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                      <div style={{ opacity: 0.65, fontSize: 11 }}>Comments are stored as timeline events (no users/RBAC yet).</div>
                      <Button
                        variant="primary"
                        loading={commentBusy}
                        onClick={doComment}
                        disabled={commentBusy || commentText.trim().length === 0}
                        style={{
                          padding: "8px 12px",
                          borderRadius: 10,
                          border: "1px solid rgba(255,255,255,0.12)",
                          background: commentBusy || commentText.trim().length === 0 ? "rgba(255,255,255,0.03)" : "rgba(255,255,255,0.06)",
                          color: "inherit",
                          cursor: commentBusy || commentText.trim().length === 0 ? "not-allowed" : "pointer",
                        }}
                      >
                        Save comment
                      </Button>
                    </div>
                  </div>
                </div>
              </div>

            </>
          )}
        </div>
      </div>

      <div style={{ marginTop: 14, opacity: 0.75, fontSize: 12 }}>
        Tip: Incidents are created from Alert Readiness via the “Create incident” action.
        &nbsp;You can still open Topology from Alerts for root-cause analysis.
      </div>
    </div>
  );
}
