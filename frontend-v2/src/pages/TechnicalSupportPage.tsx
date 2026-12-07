import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Link, useSearchParams } from "react-router-dom";
import { Badge, Button, Input, Modal, useToast } from "../components/ui";
import { canAdmin, canOperate, useAppRole } from "../auth/navigation";
import { createSupportRequestKey, fetchSupportEvidence, fetchSupportOverview, fetchSupportJob, reviewSupportCase, startSupportJob, manualMACOperation, replacementMACPreview, supportOperationReady, supportVerificationPlan, supportDeviceURL, supportBackupURL } from "../api/maintenance";
import type { SupportOperationID, SupportCase, SupportJob, SupportObservation, SupportOverview } from "../api/maintenance";
import { ManagementAccessModal } from "../components/ManagementAccessModal";
import "./technical-support.css";

const activeJob = (job: SupportJob) => ["queued", "running", "writing"].includes(job.state);
const timeText = (value: string) => value ? new Date(value).toLocaleString() : "—";
const stateText = (value: string) => value.replaceAll("_", " ");
function JobBadge({ state }: { state: string }) {
  return <Badge dot tone={state === "succeeded" ? "success" : state === "failed" || state === "unknown_result" ? "danger" : state === "configured_pending_reboot" || state === "permanent_saved_pending_reboot" || state === "reboot_requested" || state === "reset_reboot_requested" || state === "permanent_saved_pending_reset" || state === "permanent_saved_pending_configuration" || state === "interrupted" ? "warning" : "info"}>{stateText(state)}</Badge>;
}

export function TechnicalSupportPage() {
  const role = useAppRole(); const toast = useToast();
  const [searchParams] = useSearchParams();
  const [data, setData] = useState<SupportOverview | null>(null);
  const [error, setError] = useState(""); const [mutationError, setMutationError] = useState(""); const [loading, setLoading] = useState(true);
  const [tab, setTab] = useState(searchParams.get("tab") === "cases" ? "cases" : "devices"); const [query, setQuery] = useState(""); const [location, setLocation] = useState("");
  const [selectedMAC, setSelectedMAC] = useState(""); const [detailJob, setDetailJob] = useState<SupportJob | null>(null);
  const [selectedCase, setSelectedCase] = useState<SupportCase | null>(null); const [evidence, setEvidence] = useState<SupportObservation[]>([]); const [evidenceError, setEvidenceError] = useState("");
  const [serviceMode, setServiceMode] = useState<"repair" | "replacement">("repair"); const [manualMAC, setManualMAC] = useState(""); const [confirmReset, setConfirmReset] = useState(false);
  const [confirm, setConfirm] = useState(false); const [writeOperation, setWriteOperation] = useState<SupportOperationID>("configure_bridge_mac"); const [caseID, setCaseID] = useState(""); const [accessOpen, setAccessOpen] = useState(false); const [busy, setBusy] = useState(false);
  const mutationLock = useRef(false); const mounted = useRef(true); const pendingRequest = useRef<{ signature: string; key: string } | null>(null);
  const requestRef = useRef<AbortController | null>(null);
  const jobRequestRef = useRef<AbortController | null>(null);
  const [jobError, setJobError] = useState("");
  const trackedJob = useRef<string | null>(null);
  const pollingActive = useRef(false);
  const lastRefresh = useRef(0);
  const refresh = useCallback(async () => {
    if (requestRef.current) return;
    const controller = new AbortController(); requestRef.current = controller;
    try { const result = await fetchSupportOverview(controller.signal); if (mounted.current) {
      setData(result); setError("");
      pollingActive.current = result.jobs.some(activeJob);
      lastRefresh.current = Date.now();
      const completed = result.jobs.find(j => j.id === trackedJob.current && !activeJob(j));
      if (completed) {
        trackedJob.current = null;
        if (["failed", "unknown_result", "interrupted"].includes(completed.state)) toast.error(completed.detail);
        else toast.success(completed.detail);
      }
    } }
    catch (e) { if (mounted.current && !controller.signal.aborted) setError(e instanceof Error ? e.message : "Support data unavailable"); }
    finally { if (mounted.current) setLoading(false); requestRef.current = null; }
  }, [toast]);
  const pollJob = useCallback(async () => {
    const id = trackedJob.current;
    if (!id || jobRequestRef.current) return;
    const controller = new AbortController(); jobRequestRef.current = controller;
    try {
      const job = await fetchSupportJob(id, controller.signal);
      if (!mounted.current) return;
      setJobError("");
      setData(previous => previous ? { ...previous, jobs: [job, ...previous.jobs.filter(existing => existing.id !== job.id)].sort((a, b) => b.created_at.localeCompare(a.created_at)).slice(0, 200) } : previous);
      if (trackedJob.current === id && !activeJob(job)) {
        trackedJob.current = null;
        if (["failed", "unknown_result", "interrupted"].includes(job.state)) toast.error(job.detail);
        else toast.success(job.detail);
      }
    } catch (e) { if (mounted.current && !controller.signal.aborted) setJobError(e instanceof Error ? e.message : "Job status unavailable"); }
    finally { jobRequestRef.current = null; }
  }, [toast]);
  useEffect(() => { const timer = window.setInterval(() => { if (!document.hidden) void pollJob(); }, 2000); return () => { window.clearInterval(timer); jobRequestRef.current?.abort(); }; }, [pollJob]);
  useEffect(() => { mounted.current = true; void refresh(); const timer = window.setInterval(() => { if (!document.hidden && (pollingActive.current || trackedJob.current || Date.now() - lastRefresh.current >= 10000)) void refresh(); }, 2000); return () => { mounted.current = false; window.clearInterval(timer); requestRef.current?.abort(); }; }, [refresh]);
  useEffect(() => { if (!selectedCase) return; const controller = new AbortController(); setEvidence([]); setEvidenceError(""); void fetchSupportEvidence(selectedCase.mac, controller.signal).then(x => setEvidence(x.observations)).catch(e => { if (!controller.signal.aborted) setEvidenceError(e instanceof Error ? e.message : "Evidence unavailable"); }); return () => controller.abort(); }, [selectedCase]);

  useEffect(() => { setAccessOpen(false); setManualMAC(""); setConfirmReset(false); }, [selectedMAC]);

  const targets = data?.targets ?? []; const jobs = data?.jobs ?? []; const cases = data?.cases ?? [];
  const selected = targets.find(t => t.mac === selectedMAC);
  const { job: latestProbe, probe, fresh: verificationFresh } = supportVerificationPlan(selected, jobs, Date.now(), data?.actor);
  const sessionFresh = verificationFresh && (latestProbe?.operation === "connect" || !caseID || probe?.case_id === caseID);
  const manualSession = latestProbe?.operation === "connect";

  const deviceBusy = !!selected && jobs.some(j => j.mac === selected.mac && activeJob(j));
  const selectedJob = jobs.find(j => j.mac === selectedMAC && j.actor === data?.actor);
  const running = jobs.filter(activeJob).length;
  const matches = (values: string[]) => values.join(" ").toLowerCase().includes(query.toLowerCase());
  const filteredTargets = targets.filter(t => (!location || t.location === location) && matches([t.name, t.mac, t.ip, t.location, t.firmware]));
  const filteredCases = cases.filter(c => matches([c.name, c.mac, c.ip, c.observed_mac, c.kind, c.state]));
  const filteredJobs = jobs.filter(j => matches([j.name, j.mac, j.ip, j.operation, j.state]));

  function openDevice(ip: string) {
    const url = supportDeviceURL(ip);
    if (url) window.open(url, "_blank", "noopener,noreferrer");
  }

  async function start(operation: SupportOperationID | "verify") {
    if (!selected || mutationLock.current) return;
    mutationLock.current = true; setBusy(true);
    try {
    const requested = manualMACOperation(operation) ? replacementMACPreview(operation, manualMAC)[0] : undefined;
    if (manualMACOperation(operation) && !requested) throw new Error("Enter a valid unicast MAC; zero, multicast and invalid derived ranges are rejected.");
    if (operation === "replace_g500_base_mac" && !confirmReset) throw new Error("Confirm the G500 factory reset before execution.");
    const signature = `${requested ?? ""}:${operation === "replace_g500_base_mac" && confirmReset}:${selected.mac}:${operation}:${selected.hash}:${operation === "connect" || operation === "verify" ? "" : latestProbe?.id ?? ""}`;
    if (pendingRequest.current?.signature !== signature) pendingRequest.current = { signature, key: createSupportRequestKey() };
    const result = await startSupportJob({ mac: selected.mac, operation, expected_hash: selected.hash, request_key: pendingRequest.current.key, confirm_mac: selected.mac, requested_mac: requested, confirm_factory_reset: operation === "replace_g500_base_mac" ? confirmReset : undefined, verification_job_id: operation === "connect" || operation === "verify" ? undefined : latestProbe?.id, case_id: operation === "verify" ? caseID : undefined }); trackedJob.current = result.job_id; pendingRequest.current = null; setConfirm(false); setJobError(""); setMutationError(""); void pollJob(); void refresh(); }
    catch (e) { const message = e instanceof Error ? e.message : "Unable to start maintenance"; setMutationError(message); toast.error(message); void refresh(); }
    finally { mutationLock.current = false; if (mounted.current) setBusy(false); }
  }
  async function review(c: SupportCase) {
    if (mutationLock.current) return; mutationLock.current = true; setBusy(true);
    try { await reviewSupportCase(c.id); toast.success("Case marked reviewed; evidence remains in history."); void refresh(); } catch (e) { toast.error(e instanceof Error ? e.message : "Review failed"); } finally { mutationLock.current = false; if (mounted.current) setBusy(false); }
  }

  return <main className="supportPage" dir="ltr">
    <section className="supportHero">
      <div><div className="supportEyebrow">MANAGE NETWORK / REV15</div><h1>Technical Support</h1><p>Device maintenance, registered service operations and a shared history of results.</p></div>
      <Button onClick={() => void refresh()} loading={loading}>Refresh</Button>
    </section>
    {error && <div className="supportError" role="alert"><strong>Refresh failed.</strong> {error} {data && "Last successful results remain visible."}<Button size="sm" onClick={() => void refresh()}>Retry</Button></div>}
    <div className="supportStats">
      <div><span>Active cases</span><strong>{data?.active_cases ?? "—"}</strong><small>Identity and duplicate candidates</small></div>
      <div><span>Running jobs</span><strong>{data ? running : "—"}</strong><small>Reserved against overlapping actions</small></div>
      <div><span>Recent saved configurations</span><strong>{data ? jobs.filter(j => j.state === "configured_pending_reboot" || j.state === "permanent_saved_pending_reboot").length : "—"}</strong><small>Reboot verification remains required</small></div>
      <div><span>Managed devices</span><strong>{data ? targets.length : "—"}</strong><small>Support readiness per device</small></div>
    </div>
    {!!data?.capture_dropped && <div className="supportNotice" role="status">Capture queue dropped {data.capture_dropped} observations this session. Evidence may be incomplete.</div>}
    <div className="supportNotice">Connect SSH tests login and command execution only. You confirm the selected device, then choose a registered operation for the selected device. MAC repairs use its displayed saved Managed MAC. Repair requirements are checked when the selected operation runs. No reboot or reset is sent automatically.</div>
    <nav className="supportTabs" aria-label="Support views">{[["devices", "Devices"], ["cases", "Cases"], ["history", "History"], ["profiles", "Operations"]].map(([id, label]) => <Button key={id} variant={tab === id ? "primary" : "ghost"} aria-pressed={tab === id} onClick={() => setTab(id)}>{label}</Button>)}</nav>
    {tab !== "profiles" && <div className="supportFilters"><Input aria-label="Search support records" value={query} onChange={e => setQuery(e.target.value)} placeholder="Search name, IP, MAC or status…" />{tab === "devices" && <select aria-label="Filter by location" value={location} onChange={e => setLocation(e.target.value)}><option value="">All locations</option>{[...new Set(targets.map(t => t.location).filter(Boolean))].sort().map(l => <option key={l}>{l}</option>)}</select>}<span>Latest {tab === "history" ? "200 jobs" : tab === "cases" ? "250 cases" : "device readiness"}</span></div>}
    {loading && !data ? <div className="supportEmpty" role="status">Loading maintenance data…</div> : <>
      {tab === "devices" && <div className="supportTable"><table><thead><tr><th>Device</th><th>Location / Firmware</th><th>Downstream impact</th><th>Readiness</th><th>Actions</th></tr></thead><tbody>{filteredTargets.map(t => <tr key={t.mac}><td><strong>{t.name || "Unnamed device"}</strong><span>{t.ip}</span><code>{t.mac}</code></td><td><strong>{t.location || "—"}</strong><span>{t.firmware || "No control profile"}</span></td><td>{t.topology_known ? <><strong>{t.descendants} devices</strong><span>From the device dependency graph</span></> : <Badge tone="warning">Topology unknown</Badge>}</td><td><Badge tone={t.available ? "success" : "neutral"}>{t.available ? "Credentials ready" : "Setup required"}</Badge><small>{t.reason}</small></td><td><Button size="sm" disabled={!supportDeviceURL(t.ip)} onClick={() => openDevice(t.ip)}>Open</Button><Button size="sm" onClick={() => { setSelectedMAC(t.mac); setCaseID(""); setServiceMode("repair"); setConfirm(false); }}>Maintenance</Button></td></tr>)}</tbody></table>{!filteredTargets.length && <div className="supportEmpty">{targets.length ? "No devices match your filters." : "No Managed devices available."}</div>}</div>}
      {tab === "cases" && <div className="supportTable"><table><thead><tr><th>Device</th><th>Finding</th><th>State</th><th>Last evidence</th><th>Actions</th></tr></thead><tbody>{filteredCases.map(c => <tr key={c.id}><td><strong>{c.name || c.mac}</strong><span>{c.ip}</span><code>{c.mac}</code></td><td><strong>{stateText(c.kind)}</strong><span>{c.observed_mac}</span></td><td><Badge tone={c.state === "active" ? "warning" : "neutral"}>{c.state === "active" ? "Active evidence" : "Evidence aged out"}</Badge>{c.reviewed && <Badge>Reviewed</Badge>}</td><td>{timeText(c.last_seen)}</td><td><Button size="sm" disabled={!supportDeviceURL(c.ip)} onClick={() => openDevice(c.ip)}>Open</Button><Button size="sm" disabled={!targets.some(t => t.mac === c.mac)} onClick={() => { setSelectedMAC(c.mac); setServiceMode(c.kind.startsWith("duplicate_") ? "replacement" : "repair"); setCaseID(c.kind === "identity_candidate" ? c.id : ""); setConfirm(false); }}>Maintenance</Button><Button size="sm" onClick={() => setSelectedCase(c)}>Evidence</Button>{canOperate(role) && !c.reviewed && <Button size="sm" loading={busy} onClick={() => void review(c)}>Mark reviewed</Button>}</td></tr>)}</tbody></table>{!filteredCases.length && <div className="supportEmpty">No cases in this view. Capture and Silent Scan feed evidence automatically; an empty view does not prove the network has no faults.</div>}</div>}
      {tab === "history" && <div className="supportTable"><table><thead><tr><th>Device</th><th>Operation</th><th>Result</th><th>Started</th><th>Actions</th></tr></thead><tbody>{filteredJobs.map(j => <tr key={j.id}><td><strong>{j.name || j.mac}</strong><span>{j.ip}</span><code>{j.mac}</code></td><td>{data?.operations?.find(op => op.id === j.operation)?.name || stateText(j.operation)}{j.evidence.requested_mac && <span>Requested: {j.evidence.requested_mac}</span>}<span>By {j.actor}</span></td><td><JobBadge state={j.state} /></td><td>{timeText(j.created_at)}</td><td><Button size="sm" onClick={() => setDetailJob(j)}>Details</Button></td></tr>)}</tbody></table>{!filteredJobs.length && <div className="supportEmpty">No maintenance jobs yet. Start a diagnostic from Devices.</div>}</div>}
      {tab === "profiles" && <div className="supportProfiles">{data?.operations?.map(op => <article key={op.id}><Badge tone="info">{op.family}</Badge><h2>{op.name}</h2><p>{op.description}</p><small>{op.requires_session ? "Requires a fresh SSH connection" : "No previous connection session required"} · {op.changes_device ? "Changes device state" : "Read-only"}</small><p>Choose a device from Devices to run this operation.</p></article>)}</div>}
    </>}
    <footer className="supportFooter">Evidence: 7 days, up to 5,000 distinct observations. Case and job history remain stored after evidence expires or a device is removed. Restoring an older backup restores its older history.</footer>
    {selected && !accessOpen && createPortal(<Modal open title={confirm ? (data?.operations?.find(op => op.id === writeOperation)?.name || "Confirm operation") : `Inspect · ${selected.name || selected.mac}`} size="lg" onClose={() => { if (busy) return; if (confirm) setConfirm(false); else setSelectedMAC(""); }} dismissible={!busy} footer={<><Button onClick={() => { if (confirm) setConfirm(false); else setSelectedMAC(""); }} disabled={busy}>{confirm ? "Back" : "Close"}</Button>{confirm ? <Button variant="primary" loading={busy} disabled={!selected.available || deviceBusy || !sessionFresh || (manualMACOperation(writeOperation) && (!manualSession || !replacementMACPreview(writeOperation, manualMAC).length)) || (writeOperation === "replace_g500_base_mac" && !confirmReset)} onClick={() => void start(writeOperation)}>{data?.operations?.find(op => op.id === writeOperation)?.name || "Run operation"}</Button> : canAdmin(role) && <Button variant="primary" loading={busy} disabled={!selected.available || deviceBusy} onClick={() => void start("connect")}>Connect SSH</Button>}</>}>
      <div className="supportIdentity"><strong>{selected.ip}</strong><code>{selected.mac}</code><span>{selected.location || "No location"} · {selected.firmware || "No firmware control"}</span></div>
      {busy && <div className="supportNotice" role="status">Sending the maintenance request… The request has a 20-second response limit; the operation runs separately after it is accepted.</div>}
      {(mutationError || error || jobError) && <div className="supportError" role="alert"><p>{mutationError || jobError || error}</p><p>The last displayed job state may be stale. Refresh retrieves the server result without restarting the operation.</p><Button size="sm" onClick={() => { void pollJob(); void refresh(); }}>Refresh status</Button></div>}
      {confirm ? <><p>Selected device: <strong>{selected.name || selected.mac}</strong> · <strong>{selected.ip}</strong>. Managed record: <code>{selected.mac}</code>.</p>
        {manualMACOperation(writeOperation) && <div className="supportNotice"><strong>Manual replacement · user-selected address</strong><p>MAC to write: <code>{replacementMACPreview(writeOperation, manualMAC)[0] || "Invalid MAC"}</code></p><dl className="supportFacts">{replacementMACPreview(writeOperation, manualMAC).map((address, i) => <div key={address}><dt>{writeOperation === "replace_g500_base_mac" ? ["Base / LAN", "WAN", "Wi-Fi 1", "Wi-Fi 2", "br-lan"][i] : i === 0 ? "LAN / base" : "WAN"}</dt><dd>{address}</dd></div>)}</dl><p>This replaces the entered device address; the Managed record, groups, topology and historical identity are not automatically moved. Known conflicts are checked on the server; unseen network addresses cannot be ruled out.</p></div>}
        {writeOperation === "reboot" ? <p>Send the registered SSH reboot command for this device. Connectivity may be interrupted for this device and its downstream devices. Command acceptance will be recorded separately from a verified restart; no automatic retry is sent.</p> : writeOperation === "replace_g500_base_mac" ? <><p><strong>G500 permanent Base MAC replacement erases all settings and schedules a reboot.</strong> The live board must be mercury,mc-g500 and the Config partition layout must match. Core-X saves the complete 512 KiB Config backup on the server, changes only the six bytes at 0x40004, and independently verifies the complete read-back before sending factory reset.</p><p>After reset the management IP, credentials and SSH host key may change. Reconnect using reset settings and explicitly verify the new key. The reset and reboot are not automatically retried.</p><label className="supportResetConsent"><input type="checkbox" checked={confirmReset} onChange={e => setConfirmReset(e.target.checked)} disabled={busy} />I understand that all device settings will be erased and the device will reboot.</label></> : writeOperation === "configure_factory_mac" || writeOperation === "replace_factory_mac" ? <><p>{writeOperation === "replace_factory_mac" ? "Explicitly replace existing LAN/WAN factory cells with the entered base MAC and base + 1. This is separate from blank-cell repair." : `Repair blank factory MAC cells using saved Managed MAC ${selected.mac}.`} The live LAN/WAN mapping and NAND layout must match the supported factory profile. This operation is not the G500 Config profile.</p><p>Core-X saves a complete factory backup on the server and compares the complete image afterward. Other factory and calibration bytes are preserved. If required, it loads the installed matching mtd-rw module, temporarily enabling protected MTD partitions, and restores protection if it loaded the module. Existing LAN overrides are aligned during manual replacement. Use Reboot device afterward; no factory reset is sent.</p></> : <p>Save {manualMACOperation(writeOperation) ? "the entered MAC" : `saved Managed MAC ${selected.mac}`} on br-lan in OpenWrt configuration. It survives normal reboots and is removed when factory reset clears network configuration. This changes the LAN bridge only, not the Base MAC or every radio/interface. No flash write, network reload or reboot is sent; use Reboot device afterward.</p>}
        <p>A current SSH connection session is required. You confirm the selected device. Changed saved settings or the SSH key stop the operation. Registered repair operations also check their required live configuration.</p></> : <>
        <p>{selected.reason}</p>
        {selectedJob && <div className="supportNotice" role={selectedJob.state === "failed" || selectedJob.state === "unknown_result" ? "alert" : "status"} aria-live="polite"><JobBadge state={selectedJob.state} /><p>{selectedJob.detail || "Queued; waiting for the maintenance worker."}</p>{activeJob(selectedJob) && <small>Updates every 2 seconds. Connect SSH has a 20-second network deadline; connection and handshake each have an 8-second limit. Job status is fetched independently of the inventory overview.</small>}<Button size="sm" onClick={() => setDetailJob(selectedJob)}>Details</Button></div>}
        {probe && !manualSession ? <><dl className="supportFacts">{[["Board", probe.board], ["Release / target", `${probe.version} / ${probe.target}`], ["UCI bridge", probe.bridge_section || "No unique bridge"], ["Configured MAC", probe.configured_mac || "Not set"], ["Runtime br-lan MAC", probe.runtime_mac || "Unavailable"], ["Verified IPs", probe.ips?.join(", ") || "—"], ["Wi-Fi identity MACs", probe.wifi_macs?.join(", ") || "Verify again to record Wi-Fi identity"], ["Interface MACs", probe.interface_macs?.join(", ") || "—"], ["Factory base / WAN", `${probe.factory_base_mac || "—"} / ${probe.factory_wan_mac || "—"}`], ["Verification time", timeText(latestProbe?.completed_at || "")]].map(([k, v]) => <div key={k}><dt>{k}</dt><dd>{v}</dd></div>)}</dl><p>{probe.reason}</p><p>{probe.permanent_reason}</p><Badge tone={sessionFresh ? "success" : "warning"}>{sessionFresh ? "Wi-Fi verification session ready · 5 minutes" : "Verify again before an operation"}</Badge></> : <div className="supportEmpty">Connect SSH logs in and tests a simple command. Device identity confirmation is left to you; no Wi-Fi or factory verification is required to connect.</div>}
        {manualSession && sessionFresh && <div className="supportNotice" role="status"><strong>SSH connected</strong><p>Saved MAC to apply: <code>{selected.mac}</code> · Device IP: <strong>{selected.ip}</strong></p><p>You confirm this is the intended device. Choose the requested operation. The connection session lasts five minutes.</p></div>}
        <div className="supportModeChoice" role="group" aria-label="Maintenance purpose"><Button variant={serviceMode === "repair" ? "primary" : "secondary"} disabled={busy} onClick={() => setServiceMode("repair")}>Changing-MAC repair / services</Button><Button variant={serviceMode === "replacement" ? "primary" : "secondary"} disabled={busy} onClick={() => setServiceMode("replacement")}>Duplicate MAC / manual replacement</Button></div>
        {serviceMode === "replacement" && <section className="supportManualMAC"><h3>Enter the replacement MAC</h3><p>Choose this path for a duplicate MAC case. G500 belongs here; it is not a changing-MAC repair profile. You select the endpoint and the address to write.</p><Input label="New MAC to write" placeholder="50:46:ae:12:34:56" value={manualMAC} onChange={e => setManualMAC(e.target.value)} disabled={busy || deviceBusy} maxLength={32} spellCheck={false} autoComplete="off" error={manualMAC && !replacementMACPreview("replace_bridge_mac", manualMAC).length ? "Enter six hexadecimal bytes; use a nonzero unicast address." : undefined} hint="This value is independent of the saved Managed MAC. For G500 permanent replacement it is the Base MAC." /><p>A fresh Connect SSH session is required. The G500 permanent action includes factory reset; the other actions use a separate reboot.</p></section>}
        <section className="supportOperations" aria-label="Registered device maintenance operations">{data?.operations?.filter(op => op.id !== "connect" && manualMACOperation(op.id) === (serviceMode === "replacement")).map(op => <article key={op.id}><Badge tone="info">{op.family}</Badge><h3>{op.name}</h3><p>{op.description}</p><Button variant={op.id === "reboot" || op.id === "replace_g500_base_mac" ? "danger" : "primary"} disabled={!supportOperationReady(op, selected.available, busy || deviceBusy, sessionFresh, canAdmin(role)) || (manualMACOperation(op.id) && (!manualSession || !replacementMACPreview(op.id, manualMAC).length))} onClick={() => { if (op.changes_device) { setWriteOperation(op.id); setConfirmReset(false); setConfirm(true); } else void start(op.id); }}>{op.name}</Button>{op.requires_session && !sessionFresh && <small>Connect SSH first</small>}</article>)}</section>
        <div className="supportLinks"><Button disabled={!supportDeviceURL(selected.ip)} onClick={() => openDevice(selected.ip)}>Open device</Button>{canAdmin(role) && <Button disabled={busy || deviceBusy} onClick={() => setAccessOpen(true)}>Management Access</Button>}</div>
        {!canAdmin(role) && <p>Administrator access is required to start SSH diagnostics or save bridge configuration.</p>}
        <div className="supportLinks"><Link to="/trusted">Manage Network</Link><Link to="/topology">View topology and map</Link></div>
      </>}
    </Modal>, document.body)}
    <ManagementAccessModal open={accessOpen && !!selected} device={selected ? { mac: selected.mac, name: selected.name, ip: selected.ip } : null} onClose={() => setAccessOpen(false)} onSaved={refresh} />
    {detailJob && createPortal(<Modal open title="Maintenance job details" size="lg" onClose={() => setDetailJob(null)}><JobBadge state={jobs.find(j => j.id === detailJob.id)?.state ?? detailJob.state} /><p>{jobs.find(j => j.id === detailJob.id)?.detail ?? detailJob.detail}</p><dl className="supportFacts"><div><dt>Device snapshot</dt><dd>{detailJob.name} · {detailJob.ip} · {detailJob.mac}</dd></div><div><dt>Job</dt><dd>{detailJob.id}</dd></div><div><dt>Started</dt><dd>{timeText(detailJob.created_at)}</dd></div><div><dt>Completed</dt><dd>{timeText(jobs.find(j => j.id === detailJob.id)?.completed_at ?? detailJob.completed_at)}</dd></div></dl><pre className="supportEvidence">{JSON.stringify(jobs.find(j => j.id === detailJob.id)?.evidence ?? detailJob.evidence, null, 2)}</pre>{canAdmin(role) && (jobs.find(j => j.id === detailJob.id)?.evidence.backup_available ?? detailJob.evidence.backup_available) && <a href={supportBackupURL(detailJob.id)} download>Download partition backup</a>}</Modal>, document.body)}
    {selectedCase && createPortal(<Modal open title="Case evidence" size="lg" onClose={() => setSelectedCase(null)}><p>{selectedCase.detail}</p><dl className="supportFacts"><div><dt>Managed identity</dt><dd>{selectedCase.mac} · {selectedCase.ip}</dd></div><div><dt>Observed MAC</dt><dd>{selectedCase.observed_mac}</dd></div><div><dt>First seen</dt><dd>{timeText(selectedCase.first_seen)}</dd></div></dl>{evidenceError && <p role="alert">{evidenceError}</p>}<p>Latest 100 retained observations matching this Managed MAC or IP. Different interfaces or identifiers alone do not prove separate hardware.</p><pre className="supportEvidence">{JSON.stringify(evidence, null, 2)}</pre></Modal>, document.body)}
  </main>;
}
