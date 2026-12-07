export type DashboardTechNode = {
  id: string;
  name: string;
  ip: string;
  dtype: string;
  firmware: string;
  role_name: string;
  role_id: string;
  location_id?: string;
  location_name?: string;
  icon: string;
  state?: string;
  status?: "online" | "offline" | "unstable" | "degraded" | "unknown" | string;
  cut?: boolean;
};

export type DashboardTechEdge = {
  from: string;
  to: string;
  enabled: boolean;
  priority: number;
  status?: "up" | "down" | string;
  cut_edge?: boolean;
};

export type DashboardTechnology = {
  ok: boolean;
  last_updated: string;
  nodes: DashboardTechNode[];
  edges: DashboardTechEdge[];
};

export async function fetchDashboardTechnologyZ4(opts?: {
  includeDisabled?: boolean;
  includeIsolated?: boolean;
}): Promise<DashboardTechnology> {
  const params = new URLSearchParams();
  if (opts?.includeDisabled) params.set("include_disabled", "1");
  if (opts?.includeIsolated) params.set("include_isolated", "1");

  const qs = params.toString();
  const url = qs ? `/api/dashboard/technology?${qs}` : "/api/dashboard/technology";

  const res = await fetch(url);
  if (!res.ok) {
    throw new Error(`dashboard_technology_http_${res.status}`);
  }
  return (await res.json()) as DashboardTechnology;
}
