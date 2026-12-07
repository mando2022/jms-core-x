export type LicenseStatus = {
  state: string;
  enforcement_enabled: boolean;
  can_execute: boolean;
  warning?: boolean;
  reason?: string;
  host_id?: string;
  fingerprint_version?: number;
  license_id?: string;
  plan?: string;
  trial?: boolean;
  license_expires_at?: string;
  lease_expires_at?: string;
  last_verified_at?: string;
  offline_remaining_seconds?: number;
  server_configured?: boolean;
  last_error?: string;
};

type LicenseMutationResponse = {
  ok: boolean;
  error?: string;
  license?: LicenseStatus;
};

async function readJson<T>(res: Response): Promise<T> {
  const text = await res.text();
  let body: any = {};
  try { body = text ? JSON.parse(text) : {}; } catch { body = { error: text || `HTTP ${res.status}` }; }
  if (!res.ok) throw new Error(body?.error || `HTTP ${res.status}`);
  return body as T;
}

export async function getLicenseStatus(): Promise<LicenseStatus> {
  const res = await fetch("/api/license/status", { method: "GET", credentials: "same-origin", cache: "no-store" });
  return readJson<LicenseStatus>(res);
}

export async function activateLicense(activationCode: string): Promise<LicenseStatus> {
  const res = await fetch("/api/license/activate", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ activation_code: activationCode.trim() }),
  });
  const body = await readJson<LicenseMutationResponse>(res);
  if (!body.license) throw new Error("License server returned no status");
  return body.license;
}

export async function refreshLicense(): Promise<LicenseStatus> {
  const res = await fetch("/api/license/refresh", { method: "POST", credentials: "same-origin" });
  const body = await readJson<LicenseMutationResponse>(res);
  if (!body.license) throw new Error("License server returned no status");
  return body.license;
}
