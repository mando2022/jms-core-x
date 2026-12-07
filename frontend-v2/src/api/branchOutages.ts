export type BranchDevice = {
  mac: string;
  name?: string;
  location_id?: string;
  parent_mac?: string;
  state: string;
  observed_at?: string;
};

export type BranchOutage = {
  root: BranchDevice;
  confirmed: BranchDevice[];
  expected: BranchDevice[];
  locations: string[];
};

export type BranchSnapshot = {
  branches: BranchOutage[];
  checked_at: string;
  freshness_seconds: number;
  monitoring_running: boolean;
};

export async function fetchBranchOutages(signal: AbortSignal): Promise<BranchSnapshot> {
  const response = await fetch("/api/topology/branch-outages", { signal, cache: "no-store" });
  if (!response.ok) throw new Error("Branch diagnostics could not load. Refresh to try again.");
  return response.json();
}

export function branchHref(device: BranchDevice) {
  const query = new URLSearchParams({ mac: device.mac });
  if (device.location_id) query.set("loc", device.location_id);
  return `/topology?${query}`;
}

export function branchMapHref(device: BranchDevice) {
  const query = new URLSearchParams({ tab: "technology", view: "geo", mac: device.mac });
  if (device.location_id) query.set("loc", device.location_id);
  return `/dashboard?${query}`;
}
