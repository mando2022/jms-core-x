import {useEffect, useState} from "react";
import {BulkRebootWorkspace} from "../components/BulkRebootWorkspace";
import {Link, useLocation} from "react-router-dom";
import {RebootOperationsPanel} from "../components/RebootOperationsPanel";
import {Button} from "../components/ui/Button";
import {canAdmin, canOperate, useAppRole} from "../auth/navigation";
import {fetchAutoRebootConfig, fetchBulkRebootStatus, fetchRecentRebootBatches, type AutoRebootSchedule, type BulkRebootState, type RebootBatchSummary} from "../api/deviceActions";
import "./reboot-operations.css";

export function RebootOperationsPage() {
  const role = useAppRole();
  const location = useLocation();
  const selectedMacs = (location.state as {selectedMacs?: string[]} | null)?.selectedMacs;
  const [schedules, setSchedules] = useState<AutoRebootSchedule[]>([]);
  const [history, setHistory] = useState<RebootBatchSummary[]>([]);
  const [selected, setSelected] = useState<BulkRebootState | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (!role) return;
    let alive = true;
    setBusy(true);
    void Promise.allSettled([canAdmin(role) ? fetchAutoRebootConfig() : Promise.resolve({schedules: []}), canOperate(role) ? fetchRecentRebootBatches(30) : Promise.resolve([])]).then(([policy, batches]) => {
      if (!alive) return;
      const errors: string[] = [];
      if (policy.status === "fulfilled") setSchedules(policy.value.schedules || []);
      else errors.push("Schedules unavailable");
      if (batches.status === "fulfilled") setHistory(batches.value);
      else errors.push("History unavailable");
      setError(errors.join(" · ")); setBusy(false);
    });
    return () => {alive = false;};
  }, [revision, role]);
  async function showBatch(id: string) {
    setBusy(true); setSelected(null);
    try {setSelected(await fetchBulkRebootStatus(id)); setError("");}
    catch (e) {setError(e instanceof Error ? e.message : "Batch details unavailable");}
    finally {setBusy(false);}
  }
  return <div className="cxRebootPage">
    <header className="cxRebootPageHeader"><div><Link to="/trusted">Manage Network</Link><h1>Reboot Operations</h1><p>Current operations, scheduled reboots, and execution history.</p></div><div className="cxRebootPageActions"><Button variant="secondary" loading={busy} onClick={() => setRevision(v => v + 1)}>Refresh</Button></div></header>
    {error && <div role="alert" className="cxRebootOperationsError">{error}</div>}
    <BulkRebootWorkspace inventoryRevision={revision} onSaved={() => setRevision(v => v + 1)} initialSelectedMacs={selectedMacs} openSchedules={new URLSearchParams(location.search).get("reboot") === "schedules"}/>
    <RebootOperationsPanel key={revision}/>
    <section className="cxRebootPageSection"><h2>Schedules</h2><p className="cxRebootOperationsHint">Every selected group is required (AND). Devices are checked again before dispatch; offline devices must respond to the single eligibility probe.</p>
      {schedules.length === 0 ? <p>{busy ? "Loading schedules…" : canAdmin(role) ? "No schedules configured." : "The next scheduled operation appears above. Schedule configuration requires an administrator."}</p> : <div className="cxRebootPageTable"><table><thead><tr><th>Name</th><th>Status</th><th>Time · Cairo</th><th>Scope</th><th>Last result</th></tr></thead><tbody>{schedules.map(s => <tr key={s.id}><td>{s.name}</td><td>{s.enabled ? "Enabled" : "Disabled"}</td><td>{s.cadence === "weekly" ? `${["Sun","Mon","Tue","Wed","Thu","Fri","Sat"][s.weekday]} · ` : "Daily · "}{s.time}</td><td>{s.scope_mode === "groups" ? `${Object.values(s.target || {}).flat().length} required groups` : "All managed devices"}</td><td>{s.last_result || "Not run"}{s.last_failure_reason && <div>{s.last_failure_reason}</div>}</td></tr>)}</tbody></table></div>}
    </section>
    <section className="cxRebootPageSection"><h2>Recent execution history</h2><p className="cxRebootOperationsHint">Open an operation to see device outcomes and failure reasons.</p>{history.length === 0 ? <p>{busy ? "Loading history…" : canOperate(role) ? "No reboot batches recorded." : "Detailed batch history requires an operator or administrator."}</p> : <div className="cxRebootPageTable"><table><thead><tr><th>Started · Cairo</th><th>Source</th><th>Status</th><th>Devices</th><th>Details</th></tr></thead><tbody>{history.map(b => <tr key={b.id}><td>{new Date(b.started_at || b.requested_at).toLocaleString("en-GB",{timeZone:"Africa/Cairo"})}</td><td>{b.source}</td><td>{b.state}</td><td>{b.total_items}</td><td><Button size="sm" variant="secondary" disabled={busy} onClick={() => void showBatch(b.id)}>View devices</Button></td></tr>)}</tbody></table></div>}</section>
    {selected && <section className="cxRebootPageSection"><div className="cxRebootPageHeader"><h2>Device outcomes · {selected.state}</h2><Button size="sm" variant="ghost" onClick={() => setSelected(null)}>Close details</Button></div><div className="cxRebootPageTable"><table><thead><tr><th>Device</th><th>IP</th><th>Result</th><th>Reason</th></tr></thead><tbody>{selected.items.map(i => <tr key={i.id}><td>{i.preflight?.name || i.mac}<small>{i.mac}</small></td><td>{i.preflight?.ip || "—"}</td><td>{i.state}</td><td>{i.detail || "—"}</td></tr>)}</tbody></table></div></section>}
  </div>;
}
