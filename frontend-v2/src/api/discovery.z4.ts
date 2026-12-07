export type DiscoveryNetwork = {
  cidr: string;
  label: string;
  auto?: boolean;
};

export type DiscoveryScanPayload =
  | { cidr: string }
  | { start_ip: string; end_ip: string };

export type DiscoveryFingerprintEvidence = {
  source: string;
  kind: string;
  value: string;
  candidate?: string;
  weight?: number;
};

export type DiscoveryFingerprintService = {
  protocol: string;
  port: number;
  state: string;
  detail?: string;
};

export type DiscoveryScanDevice = {
  ip: string;
  mac?: string;
  type?: string;
  vendor?: string;
  family?: string;
  model?: string;
  firmware?: string;
  confidence?: number;
  trusted?: boolean;
  sources?: string[];
  evidence?: DiscoveryFingerprintEvidence[];
  services?: DiscoveryFingerprintService[];
  fingerprint_version?: number;
};

export async function fetchDiscoveryNetworksZ4(): Promise<DiscoveryNetwork[]> {
  const res = await fetch("/api/discovery/networks");
  if (!res.ok) throw new Error("Failed to load discovery networks");
  const json = await res.json();
  return Array.isArray(json) ? json : [];
}

export async function runDiscoveryScanZ4(
  payload: DiscoveryScanPayload
): Promise<DiscoveryScanDevice[]> {
  const res = await fetch("/api/discovery/scan", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });

  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || "Discovery scan failed");
  }

  const json = await res.json();
  return Array.isArray(json) ? json : [];
}
