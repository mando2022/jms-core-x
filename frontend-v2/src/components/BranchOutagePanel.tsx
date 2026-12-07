import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { branchHref, branchMapHref, fetchBranchOutages, type BranchDevice, type BranchSnapshot } from "../api/branchOutages";
import { StatusPill } from "./StatusPill";

function DeviceList({ devices, label }: { devices: BranchDevice[]; label: string }) {
  if (!devices.length) return null;
  return <details>
    <summary>{label} ({devices.length})</summary>
    <ul className="cxBranchDeviceList">
      {devices.map((device) => <li key={device.mac}>
        <Link to={branchHref(device)}>{device.name || device.mac}</Link>
        <span>{device.state.replaceAll("_", " ")}{device.observed_at && ` · ${new Date(device.observed_at).toLocaleTimeString()}`}</span>
      </li>)}
    </ul>
  </details>;
}

export function BranchOutagePanel({ locationNames, locationFilter, focusedMAC }: {
  locationNames: Record<string, string>;
  locationFilter?: string;
  focusedMAC?: string;
}) {
  const [snapshot, setSnapshot] = useState<BranchSnapshot | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    let loading = false;
    async function load() {
      if (loading || controller.signal.aborted) return;
      loading = true;
      try {
        const data = await fetchBranchOutages(controller.signal);
        if (!controller.signal.aborted) { setSnapshot(data); setError(""); }
      } catch (e: unknown) {
        if (!controller.signal.aborted) setError(e instanceof Error ? e.message : String(e));
      } finally {
        loading = false;
      }
    }
    void load();
    const timer = window.setInterval(() => { if (!document.hidden) void load(); }, 15000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, []);
  const branches = snapshot?.branches.filter((b) => !locationFilter || b.locations.includes(locationFilter)) || [];
  return <section className="cxSectionCard cxBranchPanel" aria-label="Branch diagnostics">
    <div className="cxSectionHeader">
      <div>
        <div className="cxSectionTitle">Branch diagnostics</div>
        <p className="cxSectionHint">Likely point of interruption from device links and recent monitoring. Counts are managed devices.</p>
      </div>
      <Link to="/alerts">View alerts</Link>
    </div>
    {error ? <p role="alert">{error}</p> : !snapshot ? <p role="status">Checking branches…</p> : <>
      {!snapshot.monitoring_running && <p role="status">Monitoring is stopped. These diagnoses reflect only recently recorded checks.</p>}
      {branches.length === 0 && <p role="status">No branch outage with recent evidence {locationFilter ? "in this location." : "in the managed topology."}</p>}
      {branches.map((branch) => {
        const focused = focusedMAC?.toLowerCase() === branch.root.mac;
        return <div className={`cxBranchCard${focused ? " isFocused" : ""}`} key={branch.root.mac}>
          <div className="cxBranchSummary">
            <Link to={branchHref(branch.root)}>{branch.root.name || branch.root.mac}</Link>
            <StatusPill tone="error">{branch.confirmed.length} confirmed unreachable</StatusPill>
            <StatusPill tone={branch.expected.length ? "warning" : "muted"}>{branch.expected.length} potentially affected</StatusPill>
            <Link to={branchMapHref(branch.root)}>Open on map</Link>
          </div>
          {branch.locations.length > 0 && <p className="cxSectionHint">{branch.locations.map((id) => locationNames[id] || id).join(" · ")}</p>}
          <DeviceList devices={branch.confirmed} label="Confirmed by monitoring" />
          <DeviceList devices={branch.expected} label="Expected from the dependency path" />
        </div>;
      })}
    </>}
  </section>;
}
