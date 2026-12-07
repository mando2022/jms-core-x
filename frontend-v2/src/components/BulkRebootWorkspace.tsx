import {useEffect, useMemo, useRef, useState} from "react";
import {createPortal} from "react-dom";
import {useTranslation} from "react-i18next";
import {canAdmin, canOperate, useAppRole} from "../auth/navigation";
import type {UiDevice} from "../models/UiDevice";
import {fromTrustedItemZ4} from "../api/adapters/trustedAdapter.z4";
import {fetchGroupsZ4, type Group} from "../api/groups.z4";
import {normalizeMac} from "../api/adapters/normalize";
import {hasRebootGroups, matchesRebootScope, canStartRebootPreflight} from "../lib/rebootTarget";
import {fetchAutoRebootConfig, fetchBulkRebootStatus, fetchRecentRebootBatches, cancelBulkReboot, preflightReboot, saveAutoRebootConfig, startBulkReboot, type AutoRebootConfig, type AutoRebootSchedule, type BulkRebootState, type RebootBatchSummary, type RebootPreflight, type RebootOrderMode, type RebootTargetSelector} from "../api/deviceActions";
import {ManagementAccessModal} from "./ManagementAccessModal";
import {GroupMultiSelect} from "./GroupMultiSelect";
import {StatusPill} from "./StatusPill";
import {Button, useToast} from "./ui";

export function BulkRebootWorkspace({onSaved, initialSelectedMacs, openSchedules = false, inventoryRevision = 0}: {onSaved: () => void; initialSelectedMacs?: string[]; openSchedules?: boolean; inventoryRevision?: number}) {
  const role = useAppRole();
  const {t} = useTranslation();
  const toast = useToast();
  const [items, setItems] = useState<UiDevice[]>([]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [managementAccessTarget, setManagementAccessTarget] = useState<UiDevice | null>(null);
  const [managementAccessResumePreflight, setManagementAccessResumePreflight] = useState(false);
  const opened = useRef(false);
  useEffect(() => {
    let alive = true;
    setLoading(true);
    void Promise.all([fetch("/api/trusted/list").then(async r => {
      if (!r.ok) throw new Error(`Managed inventory unavailable (HTTP ${r.status})`);
      const data = await r.json();
      if (!Array.isArray(data)) throw new Error("Invalid managed inventory response");
      return data.map(fromTrustedItemZ4);
    }), fetchGroupsZ4()]).then(([devices, inventoryGroups]) => {
      if (!alive) return;
      if (!Array.isArray(inventoryGroups)) throw new Error("Invalid group inventory response");
      setItems(devices); setGroups(inventoryGroups); setLoadError("");
    }).catch(e => {if (alive) setLoadError(String(e));}).finally(() => {if (alive) setLoading(false);});
    return () => {alive = false;};
  }, [inventoryRevision]);
  const [autoRebootOpen, setAutoRebootOpen] = useState(false);
  const [autoRebootCfg, setAutoRebootCfg] = useState<AutoRebootConfig>({ version: 2, schedules: [] });
  const [autoRebootBusy, setAutoRebootBusy] = useState(false);
  const [rebootScopeOpen, setRebootScopeOpen] = useState(false);
  const [rebootScopeAll, setRebootScopeAll] = useState(true);
  const [rebootScopeTarget, setRebootScopeTarget] = useState<RebootTargetSelector>({});
  const [bulkRebootState, setBulkRebootState] = useState<BulkRebootState | null>(null);
  const [recentInterruptedBatch, setRecentInterruptedBatch] = useState<RebootBatchSummary | null>(null);
  const [rebootPreflightOpen, setRebootPreflightOpen] = useState(false);
  const [rebootPreflightBusy, setRebootPreflightBusy] = useState(false);
  const [rebootPreflightData, setRebootPreflightData] = useState<RebootPreflight | null>(null);
  const [rebootOrderMode, setRebootOrderMode] = useState<RebootOrderMode>("downstream_upstream");
  const [rebootBatchMacs, setRebootBatchMacs] = useState<string[] | null>(null);
  const [rebootBatchTarget, setRebootBatchTarget] = useState<RebootTargetSelector | null>(null);
  const bulkRebootPollRef = useRef<number | null>(null);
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

  function stopBulkRebootPolling() {
    if (bulkRebootPollRef.current != null) {
      window.clearInterval(bulkRebootPollRef.current);
      bulkRebootPollRef.current = null;
    }
  }

  function watchBulkReboot(initial: BulkRebootState) {
    stopBulkRebootPolling();
    setBulkRebootState(initial);
    if (["done","completed_with_errors","blocked","interrupted","cancelled"].includes(initial.state)) return;
    bulkRebootPollRef.current = window.setInterval(async () => {
      try {
        const cur = await fetchBulkRebootStatus(initial.id);
        setBulkRebootState(cur);
        if (["done","completed_with_errors","blocked","interrupted","cancelled"].includes(cur.state)) {stopBulkRebootPolling(); onSaved();}
      } catch {
        stopBulkRebootPolling();
        toast.error("Operation status could not be refreshed. Refresh Reboot Operations to inspect the saved batch.");
      }
    }, 2000);
  }

  async function openRebootBatchPreflight(macs: string[] | null, target?: RebootTargetSelector | null) {
    if (macs !== null && !macs.length) {toast.error("Selected reboot scope is empty; choose a fresh scope."); return;}
    setRebootBatchMacs(macs);
    setRebootBatchTarget(target || null);
    setRebootPreflightOpen(true);
    setRebootPreflightBusy(true);
    setRebootPreflightData(null);
    try {
      const base = macs?.length ? { macs } : target ? { target } : { all: true as const };
      const pf = await preflightReboot({ ...base, order_mode: rebootOrderMode });
      setRebootPreflightData(pf);
    } catch (e) {
      setRebootPreflightData(null);
      toast.error(String(e));
    } finally { setRebootPreflightBusy(false); }
  }

  async function refreshRebootPreflight(mode: RebootOrderMode, manualOrder?: string[]) {
    setRebootOrderMode(mode); setRebootPreflightBusy(true);
    setRebootPreflightData(null);
    try {
      const base = rebootBatchMacs?.length ? { macs: rebootBatchMacs } : rebootBatchTarget ? { target: rebootBatchTarget } : { all: true as const };
      setRebootPreflightData(await preflightReboot({ ...base, order_mode: mode, manual_order: mode === "manual" ? manualOrder : undefined }));
    } catch (e) { toast.error(String(e)); }
    finally { setRebootPreflightBusy(false); }
  }

  function movePreflightItem(index: number, delta: number) {
    if (!rebootPreflightData || rebootOrderMode !== "manual") return;
    const next = [...rebootPreflightData.items]; const to = index + delta;
    if (to < 0 || to >= next.length) return;
    [next[index], next[to]] = [next[to], next[index]];
    next.forEach((x, i) => { x.position = i + 1; });
    setRebootPreflightData({ ...rebootPreflightData, items: next });
  }

  function fixFirstMissingRebootCredential() {
    const target = rebootPreflightData?.items.find((x) => !x.ready && /missing effective (username|password)/i.test(x.reason || ""));
    if (!target) return;
    const device = items.find((d) => normalizeMac(d.mac || "") === normalizeMac(target.mac));
    if (!device) return;
    setRebootPreflightOpen(false);
    setManagementAccessResumePreflight(true);
    setManagementAccessTarget(device);
  }

  async function startFromPreflight(startReadyOnly: boolean) {
    if (!canOperate(role) || !canStartRebootPreflight(rebootPreflightData, startReadyOnly) || loading || loadError) return;
    if (!rebootPreflightData) return;
    setRebootPreflightBusy(true);
    try {
      const manual_order = rebootOrderMode === "manual" ? rebootPreflightData.items.map(x => x.mac) : undefined;
      const b = await startBulkReboot(rebootBatchMacs || undefined, { target: rebootBatchMacs?.length ? undefined : (rebootBatchTarget || undefined), order_mode: rebootOrderMode, manual_order, start_ready_only: startReadyOnly });
      setRebootPreflightOpen(false); watchBulkReboot(b); onSaved();
    } catch (e) { toast.error(String(e)); }
    finally { setRebootPreflightBusy(false); }
  }

  function targetEmpty(target?: RebootTargetSelector): boolean {return !hasRebootGroups(target);}
  function deviceMatchesTarget(d: UiDevice, target?: RebootTargetSelector): boolean {
    return matchesRebootScope(target, kind => readGroupIdsByType(d, kind));
  }

  function scopedManagedMacOrder(target?: RebootTargetSelector): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const d of items) {
      if (!deviceMatchesTarget(d, target)) continue;
      const mac = normalizeMac(String(d.mac || ""));
      if (!mac || seen.has(mac)) continue;
      seen.add(mac); out.push(String(d.mac));
    }
    return out;
  }

  function mergeAutoManualOrder(saved?: string[], target?: RebootTargetSelector): string[] {
    const current = scopedManagedMacOrder(target);
    const byKey = new Map(current.map((m) => [normalizeMac(m), m]));
    const seen = new Set<string>();
    const out: string[] = [];
    for (const raw of saved || []) {
      const k = normalizeMac(raw); const actual = byKey.get(k);
      if (k && actual && !seen.has(k)) { seen.add(k); out.push(actual); }
    }
    for (const raw of current) {
      const k = normalizeMac(raw);
      if (k && !seen.has(k)) { seen.add(k); out.push(raw); }
    }
    return out;
  }

  function makeAutoSchedule(): AutoRebootSchedule {
    const id = typeof crypto !== "undefined" && typeof crypto.randomUUID === "function" ? crypto.randomUUID() : `schedule-${Date.now()}-${Math.random().toString(16).slice(2)}`;
    return { id, name: "New schedule", enabled: false, cadence: "daily", time: "03:00", weekday: 0, order_mode: "downstream_upstream", manual_order: [], scope_mode: "groups", target: {}, timezone: "Africa/Cairo" };
  }

  function updateAutoSchedule(id: string, patch: Partial<AutoRebootSchedule>) {
    setAutoRebootCfg((cfg) => ({ ...cfg, version: 2, schedules: (cfg.schedules || []).map((x) => x.id === id ? { ...x, ...patch } : x) }));
  }

  function updateAutoScheduleTarget(id: string, patch: Partial<RebootTargetSelector>) {
    setAutoRebootCfg((cfg) => ({
      ...cfg,
      version: 2,
      schedules: (cfg.schedules || []).map((x) => x.id === id ? { ...x, scope_mode: "groups", target: { ...(x.target || {}), ...patch } } : x),
    }));
  }

  function moveAutoManualItem(scheduleId: string, index: number, delta: number) {
    const schedule = (autoRebootCfg.schedules || []).find((x) => x.id === scheduleId);
    if (!schedule) return;
    const next = [...mergeAutoManualOrder(schedule.manual_order, schedule.target)];
    const to = index + delta;
    if (to < 0 || to >= next.length) return;
    [next[index], next[to]] = [next[to], next[index]];
    updateAutoSchedule(scheduleId, { manual_order: next });
  }

  async function openAutoRebootSettings() {
    setAutoRebootOpen(true);
    setAutoRebootBusy(true);
    try {
      const c = await fetchAutoRebootConfig();
      const schedules = Array.isArray(c.schedules) ? c.schedules : [];
      setAutoRebootCfg({
        version: 2,
        schedules: schedules.map((x) => ({ ...x, scope_mode: "groups", target: x.target || {}, manual_order: x.order_mode === "manual" ? mergeAutoManualOrder(x.manual_order, x.target) : (x.manual_order || []) })),
      });
    } catch (e) { setAutoRebootOpen(false); toast.error(String(e)); }
    finally {setAutoRebootBusy(false);}
  }


  async function saveAutoRebootSettingsUi() {
    if (!canAdmin(role) || autoRebootBusy || loading || loadError) return;
    const invalid = autoRebootCfg.schedules.find(x => targetEmpty(x.target) || (x.enabled && !items.some(d => deviceMatchesTarget(d, x.target))));
    if (invalid) {toast.error(`${invalid.name}: ${targetEmpty(invalid.target) ? "select at least one group" : "no device belongs to every selected group"}`); return;}
    setAutoRebootBusy(true);
    try {
      const payload: AutoRebootConfig = {
        version: 2,
        schedules: (autoRebootCfg.schedules || []).map((x) => x.order_mode === "manual" ? { ...x, manual_order: mergeAutoManualOrder(x.manual_order, x.target) } : x),
      };
      setAutoRebootCfg(await saveAutoRebootConfig(payload)); setAutoRebootOpen(false); onSaved();
    }
    catch (e) { toast.error(String(e)); }
    finally { setAutoRebootBusy(false); }
  }

  // Durable batch recovery: after a Core-X restart, in-memory job polling is gone
  // but the batch tables remain. Surface the newest interrupted batch so the
  // operator can see exactly where execution stopped instead of silently losing it.
  useEffect(() => {
    if (!canOperate(role)) return;
    let alive = true;
    fetchRecentRebootBatches(12).then((rows) => {
      if (!alive) return;
      setRecentInterruptedBatch((Array.isArray(rows) ? rows : []).find((b) => b.state === "interrupted") || null);
    }).catch(() => { /* non-critical recovery notice */ });
    return () => { alive = false; };
  }, [role]);

  useEffect(() => () => stopBulkRebootPolling(), []);
  useEffect(() => {
    if (loading || loadError || opened.current || !canOperate(role)) return;
    opened.current = true;
    if (initialSelectedMacs?.length) {
      const managed = new Set(items.map(d => normalizeMac(d.mac || "")));
      const requested = [...new Set(initialSelectedMacs.map(mac => normalizeMac(mac)).filter((mac): mac is string => !!mac))];
      if (!requested.length || initialSelectedMacs.some(mac => !normalizeMac(mac)) || requested.some(mac => !managed.has(mac))) {toast.error("Selected devices changed. Select a fresh scope before proceeding."); return;}
      void openRebootBatchPreflight(requested);
    } else if (openSchedules && canAdmin(role)) void openAutoRebootSettings();
  }, [loading, loadError, role, initialSelectedMacs, openSchedules]);
  return <section className="cxRebootPageSection">
    <h2>Reboot controls</h2>
    <p className="cxRebootOperationsHint">Bulk reboots and automatic schedules are managed here. Each selected group is required; one group is sufficient.</p>
    {loadError && <p role="alert">{loadError}. Refresh this page to retry.</p>}
    <div className="cxRebootPageActions">
      {canOperate(role) && <Button variant="primary" disabled={loading || !!loadError} onClick={() => {setRebootScopeAll(true); setRebootScopeTarget({}); setRebootScopeOpen(true);}}>Reboot All / Scope</Button>}
      {canAdmin(role) && <Button disabled={loading || !!loadError || autoRebootBusy} onClick={() => void openAutoRebootSettings()}>Manage automatic schedules</Button>}
      {loading && <span>Loading managed devices and groups…</span>}
    </div>
      {recentInterruptedBatch && (
        <div style={{ display:"flex", justifyContent:"space-between", alignItems:"center", gap:12, padding:"10px 12px", borderRadius:10, border:"1px solid rgba(245,158,11,.45)", background:"rgba(120,53,15,.18)" }}>
          <div>
            <div style={{fontWeight:800,color:"#fbbf24"}}>Previous reboot batch was interrupted</div>
            <div style={{fontSize:12,opacity:.75}}>Batch {recentInterruptedBatch.id} stopped around item {Math.max(0, recentInterruptedBatch.current_index)}/{recentInterruptedBatch.total_items}. Persistent history was kept.</div>
          </div>
          <div style={{display:"flex",gap:8}}>
            <button onClick={async()=>{ try { setBulkRebootState(await fetchBulkRebootStatus(recentInterruptedBatch.id)); } catch(e){ toast.error(String(e)); } }}>Review</button>
            <button onClick={()=>setRecentInterruptedBatch(null)}>Dismiss</button>
          </div>
        </div>
      )}

      {bulkRebootState && (() => {
        const counts = bulkRebootState.items.reduce<Record<string, number>>((acc, item) => {
          acc[item.state] = (acc[item.state] || 0) + 1;
          return acc;
        }, {});
        return (
          <div style={{ width: "100%", padding: 12, borderRadius: 12, background: "#0a1020", border: "1px solid #334155", boxShadow: "0 14px 40px rgba(0,0,0,.35)" }}>
            <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
              <b>Bulk Reboot</b>
              <span style={{ fontSize: 12, opacity: 0.7 }}>{bulkRebootState.state}</span>
              <span style={{ flex: 1 }} />
              {!["done","completed_with_errors","blocked","interrupted","cancelled"].includes(bulkRebootState.state) && <button onClick={async()=>{try{await cancelBulkReboot(bulkRebootState.id);setBulkRebootState(await fetchBulkRebootStatus(bulkRebootState.id));}catch(e){toast.error(String(e));}}}>Cancel remaining</button>}{["done","completed_with_errors","blocked","interrupted","cancelled"].includes(bulkRebootState.state) && <button onClick={() => setBulkRebootState(null)}>×</button>}
            </div>
            <div style={{ fontSize: 11, opacity: 0.58, marginTop: 4 }}>Batch {bulkRebootState.id}</div>
            <div style={{ display: "flex", gap: 10, flexWrap: "wrap", marginTop: 8, fontSize: 12 }}>
              <span>finished {bulkRebootState.items.filter(i=>!["pending","running","sending","verifying"].includes(i.state)).length}/{bulkRebootState.total_items}</span>
              <span>verified {counts.verified || 0}</span>
              <span>already rebooted {counts.already_rebooted || 0}</span>
              <span>unverified {counts.accepted_unverified || 0}</span>
              <span>no recovery {counts.no_recovery || 0}</span>
              <span>skipped {(counts.not_ready||0)+(counts.scope_changed||0)+Object.entries(counts).filter(([state])=>state.startsWith("skipped_")).reduce((sum,[,n])=>sum+n,0)}</span>
              <span>cancelled {counts.cancelled||0}</span>
              <span>failed {counts.failed || 0}</span><span>blocked {(counts.blocked_by_parent || 0)+(counts.blocked_by_ancestor || 0)+(counts.configuration_changed || 0)}</span>
            </div>
          </div>
        );
      })()}

      {createPortal(<>
      {rebootPreflightOpen && (
        <div style={{ position:"fixed", inset:0, zIndex:1395, background:"rgba(0,0,0,.68)", display:"flex", alignItems:"center", justifyContent:"center", padding:16 }} onMouseDown={()=>!rebootPreflightBusy&&setRebootPreflightOpen(false)}>
          <div role="dialog" aria-modal="true" aria-label="Reboot preflight" className="cxRebootWorkspaceDialog" style={{ width:820, maxWidth:"96vw", maxHeight:"90vh", overflow:"auto", background:"#0a1020", border:"1px solid #334155", borderRadius:14, padding:16 }} onMouseDown={e=>e.stopPropagation()}>
            <div style={{fontSize:17,fontWeight:900}}>{t("rebootUx.preflight_title")}</div>
            <div className="cxStateRail" style={{marginTop:10}}>
              <span className="cxStateRailLabel">{t("rebootUx.safety_gates")}</span>
              <StatusPill tone="info">{t("rebootUx.immutable")}</StatusPill>
              <StatusPill tone="ok">{t("rebootUx.reservations")}</StatusPill>
              <StatusPill tone="ok">{t("rebootUx.topology_order")}</StatusPill>
            </div>
            <div style={{display:"flex",gap:10,alignItems:"end",margin:"12px 0"}}>
              <div><div style={{fontSize:12,opacity:.7,marginBottom:4}}>Execution order</div><select className="trustedModalSelect" value={rebootOrderMode} onChange={e=>{const m=e.target.value as RebootOrderMode;void refreshRebootPreflight(m);}}><option value="downstream_upstream">Downstream → Upstream</option><option value="upstream_downstream">Upstream → Downstream</option><option value="manual">Manual order</option></select></div>
              {rebootPreflightData && <div style={{fontSize:12}}>Ready <b>{rebootPreflightData.ready}</b> · Not ready <b>{rebootPreflightData.not_ready}</b></div>}
            </div>
            {!rebootPreflightBusy && rebootPreflightData?.items.length === 0 && <p role="status">No managed devices match this scope. No reboot can be started.</p>}
            {rebootPreflightBusy && <div style={{padding:16,opacity:.7}}>Checking firmware capability, effective credentials and topology…</div>}
            {!rebootPreflightBusy && rebootPreflightData && <div style={{display:"grid",gap:6}}>
              <div style={{display:"grid",gridTemplateColumns:"50px 1.4fr 1fr 1fr 1.2fr 90px",gap:8,fontSize:11,opacity:.6,padding:"0 8px"}}><span>#</span><span>Device</span><span>Firmware</span><span>Method</span><span>Credentials</span><span>Status</span></div>
              {rebootPreflightData.items.map((it,idx)=><div key={it.mac} style={{display:"grid",gridTemplateColumns:"50px 1.4fr 1fr 1fr 1.2fr 90px",gap:8,alignItems:"center",padding:8,border:"1px solid rgba(255,255,255,.08)",borderRadius:8,fontSize:12}}>
                <span>{rebootOrderMode==="manual" ? <><button onClick={()=>movePreflightItem(idx,-1)}>↑</button><button onClick={()=>movePreflightItem(idx,1)}>↓</button></> : it.position}</span>
                <span>{it.name || it.mac}<div style={{opacity:.5,fontSize:10}}>{it.ip || it.mac}</div></span>
                <span>{it.firmware_group_name || "—"}</span><span>{it.method_id || "—"}</span>
                <span>U:{it.credential?.username_source || "missing"} · P:{it.credential?.password_source || "missing"}{it.credential?.password_empty ? " (empty)" : ""}</span>
                <span style={{color:it.ready?"#86efac":"#fca5a5"}}>{it.ready?"READY":"NOT READY"}</span>
                {!it.ready && <div style={{gridColumn:"2 / 7",color:"#fca5a5",fontSize:11}}>{it.reason}</div>}
              </div>)}
            </div>}
            <div style={{display:"flex",justifyContent:"flex-end",gap:8,marginTop:14}}><button disabled={rebootPreflightBusy} onClick={()=>setRebootPreflightOpen(false)}>Cancel</button>{rebootPreflightData?.items.some((x)=>!x.ready && /missing effective (username|password)/i.test(x.reason || "")) ? <button disabled={rebootPreflightBusy} onClick={fixFirstMissingRebootCredential}>Fix missing credentials</button> : null}{rebootPreflightData?.not_ready ? <button disabled={rebootPreflightBusy||!canStartRebootPreflight(rebootPreflightData, true)} onClick={()=>void startFromPreflight(true)}>Start ready devices</button> : null}<button disabled={rebootPreflightBusy||!canStartRebootPreflight(rebootPreflightData, false)} onClick={()=>void startFromPreflight(false)} style={{background:"#7c3aed",color:"white",borderRadius:8,padding:"7px 12px"}}>Start batch</button></div>
          </div>
        </div>
      )}

      {rebootScopeOpen && (
        <div className="cxUxOverlay" style={{ position: "fixed", inset: 0, zIndex: 1385, background: "rgba(0,0,0,0.62)", display: "flex", alignItems: "center", justifyContent: "center", padding: 16 }} onMouseDown={() => setRebootScopeOpen(false)}>
          <div role="dialog" aria-modal="true" aria-label="Reboot scope" className="cxScopeBuilder cxRebootWorkspaceDialog" style={{ width: 760, maxWidth: "96vw", maxHeight: "90vh", overflow: "auto", background: "#0a1020", border: "1px solid #334155", borderRadius: 14, padding: 16 }} onMouseDown={(e) => e.stopPropagation()}>
            <div className="cxModalEyebrow">{t("uxR7.smart_targeting")}</div>
            <div className="cxModalTitle">Smart Reboot Scope</div>
            <div style={{ marginTop: 6, fontSize: 12, opacity: 0.68 }}>Choose the Managed devices first; the existing immutable preflight, reservations and topology planner still control execution.</div>
            <div className="cxScopeModeSwitch" style={{ marginTop: 12, display: "flex", gap: 10, flexWrap: "wrap" }}>
              <label className={rebootScopeAll ? "isActive" : ""} style={{ display: "flex", gap: 7, alignItems: "center" }}><input type="radio" checked={rebootScopeAll} onChange={() => setRebootScopeAll(true)} /> All Managed devices</label>
              <label className={!rebootScopeAll ? "isActive" : ""} style={{ display: "flex", gap: 7, alignItems: "center" }}><input type="radio" checked={!rebootScopeAll} onChange={() => setRebootScopeAll(false)} /> Group-based scope</label>
            </div>
            {!rebootScopeAll && (
              <>
                <div className="cxScopeRule" style={{ marginTop: 10, padding: 9, borderRadius: 9, background: "rgba(59,130,246,.08)", border: "1px solid rgba(59,130,246,.22)", fontSize: 12 }}>
                  <b>Choose one or more groups:</b> A device must belong to EVERY selected group (AND), including groups of the same type. Location membership alone is not enough when Role or Firmware groups are also selected.
                </div>
                <div className="cxScopeGrid" style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit,minmax(160px,1fr))", gap: 10, marginTop: 12 }}>
                  <div className="cxScopeFacet" style={{ padding: 9, border: "1px solid rgba(255,255,255,.08)", borderRadius: 10 }}><div style={{ fontSize: 12, fontWeight: 800, marginBottom: 6 }}>Locations</div><GroupMultiSelect groups={locationGroups as any} value={rebootScopeTarget.location_group_ids || []} onChange={(ids) => setRebootScopeTarget((x) => ({ ...x, location_group_ids: ids }))} /></div>
                  <div className="cxScopeFacet" style={{ padding: 9, border: "1px solid rgba(255,255,255,.08)", borderRadius: 10 }}><div style={{ fontSize: 12, fontWeight: 800, marginBottom: 6 }}>Roles</div><GroupMultiSelect groups={roleGroups as any} value={rebootScopeTarget.role_group_ids || []} onChange={(ids) => setRebootScopeTarget((x) => ({ ...x, role_group_ids: ids }))} /></div>
                  <div className="cxScopeFacet" style={{ padding: 9, border: "1px solid rgba(255,255,255,.08)", borderRadius: 10 }}><div style={{ fontSize: 12, fontWeight: 800, marginBottom: 6 }}>Firmware</div><GroupMultiSelect groups={firmwareGroups as any} value={rebootScopeTarget.firmware_group_ids || []} onChange={(ids) => setRebootScopeTarget((x) => ({ ...x, firmware_group_ids: ids }))} /></div>
                  <div className="cxScopeFacet" style={{ padding: 9, border: "1px solid rgba(255,255,255,.08)", borderRadius: 10 }}><div style={{ fontSize: 12, fontWeight: 800, marginBottom: 6 }}>Tags</div><GroupMultiSelect groups={tagGroups as any} value={rebootScopeTarget.tag_group_ids || []} onChange={(ids) => setRebootScopeTarget((x) => ({ ...x, tag_group_ids: ids }))} /></div>
                </div>
              </>
            )}
            <div style={{ marginTop: 12, display: "flex", gap: 8, alignItems: "center" }}>
              <StatusPill tone="info">Matched: {rebootScopeAll ? items.length : items.filter((d) => deviceMatchesTarget(d, rebootScopeTarget)).length}</StatusPill>
              {!rebootScopeAll && targetEmpty(rebootScopeTarget) && <StatusPill tone="warning">Select at least one group</StatusPill>}
            </div>
            <ScopePreview devices={rebootScopeAll ? items : items.filter(d => deviceMatchesTarget(d, rebootScopeTarget))} />
            <div style={{ marginTop: 14, display: "flex", justifyContent: "flex-end", gap: 8 }}>
              <button onClick={() => setRebootScopeOpen(false)}>Cancel</button>
              <button disabled={loading || !!loadError || !(rebootScopeAll ? items.length : items.filter(d => deviceMatchesTarget(d, rebootScopeTarget)).length)} onClick={() => { setRebootScopeOpen(false); void openRebootBatchPreflight(null, rebootScopeAll ? null : rebootScopeTarget); }} style={{ background: "#7c3aed", color: "white", borderRadius: 8, padding: "7px 12px" }}>Review Preflight</button>
            </div>
          </div>
        </div>
      )}

      {autoRebootOpen && (
        <div style={{ position: "fixed", inset: 0, zIndex: 1390, background: "rgba(0,0,0,0.62)", display: "flex", alignItems: "center", justifyContent: "center", padding: 16 }} onMouseDown={() => !autoRebootBusy && setAutoRebootOpen(false)}>
          <div role="dialog" aria-modal="true" aria-label="Automatic reboot schedules" className="cxRebootWorkspaceDialog" style={{ width: 980, maxWidth: "97vw", maxHeight: "92vh", overflow: "auto", background: "#0a1020", border: "1px solid #273244", borderRadius: 14, padding: 16 }} onMouseDown={(e) => e.stopPropagation()}>
            <div style={{ display: "flex", justifyContent: "space-between", gap: 12, alignItems: "center", flexWrap: "wrap" }}>
              <div><div style={{ fontSize: 18, fontWeight: 900 }}>Automatic Reboot Schedules</div><div style={{ fontSize: 12, opacity: .65, marginTop: 3 }}>Choose at least one group per schedule. One location, firmware, role or tag is enough; additional groups must all match. Existing all-device schedules require a group selection before saving.</div></div>
              <button type="button" disabled={autoRebootBusy} onClick={() => setAutoRebootCfg((cfg) => ({ ...cfg, version: 2, schedules: [...(cfg.schedules || []), makeAutoSchedule()] }))} style={{ background: "#1d4ed8", color: "white", borderRadius: 8, padding: "7px 11px" }}>+ Add schedule</button>
            </div>
            <div className="cxStateRail" style={{ margin: "12px 0" }}>
              <StatusPill tone="info">{(autoRebootCfg.schedules || []).length} schedules</StatusPill>
              <StatusPill tone="ok">{t("rebootUx.preflight_execution")}</StatusPill>
              <StatusPill tone="ok">{t("rebootUx.reservations")}</StatusPill>
              <StatusPill tone="ok">{t("rebootUx.no_guessed_credentials")}</StatusPill>
            </div>
            {(autoRebootCfg.schedules || []).length === 0 && <div style={{ padding: 20, textAlign: "center", opacity: .65, border: "1px dashed rgba(255,255,255,.15)", borderRadius: 10 }}>No schedules. Add one for Clients, Transmitters, a Location, or any group combination.</div>}
            <div style={{ display: "grid", gap: 12 }}>
              {(autoRebootCfg.schedules || []).map((schedule) => {
                const target = schedule.target || {};
                const scoped = items.filter((d) => deviceMatchesTarget(d, target));
                const manual = schedule.order_mode === "manual" ? mergeAutoManualOrder(schedule.manual_order, target) : [];
                return <div key={schedule.id} className={`cxScheduleCard ${schedule.enabled ? "isEnabled" : ""}`} style={{ border: "1px solid rgba(255,255,255,.10)", borderRadius: 12, padding: 12, background: "rgba(255,255,255,.025)" }}>
                  <div style={{ display: "flex", gap: 9, alignItems: "center", flexWrap: "wrap" }}>
                    <input type="checkbox" checked={!!schedule.enabled} onChange={(e) => updateAutoSchedule(schedule.id, { enabled: e.target.checked })} />
                    <input className="trustedModalField" style={{ flex: "1 1 220px" }} value={schedule.name} onChange={(e) => updateAutoSchedule(schedule.id, { name: e.target.value })} placeholder="Schedule name" />
                    <StatusPill tone={schedule.enabled ? "ok" : "muted"}>{schedule.enabled ? "ENABLED" : "DISABLED"}</StatusPill>
                    <StatusPill tone="info">{scoped.length} devices</StatusPill>
                    <button type="button" disabled={autoRebootBusy} onClick={() => setAutoRebootCfg((cfg) => ({ ...cfg, schedules: (cfg.schedules || []).filter((x) => x.id !== schedule.id) }))} style={{ color: "#fecaca" }}>Remove</button>
                  </div>
                  <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit,minmax(170px,1fr))", gap: 9, marginTop: 10 }}>
                    <div><div style={{ fontSize: 11, opacity: .65, marginBottom: 4 }}>Cadence</div><select className="trustedModalSelect" value={schedule.cadence} onChange={(e) => updateAutoSchedule(schedule.id, { cadence: e.target.value as AutoRebootSchedule["cadence"] })}><option value="daily">Daily</option><option value="weekly">Weekly</option></select></div>
                    <div><div style={{ fontSize: 11, opacity: .65, marginBottom: 4 }}>Time</div><input className="trustedModalField" type="time" value={schedule.time} onChange={(e) => updateAutoSchedule(schedule.id, { time: e.target.value })} /></div>
                    {schedule.cadence === "weekly" && <div><div style={{ fontSize: 11, opacity: .65, marginBottom: 4 }}>Weekday</div><select className="trustedModalSelect" value={Number(schedule.weekday ?? 0)} onChange={(e) => updateAutoSchedule(schedule.id, { weekday: Number(e.target.value) })}>{["Sunday","Monday","Tuesday","Wednesday","Thursday","Friday","Saturday"].map((d,i)=><option key={d} value={i}>{d}</option>)}</select></div>}
                    <div><div style={{ fontSize: 11, opacity: .65, marginBottom: 4 }}>Execution order</div><select className="trustedModalSelect" value={schedule.order_mode} onChange={(e) => { const mode=e.target.value as RebootOrderMode; updateAutoSchedule(schedule.id, { order_mode: mode, manual_order: mode === "manual" ? mergeAutoManualOrder(schedule.manual_order, target) : schedule.manual_order }); }}><option value="downstream_upstream">Downstream → Upstream</option><option value="upstream_downstream">Upstream → Downstream</option><option value="manual">Manual order</option></select></div>
                  </div>
                  <div className="cxScheduleSummary">
                    <span><b>{schedule.cadence === "weekly" ? "Weekly" : "Daily"}</b> · {schedule.time || "--:--"} · Africa/Cairo</span>
                    <span>{schedule.scope_mode === "groups" && targetEmpty(target) ? "Select at least one group" : targetEmpty(target) ? "All Managed devices" : `${(target.location_group_ids || []).length} location · ${(target.role_group_ids || []).length} role · ${(target.firmware_group_ids || []).length} firmware · ${(target.tag_group_ids || []).length} tag`}</span>
                  </div>
                  <div className="cxScheduleSectionTitle" style={{ marginTop: 10, fontSize: 12, fontWeight: 800 }}>Target groups <span style={{ opacity: .55, fontWeight: 500 }}>(all selected groups required)</span></div>
                  <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit,minmax(150px,1fr))", gap: 8, marginTop: 7 }}>
                    <div style={{ padding: 8, borderRadius: 8, border: "1px solid rgba(255,255,255,.07)" }}><div style={{ fontSize: 11, opacity: .65, marginBottom: 5 }}>Locations</div><GroupMultiSelect groups={locationGroups as any} value={target.location_group_ids || []} onChange={(ids) => updateAutoScheduleTarget(schedule.id, { location_group_ids: ids })} /></div>
                    <div style={{ padding: 8, borderRadius: 8, border: "1px solid rgba(255,255,255,.07)" }}><div style={{ fontSize: 11, opacity: .65, marginBottom: 5 }}>Roles</div><GroupMultiSelect groups={roleGroups as any} value={target.role_group_ids || []} onChange={(ids) => updateAutoScheduleTarget(schedule.id, { role_group_ids: ids })} /></div>
                    <div style={{ padding: 8, borderRadius: 8, border: "1px solid rgba(255,255,255,.07)" }}><div style={{ fontSize: 11, opacity: .65, marginBottom: 5 }}>Firmware</div><GroupMultiSelect groups={firmwareGroups as any} value={target.firmware_group_ids || []} onChange={(ids) => updateAutoScheduleTarget(schedule.id, { firmware_group_ids: ids })} /></div>
                    <div style={{ padding: 8, borderRadius: 8, border: "1px solid rgba(255,255,255,.07)" }}><div style={{ fontSize: 11, opacity: .65, marginBottom: 5 }}>Tags</div><GroupMultiSelect groups={tagGroups as any} value={target.tag_group_ids || []} onChange={(ids) => updateAutoScheduleTarget(schedule.id, { tag_group_ids: ids })} /></div>
                  </div>

                  <div style={{ marginTop: 7, padding: 7, borderRadius: 8, background: "rgba(59,130,246,.06)", fontSize: 11, opacity: .82 }}>Matching rule: AND across EVERY selected group, including the same type. Membership is resolved at the start and checked again before each command. Devices leaving this scope are skipped. Selecting groups requires at least one group. If no device belongs to every chosen group, no device is targeted.</div>
                  <ScopePreview devices={scoped} />
                  {schedule.order_mode === "manual" && <div style={{ marginTop: 10, border: "1px solid rgba(255,255,255,.08)", borderRadius: 9, padding: 8, maxHeight: 190, overflow: "auto" }}>
                    <div style={{ fontSize: 11, fontWeight: 800, marginBottom: 5 }}>Manual order for current scope</div>
                    {manual.map((mac, idx) => { const d=items.find((x)=>normalizeMac(String(x.mac||""))===normalizeMac(mac)); return <div key={mac} style={{ display: "grid", gridTemplateColumns: "62px 1fr", gap: 7, padding: "4px 2px", borderBottom: "1px solid rgba(255,255,255,.04)" }}><span><button type="button" disabled={idx===0} onClick={()=>moveAutoManualItem(schedule.id,idx,-1)}>↑</button><button type="button" disabled={idx===manual.length-1} onClick={()=>moveAutoManualItem(schedule.id,idx,1)}>↓</button></span><span style={{ fontSize: 11 }}>{d?.displayName || mac}<span style={{ opacity: .45, marginLeft: 7 }}>{mac}</span></span></div>; })}
                  </div>}
                  <div style={{ marginTop: 8, fontSize: 11, opacity: .65 }}>Timezone: Africa/Cairo (fixed for all schedules) · Last: {schedule.last_result || "never run"}{schedule.last_failure_reason ? ` · ${schedule.last_failure_reason}` : ""}{schedule.last_batch_id ? ` · batch ${schedule.last_batch_id}` : ""}</div>
                </div>;
              })}
            </div>
            <div style={{ marginTop: 12, fontSize: 11, opacity: .66 }}>Each occurrence resolves current group membership, runs the existing preflight, reserves the whole ready plan, applies topology ordering, and never guesses missing capability or credentials.</div>
            <ScopePreview devices={rebootScopeAll ? items : items.filter(d => deviceMatchesTarget(d, rebootScopeTarget))} />
            <div style={{ marginTop: 14, display: "flex", justifyContent: "flex-end", gap: 8 }}><button disabled={autoRebootBusy} onClick={() => setAutoRebootOpen(false)}>Cancel</button><button disabled={autoRebootBusy} onClick={saveAutoRebootSettingsUi} style={{ background: "#2563eb", color: "white", borderRadius: 8, padding: "7px 12px" }}>{autoRebootBusy ? "Saving…" : "Save schedules"}</button></div>
          </div>
        </div>
      )}

      </>, document.body)}
    <ManagementAccessModal open={!!managementAccessTarget} device={managementAccessTarget ? {mac: String(managementAccessTarget.mac || ""), name: managementAccessTarget.displayName, ip: managementAccessTarget.ip} : null}
      onClose={() => {setManagementAccessTarget(null); setManagementAccessResumePreflight(false);}}
      onSaved={async () => {if (managementAccessResumePreflight) {const manualOrder = rebootOrderMode === "manual" ? rebootPreflightData?.items.map(x => x.mac) : undefined; setRebootPreflightOpen(true); await refreshRebootPreflight(rebootOrderMode, manualOrder);}}}/>
  </section>;
}
function ScopePreview({devices}: {devices: UiDevice[]}) {
  return <details className="cxRebootScopePreview"><summary>{devices.length} matching managed devices — review names and IPs</summary>
    {devices.length ? <ul>{devices.map(d => <li key={d.mac}>{d.displayName || d.mac} · {d.ip || "No IP"} · {d.mac}</li>)}</ul> : <p role="status">No device belongs to every selected group. Choose one group to start, then add only the groups shared by your intended devices.</p>}
  </details>;
}
