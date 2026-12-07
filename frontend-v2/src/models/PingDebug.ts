export type HealthState = "online" | "degraded" | "offline";

export interface PingDebugInfo {
  deviceId: string;
  role: string;
  groupId: string;
  parentId?: string;
  priority?: number;
  health: HealthState;
  nextIntervalMs: number;
  reasons: string[];
  nextRunAt: string;
}
