import {useEffect, useState} from "react";
import {Link} from "react-router-dom";
import {operationCounts, readRebootOperations, type RebootOperations} from "../api/rebootOperations";
import "./rebootOperations.css";

export function RebootOperationsCard() {
  const [data, setData] = useState<RebootOperations | null>(null);
  const [error, setError] = useState(false);
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    let alive = true, pending = false;
    const controller = new AbortController();
    const read = async () => {
      if (pending) return;
      pending = true;
      try {
        const result = await readRebootOperations(AbortSignal.any([controller.signal, AbortSignal.timeout(10000)]), undefined, true);
        if (alive) {setData(result); setError(false);}
      } catch {if (alive) setError(true);}
      finally {pending = false;}
    };
    void read();
    const poll = setInterval(read, 10000), tick = setInterval(() => setNow(Date.now()), 1000);
    return () => {alive = false; controller.abort(); clearInterval(poll); clearInterval(tick);};
  }, []);
  const active = data?.active[0], next = data?.next;
  const seconds = next ? Math.max(0, Math.floor((Date.parse(next.at) - now) / 1000)) : 0;
  return <Link to="/reboot-operations" className={`cxPulseCard cxRebootSummary ${active && !error ? "isInfo" : ""}`} aria-label="Open reboot operations">
    <span>Reboot operations</span>
    <strong>{error ? "Unavailable" : !data ? "Loading…" : active ? "In progress" : next ? "Next operation" : "No schedule"}</strong>
    <small>{error ? "Open details to retry" : active ? <>{active.options?.schedule_name || "Manual reboot"} · {active.completed_items ?? operationCounts(active).done}/{active.total_items} finished{data!.active.length > 1 ? ` · ${data!.active.length} active` : ""}</> : next ? <>{next.name}<br/>{new Date(next.at).toLocaleString("en-GB", {timeZone: "Africa/Cairo"})} Cairo<br/>{Math.floor(seconds/3600)}h {Math.floor(seconds%3600/60)}m {seconds%60}s</> : data ? "View schedules and history" : "Reading status"}</small>
  </Link>;
}
