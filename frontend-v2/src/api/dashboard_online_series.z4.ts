export type OnlineSeriesPoint = {
  at: string; // RFC3339
  online: number;
};

export type DashboardOnlineSeries = {
  ok: boolean;
  from: string;
  to: string;
  step_sec: number;
  total_devices: number;
  points: OnlineSeriesPoint[];
  note?: string;
};

export async function fetchDashboardOnlineSeriesZ4(opts?: {
  hours?: number;
  step_min?: number;
}): Promise<DashboardOnlineSeries> {
  const hours = typeof opts?.hours === "number" ? opts!.hours : 24;
  const step = typeof opts?.step_min === "number" ? opts!.step_min : 5;
  const qs = `?hours=${encodeURIComponent(hours)}&step_min=${encodeURIComponent(step)}`;
  return fetch(`/api/dashboard/online_series${qs}`).then((r) => r.json());
}
