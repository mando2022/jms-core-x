export type AlertCandidate = {
  id: string;
  kind: "location" | "device" | string;
  entity_id: string;
  entity_name?: string;
  severity: "critical" | "major" | "minor" | "warning" | "info" | string;
  severity_rank: number;
  state: string;
  cause?: string;
  impact?: string;
  cause_device_id?: string;
  role?: string;
  group_ids?: string[];
  location_id?: string;
  data_age_sec?: number;
  state_age_sec?: number;
  count?: number;
  title: string;
  message: string;
  created_at: string;
  suppressed_bucket?: string;
  suppressed_reason?: string;
};

export type AlertReadinessSummary = {
  total: number;
  critical: number;
  major: number;
  minor: number;
  warning: number;
  info: number;
};

export type KindPolicy = {
  enabled: boolean;
  min_severity: "critical" | "major" | "minor" | "warning" | "info" | string;
};

export type AlertPolicies = {
  version: number;
  enabled: boolean;
  device: KindPolicy;
  location: KindPolicy;
  role_overrides?: Record<string, KindPolicy>;
  group_overrides?: Record<string, Record<string, KindPolicy>>;
  flap_min_seconds?: Record<string, number>;
};

export async function fetchAlertReadinessNow(): Promise<{ ok: boolean; candidates: AlertCandidate[]; summary: AlertReadinessSummary; groups?: AlertGroup[]; suppressed_waiting?: AlertCandidate[]; suppressed_policy?: AlertCandidate[] }>
{
  const res = await fetch("/api/alerts/readiness/now");
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function fetchAlertPolicies(): Promise<{ ok: boolean; policy: AlertPolicies }>
{
  const res = await fetch("/api/alerts/policies/get");
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function saveAlertPolicies(policy: AlertPolicies): Promise<{ ok: boolean; policy: AlertPolicies }>
{
  const res = await fetch("/api/alerts/policies/set", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ policy }),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function fetchAlertReadinessRules(): Promise<any> {
  const res = await fetch("/api/alerts/readiness/rules");
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}


export type AlertGroup = {
  key: string;
  grouping_basis?: "cause" | "location" | "entity" | "candidate" | string;
  root_kind?: "device" | "location" | "candidate" | string;
  root_entity_id?: string;
  severity: string;
  severity_rank: number;
  impact?: string;
  cause?: string;
  cause_device_id?: string;
  location_id?: string;
  count: number;
  title: string;
  message: string;
  candidates?: AlertCandidate[];
  branch?: BranchOutage;
};
import type { BranchOutage } from "./branchOutages";
