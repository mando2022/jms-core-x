import type { UiGroup } from "./UiGroup";

export type DeviceSource = "lldp" | "ubnt" | "mndp" | "cdp" | "ssdp" | "multi" | "trusted" | "manual" | "unknown";
export type DeviceStatus = "online" | "offline" | "attention" | "unknown";
export type MonitoringFreshness = "fresh" | "stale" | "unknown" | "error";

export interface UiDevice {
  id: string;

  mac?: string;
  ip?: string;

  displayName: string;
  hostname?: string;

  vendor?: string;
  type?: string;
  model?: string;
  platform?: string;
  version?: string;
  firmware?: string;
  capabilities?: string;
  sources?: string[];
  loopStatus?: string;
  loopDetail?: string;

  source: DeviceSource;
  trusted: boolean;

  groupId?: string;
  groupName?: string;
  comment?: string;

  /**
   * Multi-group support (read-only in Phase 1)
   * Mirrors backend `groups[]` when available via adapters.
   */
  groups?: UiGroup[];

  /**
   * Effective priority calculated by backend (read-only in Phase 1)
   */
  effectivePriority?: string;

  iface?: string;
  desc?: string;
  port?: string;

  lastSeenAt?: number;
  lastSeenText?: string;

  status?: DeviceStatus;
  monitorState?: MonitoringFreshness;
  monitorUpdatedAt?: number;
  monitorLastSampleAt?: number;

  rttMs?: number;
  rttLevel?: "good" | "warn" | "danger" | "critical";

  raw: unknown;
}
