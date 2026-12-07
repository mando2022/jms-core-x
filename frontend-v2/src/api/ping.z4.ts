// frontend-v2/src/api/ping.z4.ts

import type { PingDebugInfo } from "../models/PingDebug";
import type { SmartPingProfileResponse } from "../models/PingSettings";

export async function fetchPingDebug(): Promise<PingDebugInfo[]> {
  const res = await fetch("/api/ping/debug/scheduler");
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export async function fetchPingProfile(): Promise<SmartPingProfileResponse> {
  const res = await fetch("/api/ping/profile");
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}
export async function patchPingRole(role: string, patch: Record<string, any>): Promise<void> {
  const res = await fetch("/api/ping/profile/role", {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ role, patch }),
  });
    if (!res.ok) throw new Error(await res.text());
}

export async function resetPingRole(role: string): Promise<void> {
  const res = await fetch("/api/ping/profile/role/reset", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ role }),
  });
    if (!res.ok) throw new Error(await res.text());
}

export async function addPingRole(role: string, copyFrom?: string): Promise<void> {
  const res = await fetch("/api/ping/profile/role/add", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ role, copyFrom: copyFrom ?? "" }),
  });
  if (!res.ok) throw new Error(await res.text());
}

export async function deletePingRole(role: string): Promise<void> {
  const res = await fetch("/api/ping/profile/role/delete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ role }),
  });
  if (!res.ok) throw new Error(await res.text());
}

export type PingSettingsResponse = {
  mode: string;
  profile: any;
  updatedAt: string;
  use_role_intervals: boolean;
  engine_startup_mode?: "autostart" | "manual" | "disabled";
};

export type PingEngineStatus = {
  running: boolean;
  mode: string;
  uptimeSeconds: number;
  lastProfileUpdate: string;
};

export type PingHealthSummaryRow = {
  deviceId: string;
  state: string;
  updatedAt: string;
  // Optional extended fields (server may include them)
  lastSampleAt?: string;
  lastSuccessAt?: string;
  lastLatency?: number;
  avgLatency?: number;
  lossRate?: number;
  confidence?: number;
  role?: string;
  groupId?: string;
};

export type PingLiveOnceResponse = {
  deviceId: string;
  success: boolean;
  latencyMs?: number;
  error?: string;
  at: string;
};

export async function pingLiveOnce(deviceId: string, ip?: string): Promise<PingLiveOnceResponse> {
  const res = await fetch("/api/ping/live/once", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ deviceId, ip: ip ?? "" }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export async function fetchPingHealthSummary(): Promise<PingHealthSummaryRow[]> {
  const res = await fetch("/api/ping/health/summary");
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  return Array.isArray(json) ? (json as PingHealthSummaryRow[]) : [];
}

export async function fetchPingStatus(): Promise<PingEngineStatus> {
  const res = await fetch("/api/ping/status");
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export async function startPingEngine(): Promise<void> {
  const res = await fetch("/api/ping/start", { method: "POST" });
  if (!res.ok) throw new Error(await res.text());
}

export async function stopPingEngine(): Promise<void> {
  const res = await fetch("/api/ping/stop", { method: "POST" });
  if (!res.ok) throw new Error(await res.text());
}

export async function fetchPingSettings(): Promise<PingSettingsResponse> {
  const res = await fetch("/api/ping/settings");
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export async function savePingSettings(body: Record<string, any>): Promise<void> {
  const res = await fetch("/api/ping/settings", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw new Error(await res.text());
}

// ----------------------
// Samples (last 24h by default)
// GET /api/ping/samples?deviceId=...
// ----------------------

export type PingSample = {
  at: string;
  probe: string;
  success: boolean;
  latencyMs: number;
  error?: string;
};

export async function fetchPingSamples(deviceId: string, fromRfc3339?: string): Promise<PingSample[]> {
  const qs = new URLSearchParams({ deviceId });
  if (fromRfc3339) qs.set("from", fromRfc3339);
  const res = await fetch(`/api/ping/samples?${qs.toString()}`);
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  return Array.isArray(json) ? (json as PingSample[]) : [];
}

export type PingPolicyRow = {
  id: string;
  name: string;
  interval_ms: number;
  priority: string;
  probe_json: string;
  is_default: boolean;
};

export async function fetchPingPolicies(): Promise<PingPolicyRow[]> {
  const res = await fetch('/api/ping/policies');
  if (!res.ok) throw new Error(await res.text());
  const json = await res.json();
  return Array.isArray(json) ? (json as PingPolicyRow[]) : [];
}

export async function patchPingPolicy(id: string, probeJSON: string): Promise<void> {
  const res = await fetch('/api/ping/policies', {
    method: 'PATCH',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id, probe_json: probeJSON }),
  });
  if (!res.ok) throw new Error(await res.text());
}
