export type TrafficPeriod = "today" | "month" | "24h" | "7d" | "30d" | "custom";
export type TrafficRole = "aggregation" | "server" | "switch";
export type TrafficPurpose = "uplink" | "egress" | "switch_port" | "observe";

export type ManagedTrafficDevice = {
  mac: string;
  ipv4?: string;
  name?: string;
  dtype?: string;
  groups?: Array<{ id: string; name: string; kind?: string }>;
  traffic_profile?: TrafficProfile;
};

export type TrafficProfile = {
  mac: string;
  role: TrafficRole;
  collector: "routeros-api";
  api_port: number;
  enabled: boolean;
  poll_seconds: number;
  last_poll_at?: string;
  last_error?: string;
  updated_at?: string;
};

export type LiveInterface = {
  name: string;
  type?: string;
  running: boolean;
  rx_bytes: number;
  tx_bytes: number;
};

export type TrafficInterfaceConfig = {
  mac: string;
  interface_name: string;
  label: string;
  purpose: TrafficPurpose;
  enabled: boolean;
  provider?: string;
  quota_bytes?: number;
  quota_meter: "total" | "rx" | "tx";
  committed_bps?: number;
  provider_remaining_bytes?: number | null;
  provider_balance_updated_at?: string;
  renewal_day?: number;
  alert_10: boolean;
  alert_5: boolean;
};


export type TrafficInterfaceSummary = TrafficInterfaceConfig & {
  type?: string;
  running: boolean;
  rx_bytes: number;
  tx_bytes: number;
  total_bytes: number;
  average_bps: number;
  average_rx_bps: number;
  average_tx_bps: number;
  current_bps: number;
  current_rx_bps: number;
  current_tx_bps: number;
  peak_bps: number;
  peak_rx_bps: number;
  peak_tx_bps: number;
  utilization_pct?: number;
  sample_count: number;
  counter_resets: number;
  cycle_start?: string;
  cycle_end?: string;
  cycle_used_bytes?: number;
  remaining_bytes?: number;
  remaining_pct?: number;
  provider_estimated_remaining_bytes?: number;
  effective_remaining_bytes?: number;
  effective_remaining_pct?: number;
  effective_remaining_source?: "calculated" | "provider_anchor";
  plan_state?: "healthy" | "warning" | "critical" | "exhausted";
  average_daily_bytes?: number;
  daily_budget_bytes?: number;
  projected_exhaustion_at?: string;
  forecast_state?: "on_track" | "at_risk" | "insufficient_data";
  observed_hours?: number;
  balance_variance_bytes?: number;
  balance_reconciliation?: "matched" | "difference";
};

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  if (!res.ok) {
    const text = await res.text().catch(() => "");
    throw new Error(text.trim() || `${res.status} ${res.statusText}`);
  }
  if (res.status === 204) return undefined as T;
  return res.json() as Promise<T>;
}

export async function listTrafficDevices() {
  return request<{ devices: ManagedTrafficDevice[] }>("/api/traffic/devices");
}
export async function getTrafficDevice(mac: string) {
  return request<{ configured: boolean; profile?: TrafficProfile }>(`/api/traffic/device?mac=${encodeURIComponent(mac)}`);
}
export async function saveTrafficDevice(profile: TrafficProfile) {
  return request<{ ok: boolean }>("/api/traffic/device", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(profile) });
}
export async function getTrafficInterfaces(mac: string) {
  return request<{ interfaces: TrafficInterfaceConfig[] }>(`/api/traffic/interfaces?mac=${encodeURIComponent(mac)}`);
}
export async function discoverTrafficInterfaces(mac: string, apiPort = 8728) {
  const q = new URLSearchParams({ mac, api_port: String(apiPort) });
  return request<{ source: string; interfaces: LiveInterface[] }>(`/api/traffic/interfaces/live?${q.toString()}`);
}
export async function saveTrafficInterface(config: TrafficInterfaceConfig) {
  return request<{ ok: boolean }>("/api/traffic/interfaces", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(config) });
}
export async function pollTrafficDevice(mac: string) {
  return request<{ ok: boolean; source: string; interfaces: LiveInterface[]; sampled_at: string }>("/api/traffic/poll", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ mac }) });
}
export async function getTrafficSummary(mac: string, period: TrafficPeriod, from?: string, to?: string) {
  const q = new URLSearchParams({ mac, period });
  if (period === "custom") {
    if (from) q.set("from", from);
    if (to) q.set("to", to);
  }
  return request<{ from: string; to: string; interfaces: TrafficInterfaceSummary[] }>(`/api/traffic/summary?${q.toString()}`);
}
