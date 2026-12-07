import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { fetchSupportSummary } from "../api/maintenance";
import "./maintenance-alert.css";

export function MaintenanceAlert() {
  const [summary, setSummary] = useState<{ active_cases: number; affected_devices: number } | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let disposed = false;
    let controller: AbortController | null = null;
    const refresh = async () => {
      if (controller || document.hidden) return;
      controller = new AbortController();
      try {
        const next = await fetchSupportSummary(controller.signal);
        if (!disposed) { setSummary(next); setFailed(false); }
      } catch {
        if (!disposed && !controller.signal.aborted) setFailed(true);
      } finally { controller = null; }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 15000);
    return () => { disposed = true; window.clearInterval(timer); controller?.abort(); };
  }, []);
  if (!failed && !summary?.active_cases) return null;
  return <Link className="cxMaintenanceAlert" to="/technical-support?tab=cases">
    <span><strong>{summary?.active_cases ? `Network maintenance · ${summary.affected_devices} devices / ${summary.active_cases} active findings` : "Network maintenance status unavailable"}</strong><small>{failed ? "Refresh failed; open maintenance to check current cases." : "MAC changes or duplicate identity candidates need review."}</small></span>
    <b>Open maintenance →</b>
  </Link>;
}
