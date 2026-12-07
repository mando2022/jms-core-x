import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { canOperate, useAppRole } from "../auth/navigation";
import { Button, useToast } from "../components/ui";
import { StatusPill } from "../components/StatusPill";
import {
  discoverTrafficInterfaces,
  getTrafficDevice,
  getTrafficInterfaces,
  getTrafficSummary,
  listTrafficDevices,
  pollTrafficDevice,
  saveTrafficDevice,
  saveTrafficInterface,
  type LiveInterface,
  type ManagedTrafficDevice,
  type TrafficInterfaceConfig,
  type TrafficInterfaceSummary,
  type TrafficPurpose,
  type TrafficRole,
  type TrafficPeriod,
} from "../api/traffic";

const GB = 1024 ** 3;
const MBPS = 1_000_000;

function bytes(v?: number) {
  const n = Number(v || 0);
  if (n >= 1024 ** 4) return `${(n / 1024 ** 4).toFixed(2)} TB`;
  if (n >= GB) return `${(n / GB).toFixed(2)} GB`;
  if (n >= 1024 ** 2) return `${(n / 1024 ** 2).toFixed(1)} MB`;
  return `${Math.max(0, n).toFixed(0)} B`;
}
function signedBytes(v?: number) {
  const n = Number(v || 0);
  return `${n > 0 ? "+" : n < 0 ? "−" : ""}${bytes(Math.abs(n))}`;
}
function rate(v?: number) {
  const n = Number(v || 0);
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)} Gbps`;
  if (n >= MBPS) return `${(n / MBPS).toFixed(2)} Mbps`;
  if (n >= 1000) return `${(n / 1000).toFixed(1)} Kbps`;
  return `${n.toFixed(0)} bps`;
}
function localDateTimeInput(d: Date) {
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}
function toRFC3339(localValue: string) {
  const d = new Date(localValue);
  return Number.isNaN(d.getTime()) ? "" : d.toISOString();
}

function cfgDefault(mac: string, name: string, role: TrafficRole): TrafficInterfaceConfig {
  return { mac, interface_name: name, label: "", purpose: role === "switch" ? "switch_port" : "observe", enabled: false, provider: "", quota_bytes: 0, quota_meter: "total", committed_bps: 0, provider_remaining_bytes: null, renewal_day: 1, alert_10: true, alert_5: true };
}

export function TrafficMonitoringPage() {
  const { t } = useTranslation();
  const toast = useToast();
  const role = useAppRole();
  const editable = canOperate(role);
  const [devices, setDevices] = useState<ManagedTrafficDevice[]>([]);
  const [mac, setMac] = useState("");
  const [deviceRole, setDeviceRole] = useState<TrafficRole>("aggregation");
  const [pollSeconds, setPollSeconds] = useState(60);
  const [apiPort, setApiPort] = useState(8728);
  const [enabled, setEnabled] = useState(true);
  const [lastError, setLastError] = useState("");
  const [live, setLive] = useState<LiveInterface[]>([]);
  const [source, setSource] = useState("");
  const [configs, setConfigs] = useState<Record<string, TrafficInterfaceConfig>>({});
  const [summary, setSummary] = useState<TrafficInterfaceSummary[]>([]);
  const [period, setPeriod] = useState<TrafficPeriod>("24h");
  const [customFrom, setCustomFrom] = useState(() => localDateTimeInput(new Date(Date.now() - 24 * 60 * 60 * 1000)));
  const [customTo, setCustomTo] = useState(() => localDateTimeInput(new Date()));
  const [busy, setBusy] = useState(false);

  const selected = devices.find((d) => d.mac === mac);

  async function loadDevices() {
    const data = await listTrafficDevices();
    const list = data.devices || [];
    setDevices(list);
    if (!mac && list.length) {
      const configured = list.find((d) => d.traffic_profile)?.mac;
      setMac(configured || list[0].mac);
    }
  }
  async function loadDevice(target = mac) {
    if (!target) return;
    const [profile, ints, sums] = await Promise.all([
      getTrafficDevice(target),
      getTrafficInterfaces(target),
      getTrafficSummary(target, period, period === "custom" ? toRFC3339(customFrom) : undefined, period === "custom" ? toRFC3339(customTo) : undefined),
    ]);
    if (profile.configured && profile.profile) {
      setDeviceRole(profile.profile.role);
      setPollSeconds(profile.profile.poll_seconds || 60);
      setApiPort(profile.profile.api_port || 8728);
      setEnabled(profile.profile.enabled);
      setLastError(profile.profile.last_error || "");
    } else {
      setDeviceRole("aggregation"); setPollSeconds(60); setApiPort(8728); setEnabled(true); setLastError("");
    }
    const map: Record<string, TrafficInterfaceConfig> = {};
    (ints.interfaces || []).forEach((c) => { map[c.interface_name] = c; });
    setConfigs(map);
    setSummary(sums.interfaces || []);
  }
  useEffect(() => { loadDevices().catch((e) => toast.error(String(e), t("traffic.errors.load"))); }, []); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (mac) loadDevice(mac).catch((e) => toast.error(String(e), t("traffic.errors.load"))); }, [mac, period, customFrom, customTo]); // eslint-disable-line react-hooks/exhaustive-deps

  const rows = useMemo(() => {
    const names = new Set([...live.map((i) => i.name), ...Object.keys(configs)]);
    return Array.from(names).sort().map((name) => ({ live: live.find((i) => i.name === name), config: configs[name] || cfgDefault(mac, name, deviceRole) }));
  }, [live, configs, mac, deviceRole]);
  const uplinks = summary.filter((x) => x.purpose === "uplink");
  const egress = summary.filter((x) => x.purpose === "egress");
  const switchPorts = summary.filter((x) => x.purpose === "switch_port");
  const primary = deviceRole === "switch" ? switchPorts : uplinks;
  const primaryUsage = primary.reduce((a, x) => a + (x.total_bytes || 0), 0);
  const primaryRate = primary.reduce((a, x) => a + (x.current_bps || 0), 0);
  const egressUsage = egress.reduce((a, x) => a + (x.total_bytes || 0), 0);
  const peakRate = primary.reduce((m, x) => Math.max(m, x.peak_bps || 0), 0);
  const overviewUsageLabel = deviceRole === "aggregation" ? t("traffic.overview.combined_uplink_usage") : deviceRole === "server" ? t("traffic.overview.server_uplink_usage") : t("traffic.overview.port_traffic");
  const overviewRateLabel = deviceRole === "aggregation" ? t("traffic.overview.combined_uplink_rate") : deviceRole === "server" ? t("traffic.overview.server_uplink_rate") : t("traffic.overview.combined_port_rate");
  const overviewFourthLabel = deviceRole === "switch" ? t("traffic.overview.peak_rate") : t("traffic.overview.egress_usage");

  async function saveProfile() {
    setBusy(true);
    try {
      await saveTrafficDevice({ mac, role: deviceRole, collector: "routeros-api", api_port: apiPort || 8728, enabled, poll_seconds: pollSeconds });
      await loadDevices(); await loadDevice(); toast.success(t("traffic.messages.device_saved"));
    } catch (e) { toast.error(e instanceof Error ? e.message : String(e), t("traffic.errors.save")); }
    finally { setBusy(false); }
  }
  async function discover() {
    setBusy(true);
    try { const d = await discoverTrafficInterfaces(mac, apiPort); setLive(d.interfaces || []); setSource(d.source || ""); toast.success(t("traffic.messages.interfaces_loaded")); }
    catch (e) { toast.error(e instanceof Error ? e.message : String(e), t("traffic.errors.connection")); }
    finally { setBusy(false); }
  }
  async function poll() {
    setBusy(true);
    try { const d = await pollTrafficDevice(mac); setLive(d.interfaces || []); setSource(d.source || ""); await loadDevice(); toast.success(t("traffic.messages.sample_saved")); }
    catch (e) { toast.error(e instanceof Error ? e.message : String(e), t("traffic.errors.poll")); }
    finally { setBusy(false); }
  }
  function patch(name: string, values: Partial<TrafficInterfaceConfig>) {
    setConfigs((prev) => ({ ...prev, [name]: { ...(prev[name] || cfgDefault(mac, name, deviceRole)), ...values } }));
  }
  async function saveInterface(name: string) {
    const c = configs[name] || cfgDefault(mac, name, deviceRole);
    setBusy(true);
    try { await saveTrafficInterface(c); await loadDevice(); toast.success(t("traffic.messages.interface_saved", { name })); }
    catch (e) { toast.error(e instanceof Error ? e.message : String(e), t("traffic.errors.save")); }
    finally { setBusy(false); }
  }

  return <div className="cxTrafficPage">
    <section className="cxTrafficHero">
      <div>
        <div className="cxTrafficEyebrow">{t("traffic.eyebrow")}</div>
        <h1>{t("traffic.title")}</h1>
        <p>{t("traffic.subtitle")}</p>
      </div>
      <div className="cxTrafficHeroActions">
        <div className="cxTrafficPeriodControl">
          <select value={period} onChange={(e) => setPeriod(e.target.value as TrafficPeriod)} aria-label={t("traffic.period")}>
            <option value="today">{t("traffic.periods.today")}</option><option value="month">{t("traffic.periods.month")}</option><option value="24h">{t("traffic.periods.24h")}</option><option value="7d">{t("traffic.periods.7d")}</option><option value="30d">{t("traffic.periods.30d")}</option><option value="custom">{t("traffic.periods.custom")}</option>
          </select>
          {period === "custom" && <div className="cxTrafficCustomRange"><label>{t("traffic.fields.from")}<input type="datetime-local" value={customFrom} onChange={(e) => setCustomFrom(e.target.value)}/></label><label>{t("traffic.fields.to")}<input type="datetime-local" value={customTo} onChange={(e) => setCustomTo(e.target.value)}/></label></div>}
        </div>
        <Button onClick={poll} disabled={!mac || busy || !editable}>{t("traffic.actions.collect_now")}</Button>
      </div>
    </section>

    <section className="cxTrafficGrid cxTrafficGridTop">
      <div className="cxTrafficCard cxTrafficDeviceCard">
        <div className="cxTrafficSectionHead"><div><h2>{t("traffic.device.title")}</h2><p>{t("traffic.device.help")}</p></div><StatusPill tone={selected?.traffic_profile ? "ok" : "unknown"}>{selected?.traffic_profile ? t("traffic.status.configured") : t("traffic.status.not_configured")}</StatusPill></div>
        <label>{t("traffic.device.managed_device")}<select value={mac} onChange={(e) => setMac(e.target.value)}>{devices.map((d) => <option key={d.mac} value={d.mac}>{d.name || d.mac} · {d.ipv4 || t("traffic.device.no_ip")}</option>)}</select></label>
        {selected && <div className="cxTrafficIdentity"><b>{selected.name || selected.mac}</b><span>{selected.ipv4 || t("traffic.device.no_ip")}</span><span>{selected.mac}</span>{selected.groups?.slice(0, 4).map((g) => <span key={g.id} className="cxTrafficGroupTag">{g.name}</span>)}</div>}
        <div className="cxTrafficFormGrid">
          <label>{t("traffic.device.monitoring_role")}<select value={deviceRole} onChange={(e) => setDeviceRole(e.target.value as TrafficRole)} disabled={!editable}><option value="aggregation">{t("traffic.roles.aggregation")}</option><option value="server">{t("traffic.roles.server")}</option><option value="switch">{t("traffic.roles.switch")}</option></select></label>
          <label>{t("traffic.device.poll_interval")}<select value={pollSeconds} onChange={(e) => setPollSeconds(Number(e.target.value))} disabled={!editable}><option value={30}>30s</option><option value={60}>60s</option><option value={120}>2m</option><option value={300}>5m</option></select></label>
          <label>{t("traffic.device.api_port")}<input type="number" min="1" max="65535" value={apiPort} onChange={(e) => setApiPort(Number(e.target.value || 8728))} disabled={!editable}/></label>
        </div>
        <div className="cxTrafficSecurityNote"><div><b>{t("traffic.device.collector")}</b><span>{t("traffic.device.collector_value")}</span><small>{t("traffic.device.collector_security")}</small></div><div className="cxTrafficTrust"><StatusPill tone="unknown">TCP/{apiPort || 8728}</StatusPill></div></div>
        <label className="cxTrafficCheck"><input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} disabled={!editable}/>{t("traffic.device.enabled")}</label>
        {lastError && <div className="cxTrafficError">{lastError}</div>}
        <div className="cxTrafficActions"><Button variant="secondary" onClick={saveProfile} disabled={!mac || busy || !editable}>{t("traffic.actions.save_device")}</Button><Button variant="secondary" onClick={discover} disabled={!mac || busy}>{t("traffic.actions.discover_interfaces")}</Button></div>
        {source && <div className="cxTrafficSource">{t("traffic.device.collector_source")}: <b>{source}</b></div>}
      </div>

      <div className="cxTrafficCard">
        <div className="cxTrafficSectionHead"><div><h2>{t("traffic.overview.title")}</h2><p>{t("traffic.overview.help")}</p></div></div>
        <div className="cxTrafficKpis">
          <div><span>{t("traffic.overview.monitored_interfaces")}</span><b>{summary.length}</b></div>
          <div><span>{overviewUsageLabel}</span><b>{bytes(primaryUsage)}</b></div>
          <div><span>{overviewRateLabel}</span><b>{rate(primaryRate)}</b></div>
          <div><span>{overviewFourthLabel}</span><b>{deviceRole === "switch" ? rate(peakRate) : bytes(egressUsage)}</b></div>
        </div>
      </div>
    </section>

    <section className="cxTrafficCard">
      <div className="cxTrafficSectionHead"><div><h2>{t("traffic.interfaces.title")}</h2><p>{deviceRole === "aggregation" ? t("traffic.interfaces.aggregation_help") : deviceRole === "server" ? t("traffic.interfaces.server_help") : t("traffic.interfaces.switch_help")}</p></div></div>
      {rows.length === 0 ? <div className="cxTrafficEmpty">{t("traffic.interfaces.empty")}</div> : <div className="cxTrafficTableWrap"><table className="cxTrafficTable"><thead><tr><th>{t("traffic.columns.interface")}</th><th>{t("traffic.columns.monitor")}</th><th>{t("traffic.columns.purpose")}</th><th>{t("traffic.columns.label")}</th><th>{t("traffic.columns.plan")}</th><th>{t("traffic.columns.capacity")}</th><th>{t("traffic.columns.renewal")}</th><th>{t("traffic.columns.action")}</th></tr></thead><tbody>{rows.map(({ live: l, config: c }) => <tr key={c.interface_name}>
        <td><div className="cxTrafficInterfaceName"><b>{c.interface_name}</b><span>{l?.type || "—"}</span><StatusPill tone={l?.running ? "ok" : l ? "error" : "unknown"}>{l ? (l.running ? t("traffic.status.up") : t("traffic.status.down")) : t("traffic.status.unknown")}</StatusPill></div></td>
        <td><input type="checkbox" checked={c.enabled} disabled={!editable} onChange={(e) => patch(c.interface_name, { enabled: e.target.checked })}/></td>
        <td><select value={c.purpose} disabled={!editable} onChange={(e) => patch(c.interface_name, { purpose: e.target.value as TrafficPurpose })}>{deviceRole !== "switch" ? <><option value="uplink">{t("traffic.purposes.uplink")}</option><option value="egress">{t("traffic.purposes.egress")}</option><option value="observe">{t("traffic.purposes.observe")}</option></> : <><option value="switch_port">{t("traffic.purposes.switch_port")}</option><option value="uplink">{t("traffic.purposes.uplink")}</option><option value="observe">{t("traffic.purposes.observe")}</option></>}</select></td>
        <td><input value={c.label} disabled={!editable} placeholder={t("traffic.placeholders.label")} onChange={(e) => patch(c.interface_name, { label: e.target.value })}/>{deviceRole === "aggregation" && c.purpose === "uplink" && <input value={c.provider || ""} disabled={!editable} placeholder={t("traffic.placeholders.provider")} onChange={(e) => patch(c.interface_name, { provider: e.target.value })}/>}</td>
        <td>{deviceRole === "aggregation" && c.purpose === "uplink" ? <div className="cxTrafficPlanInputs">
          <label><span>{t("traffic.fields.plan_quota")}</span><div className="cxTrafficInlineInput"><input type="number" min="0" step="0.1" value={c.quota_bytes ? Number((c.quota_bytes / GB).toFixed(2)) : ""} disabled={!editable} placeholder="0" onChange={(e) => patch(c.interface_name, { quota_bytes: Number(e.target.value || 0) * GB })}/><span>GB</span></div></label>
          <label><span>{t("traffic.fields.quota_meter")}</span><select value={c.quota_meter} disabled={!editable} onChange={(e) => patch(c.interface_name, { quota_meter: e.target.value as "total" | "rx" | "tx" })}><option value="total">{t("traffic.quota_meter.total")}</option><option value="rx">{t("traffic.quota_meter.rx")}</option><option value="tx">{t("traffic.quota_meter.tx")}</option></select></label>
          <label><span>{t("traffic.fields.provider_remaining")}</span><div className="cxTrafficInlineInput"><input type="number" min="0" step="0.1" value={c.provider_remaining_bytes == null ? "" : Number((c.provider_remaining_bytes / GB).toFixed(2))} disabled={!editable} placeholder="—" onChange={(e) => patch(c.interface_name, { provider_remaining_bytes: e.target.value === "" ? null : Number(e.target.value) * GB })}/><span>GB</span></div></label>
          <div className="cxTrafficPlanField"><span>{t("traffic.fields.alert_thresholds")}</span><div className="cxTrafficThresholds"><label><input type="checkbox" checked={c.alert_10} disabled={!editable} onChange={(e) => patch(c.interface_name, { alert_10: e.target.checked })}/>10%</label><label><input type="checkbox" checked={c.alert_5} disabled={!editable} onChange={(e) => patch(c.interface_name, { alert_5: e.target.checked })}/>5%</label></div></div>
        </div> : <span className="cxTrafficMuted">—</span>}</td>
        <td><div className="cxTrafficInlineInput"><input type="number" min="0" step="1" value={Math.round((c.committed_bps || 0) / MBPS) || ""} disabled={!editable} placeholder="0" onChange={(e) => patch(c.interface_name, { committed_bps: Number(e.target.value || 0) * MBPS })}/><span>Mbps</span></div></td>
        <td>{deviceRole === "aggregation" && c.purpose === "uplink" ? <input className="cxTrafficDay" type="number" min="1" max="31" value={c.renewal_day || 1} disabled={!editable} onChange={(e) => patch(c.interface_name, { renewal_day: Number(e.target.value || 1) })}/> : <span className="cxTrafficMuted">—</span>}</td>
        <td><Button size="sm" variant="secondary" disabled={!editable || busy} onClick={() => saveInterface(c.interface_name)}>{t("traffic.actions.save")}</Button></td>
      </tr>)}</tbody></table></div>}
      {deviceRole === "aggregation" && <div className="cxTrafficNote">{t("traffic.interfaces.plan_note")}</div>}
    </section>

    <section className="cxTrafficCard">
      <div className="cxTrafficSectionHead"><div><h2>{t("traffic.analytics.title")}</h2><p>{t("traffic.analytics.help")}</p></div></div>
      {summary.length === 0 ? <div className="cxTrafficEmpty">{t("traffic.analytics.empty")}</div> : <div className="cxTrafficAnalyticsGrid">{summary.map((s) => <article key={s.interface_name} className="cxTrafficMetricCard">
        <div className="cxTrafficMetricHead"><div><b>{s.label || s.interface_name}</b><span>{s.interface_name} · {t(`traffic.purposes.${s.purpose}`)}</span></div><StatusPill tone={s.running ? "ok" : "error"}>{s.running ? t("traffic.status.up") : t("traffic.status.down")}</StatusPill></div>
        <div className="cxTrafficMetricRows"><div><span>{t("traffic.metrics.total")}</span><b>{bytes(s.total_bytes)}</b></div><div><span>{t("traffic.metrics.received")}</span><b>{bytes(s.rx_bytes)}</b></div><div><span>{t("traffic.metrics.sent")}</span><b>{bytes(s.tx_bytes)}</b></div><div><span>{t("traffic.metrics.average")}</span><b>{rate(s.average_bps)}</b></div><div><span>{t("traffic.metrics.current")}</span><b>{rate(s.current_bps)}</b><small>RX {rate(s.current_rx_bps)} · TX {rate(s.current_tx_bps)}</small></div><div><span>{t("traffic.metrics.peak")}</span><b>{rate(s.peak_bps)}</b></div></div>
        {s.committed_bps ? <div className="cxTrafficProgress"><div><span>{t("traffic.metrics.capacity_utilization")}</span><b>{(s.utilization_pct || 0).toFixed(1)}%</b></div><progress max="100" value={Math.min(100, s.utilization_pct || 0)}/></div> : null}
        {deviceRole === "aggregation" && s.purpose === "uplink" && s.quota_bytes ? <div className={`cxTrafficPlan is-${s.plan_state || "healthy"}`}><div><span>{t("traffic.metrics.plan_used")}</span><b>{bytes(s.cycle_used_bytes)}</b></div><div><span>{t("traffic.metrics.remaining")}</span><b>{bytes(Math.max(0, s.effective_remaining_bytes ?? s.remaining_bytes ?? 0))} · {(s.effective_remaining_pct ?? s.remaining_pct ?? 0).toFixed(1)}%</b><small>{t(`traffic.balance_source.${s.effective_remaining_source || "calculated"}`)}</small></div><small>{t("traffic.metrics.renewal_cycle", { start: s.cycle_start ? new Date(s.cycle_start).toLocaleDateString() : "—", end: s.cycle_end ? new Date(s.cycle_end).toLocaleDateString() : "—" })}</small>
          {s.provider_remaining_bytes != null ? <div className="cxTrafficReconcile"><div><span>{t("traffic.metrics.provider_remaining")}</span><b>{bytes(s.provider_remaining_bytes)}</b><small>{s.provider_balance_updated_at ? t("traffic.metrics.balance_as_of", { date: new Date(s.provider_balance_updated_at).toLocaleString() }) : ""}</small></div><div><span>{t("traffic.metrics.provider_estimated_now")}</span><b>{bytes(s.provider_estimated_remaining_bytes ?? s.provider_remaining_bytes)}</b></div><div><span>{t("traffic.metrics.variance")}</span><b>{signedBytes(s.balance_variance_bytes)}</b></div><StatusPill tone={s.balance_reconciliation === "matched" ? "ok" : "warning"}>{t(`traffic.reconciliation.${s.balance_reconciliation || "difference"}`)}</StatusPill></div> : null}
          {s.observed_hours && s.observed_hours > 0 ? <div className="cxTrafficForecast"><div><span>{t("traffic.metrics.daily_average")}</span><b>{bytes(s.average_daily_bytes)}</b></div><div><span>{t("traffic.metrics.daily_budget")}</span><b>{bytes(s.daily_budget_bytes)}</b></div>{s.projected_exhaustion_at ? <div className="cxTrafficForecastWide"><span>{t("traffic.metrics.projected_exhaustion")}</span><b>{new Date(s.projected_exhaustion_at).toLocaleString()}</b><StatusPill tone={s.forecast_state === "at_risk" ? "warning" : s.forecast_state === "insufficient_data" ? "unknown" : "ok"}>{t(`traffic.forecast.${s.forecast_state || "on_track"}`)}</StatusPill></div> : null}</div> : null}</div> : null}
        <div className="cxTrafficFoot">{t("traffic.metrics.samples", { count: s.sample_count })}{s.counter_resets ? ` · ${t("traffic.metrics.counter_resets", { count: s.counter_resets })}` : ""}</div>
      </article>)}</div>}
    </section>
  </div>;
}
