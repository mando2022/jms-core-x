export type SupportOperationID = "connect" | "diagnose" | "configure_bridge_mac" | "configure_factory_mac" | "reboot" | "replace_bridge_mac" | "replace_factory_mac" | "replace_g500_base_mac";
export type SupportOperation = { id: SupportOperationID; name: string; family: string; description: string; requires_session: boolean; changes_device: boolean };
export type SupportProbe = { board: string; model: string; version: string; target: string; bridge_section: string; configured_mac: string; runtime_mac: string; network_hash: string; software_eligible: boolean; reason: string; ips?: string[]; interface_macs?: string[]; wifi_macs?: string[]; factory_sha256?: string; factory_base_mac?: string; factory_wan_mac?: string; permanent_eligible?: boolean; permanent_reason?: string; candidate_mac?: string; case_id?: string };
export type SupportTarget = { mac: string; ip: string; name: string; location: string; firmware: string; descendants: number; topology_known: boolean; available: boolean; reason: string; hash: string };
export type SupportCase = { id: string; kind: string; mac: string; name: string; ip: string; observed_mac: string; state: string; reviewed: boolean; detail: string; first_seen: string; last_seen: string };
export type SupportJob = { id: string; actor: string; operation: string; mac: string; name: string; ip: string; state: string; detail: string; evidence: { probe?: SupportProbe; managed_mac?: string; ssh_host_key_sha256?: string; verification_job_id?: string; backup_available?: boolean; requested_mac?: string; flash_readback_verified?: boolean; factory_reset_requested?: boolean }; created_at: string; completed_at: string; snapshot_hash: string };
export type SupportOverview = { actor: string; operations: SupportOperation[]; targets: SupportTarget[]; cases: SupportCase[]; jobs: SupportJob[]; active_cases: number; capture_dropped: number; profiles: { id: string; name: string; available: boolean; description: string }[] };

export async function supportRequest<T>(path: string, body?: unknown, signal?: AbortSignal, timeoutMs = body ? 20000 : 10000): Promise<T> {
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let abortListener: (() => void) | undefined;
  const deadline = new Promise<never>((_, reject) => {
    const abort = () => { controller.abort(); reject(new DOMException("Request cancelled", "AbortError")); };
    abortListener = abort;
    if (signal?.aborted) abort();
    else signal?.addEventListener("abort", abort, { once: true });
    timer = setTimeout(() => {
      controller.abort();
      reject(new Error(body ? "No response to the maintenance request. It may already have been queued; refresh its status before retrying. No automatic retry was sent." : "Maintenance status update timed out. The device operation may still be running; use Refresh to retrieve its result."));
    }, timeoutMs);
  });
  try {
    return await Promise.race([deadline, (async () => {
      const response = await fetch(`/api/maintenance/${path}`, { method: body ? "POST" : "GET", headers: body ? { "Content-Type": "application/json" } : undefined, body: body ? JSON.stringify(body) : undefined, signal: controller.signal });
      if (!response.ok) throw new Error((await response.text()).slice(0, 500) || `Request failed (${response.status})`);
      return response.json() as Promise<T>;
    })()]);
  } finally {
    clearTimeout(timer);
    if (abortListener) signal?.removeEventListener("abort", abortListener);
  }
}
export const fetchSupportOverview = (signal?: AbortSignal) => supportRequest<SupportOverview>("overview", undefined, signal);
export const reviewSupportCase = (id: string) => supportRequest<{ ok: boolean }>("review", { id });
export const startSupportJob = (input: { mac: string; operation: "connect" | "diagnose" | "verify" | "configure_bridge_mac" | "configure_factory_mac" | "reboot" | "replace_bridge_mac" | "replace_factory_mac" | "replace_g500_base_mac"; verification_job_id?: string; case_id?: string; expected_hash: string; request_key: string; confirm_mac?: string; requested_mac?: string; confirm_factory_reset?: boolean }) => supportRequest<{ ok: boolean; job_id: string }>("start", input);
export const fetchSupportJob = (id: string, signal?: AbortSignal) => supportRequest<{ job: SupportJob }>(`job?job_id=${encodeURIComponent(id)}`, undefined, signal).then(result => result.job);
export type SupportObservation = { mac: string; ip: string; source_ip: string; protocol: string; interface: string; vlan: string; source_mac: string; chassis: string; port: string; name: string; seen: string };
export const fetchSupportEvidence = (mac: string, signal?: AbortSignal) => supportRequest<{ observations: SupportObservation[] }>(`evidence?mac=${encodeURIComponent(mac)}`, undefined, signal);

export function supportDiagnosticPlan(target: SupportTarget | undefined, jobs: SupportJob[], now = Date.now()) {
  const job = target ? jobs.find(j => j.mac === target.mac && j.operation === "diagnose" && j.state === "succeeded") : undefined;
  const age = job ? now - Date.parse(job.completed_at) : Infinity;
  const fresh = !!job && age >= 0 && age < 5 * 60 * 1000 && job.snapshot_hash === target?.hash;
  return { job, probe: job?.evidence.probe, fresh };
}

export const fetchSupportSummary = (signal?: AbortSignal) => supportRequest<{ active_cases: number; affected_devices: number }>("summary", undefined, signal);

export function supportDeviceURL(ip: string): string | null {
  const parts = ip.trim().split(".");
  if (parts.length !== 4 || parts.some(part => !/^\d{1,3}$/.test(part) || Number(part) > 255)) return null;
  return `http://${parts.map(Number).join(".")}/`;
}

export function supportVerificationPlan(target: SupportTarget | undefined, jobs: SupportJob[], now = Date.now(), actor?: string) {
  const job = target ? jobs.find(j => j.mac === target.mac && (j.operation === "connect" || j.operation === "verify") && (!actor || j.actor === actor)) : undefined;
  const age = job ? now - Date.parse(job.completed_at) : Infinity;
  const fresh = !!job && job.state === "succeeded" && age >= 0 && age < 5 * 60 * 1000 && job.snapshot_hash === target?.hash && !!job.evidence.ssh_host_key_sha256 && (job.operation === "connect" || !!job.evidence.probe?.wifi_macs?.length);
  return { job, probe: job?.evidence.probe, fresh };
}
export const supportBackupURL = (id: string) => `/api/maintenance/backup?job_id=${encodeURIComponent(id)}`;
// getRandomValues also works where randomUUID is unavailable (for example LAN HTTP).
// This key identifies a request; it is not an authentication credential.
export function createSupportRequestKey(source: Pick<Crypto, "getRandomValues"> & Partial<Pick<Crypto, "randomUUID">> = globalThis.crypto): string {
  if (typeof source?.randomUUID === "function") return source.randomUUID();
  if (typeof source?.getRandomValues !== "function") throw new Error("Unable to create a maintenance request key; browser randomness is unavailable.");
  const bytes = source.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

export function supportOperationReady(operation: SupportOperation, available: boolean, busy: boolean, fresh: boolean, admin: boolean): boolean {
 return admin && available && !busy && (!operation.requires_session || fresh);
}

export function manualMACOperation(operation: string): boolean {
 return ["replace_bridge_mac", "replace_factory_mac", "replace_g500_base_mac"].includes(operation);
}
export function replacementMACPreview(operation: string, input: string): string[] {
 const normalized = input.trim().toLowerCase().replaceAll("-", ":");
 if (!/^[0-9a-f]{2}(:[0-9a-f]{2}){5}$/.test(normalized)) return [];
 const bytes = normalized.split(":").map(x => parseInt(x, 16));
 const count = operation === "replace_g500_base_mac" ? 5 : operation === "replace_factory_mac" ? 2 : 1;
 const result: string[] = [];
 for (let n = 0; n < count; n++) {
  if ((bytes[0] & 1) || bytes.every(b => b === 0)) return [];
  result.push(bytes.map(b => b.toString(16).padStart(2, "0")).join(":"));
  if (n + 1 < count) for (let i = 5; i >= 0; i--) { bytes[i] = (bytes[i] + 1) & 255; if (bytes[i]) break; }
 }
 return result;
}
