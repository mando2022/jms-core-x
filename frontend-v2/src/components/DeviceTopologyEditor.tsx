import { useEffect, useMemo, useState } from "react";
import { useAppRole, canOperate } from "../auth/navigation";
import { fetchDeviceTopologyLinks, setDeviceTopologyParent, type DeviceTopologyMember, type DeviceTopologyEdge } from "../api/topology.z4";

const canonical = (value: string) => value.trim().toLowerCase().replaceAll("-", ":");

export function DeviceTopologyEditor({ locationId, focusMac }: { locationId: string; focusMac?: string }) {
  const role = useAppRole();
  const [devices, setDevices] = useState<DeviceTopologyMember[]>([]);
  const [links, setLinks] = useState<DeviceTopologyEdge[]>([]);
  const [child, setChild] = useState("");
  const [parent, setParent] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  async function reload() {
    const data = await fetchDeviceTopologyLinks();
    setDevices(data.devices);
    setLinks(data.links);
    return data;
  }

  useEffect(() => {
    let live = true;
    void fetchDeviceTopologyLinks().then(data => {
      if (!live) return;
      setDevices(data.devices);
      setLinks(data.links);
    }).catch(e => { if (live) setError(String(e)); });
    return () => { live = false; };
  }, []);

  const siteDevices = useMemo(() => devices.filter(d => d.location_id === locationId), [devices, locationId]);
  const selectedChild = siteDevices.find(d => canonical(d.mac) === canonical(child));
  const currentParent = links.find(l => l.enabled && canonical(l.downstream_mac) === canonical(child))?.upstream_mac || "";
  const related = links.filter(l => l.enabled && siteDevices.some(d => canonical(d.mac) === canonical(l.upstream_mac) || canonical(d.mac) === canonical(l.downstream_mac)));
  const label = (mac: string) => {
    const d = devices.find(item => canonical(item.mac) === canonical(mac));
    return d ? `${d.name || d.mac} · ${d.mac}${d.location_id === locationId ? "" : " · another Location"}` : mac;
  };

  useEffect(() => {
    const focused = siteDevices.find(d => canonical(d.mac) === canonical(focusMac || ""));
    if (focused) setChild(focused.mac);
    else if (child && !siteDevices.some(d => canonical(d.mac) === canonical(child))) setChild("");
  }, [siteDevices, focusMac, child]);

  useEffect(() => { setParent(currentParent); }, [child, currentParent]);

  async function save() {
    if (!child || !canOperate(role) || busy || canonical(child) === canonical(parent)) return;
    setBusy(true); setError(""); setNotice("");
    try {
      await setDeviceTopologyParent(child, parent);
      await reload();
      setNotice(parent ? "Device parent saved. Open Network Map to see the active device link." : "Only this device's incoming link was disconnected.");
    } catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setBusy(false); }
  }

  return (
    <section style={{ border: "1px solid #334155", borderRadius: 12, padding: 12, marginTop: 12 }}>
      <div style={{ fontWeight: 800 }}>Device connections in this Location</div>
      <div style={{ fontSize: 12, color: "#94a3b8", margin: "6px 0 12px" }}>
        Assign a managed device to its upstream device, including a switch or a device in another Location. Each child has one active parent; a parent can feed many children. Location links remain a separate site-level view.
      </div>
      {error && <div role="alert" style={{ color: "#fca5a5", marginBottom: 8 }}>{error}</div>}
      {notice && <div role="status" style={{ color: "#86efac", marginBottom: 8 }}>{notice}</div>}
      {siteDevices.length === 0 ? <div style={{ color: "#94a3b8" }}>Add managed devices to this Location first.</div> : <>
        <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr auto", gap: 8, alignItems: "end" }}>
          <label style={{ fontSize: 12 }}>Device (child)
            <select value={child} onChange={e => setChild(e.target.value)} style={{ display: "block", width: "100%" }}>
              <option value="">Select device</option>
              {siteDevices.map(d => <option key={d.mac} value={d.mac}>{d.name || d.mac} · {d.mac}</option>)}
            </select>
          </label>
          <label style={{ fontSize: 12 }}>Receives from (parent)
            <select value={parent} onChange={e => setParent(e.target.value)} disabled={!child || !canOperate(role)} style={{ display: "block", width: "100%" }}>
              <option value="">No parent / disconnect incoming link</option>
              {devices.filter(d => canonical(d.mac) !== canonical(child)).map(d => <option key={d.mac} value={d.mac}>{label(d.mac)}</option>)}
            </select>
          </label>
          {canOperate(role) && <button type="button" disabled={!child || busy || canonical(parent) === canonical(currentParent)} onClick={save}>Save connection</button>}
        </div>
        {selectedChild && <div style={{ fontSize: 12, marginTop: 10, color: "#cbd5e1" }}>
          Current parent: {currentParent ? label(currentParent) : "none"} · Direct children: {links.filter(l => l.enabled && canonical(l.upstream_mac) === canonical(child)).length}
        </div>}
        <div style={{ fontSize: 12, marginTop: 12, color: "#94a3b8" }}>Active connections involving this Location: {related.length}</div>
        {related.map(l => <div key={l.id} style={{ paddingTop: 6, fontSize: 12 }}>{label(l.upstream_mac)} → {label(l.downstream_mac)}</div>)}
      </>}
    </section>
  );
}
