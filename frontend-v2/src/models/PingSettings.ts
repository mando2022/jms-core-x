// frontend-v2/src/models/PingSettings.ts

export type PingMode = "smart" | "manual" | string;

export interface GlobalPingLimits {
  MaxProbesPerSecond: number;
  MaxConcurrency: number;
  TimeoutMs: number;
}

export interface RolePingSettings {
  IntervalSeconds: number;
  OfflineAfter: number;
  RecoverAfter: number;
  BurstOnFail: boolean;
  BurstCount: number;

  // Phase 6 (RTT)
  ProbesPerCycle?: number;
  LatencyGoodMaxMs?: number;
  LatencyWarnMaxMs?: number;
  LatencyDangerMaxMs?: number;
  LossGoodMaxPct?: number;
  LossWarnMaxPct?: number;
  LossDangerMaxPct?: number;
}

// Backend SmartPingProfile.Groups is NOT role settings. Keep minimal to avoid type confusion.
export interface GroupPingSettings {
  Priority: string;
  CapRPS: number;
}

export interface SmartPingProfileResponse {
  mode: PingMode;
  managedBy: string;
  updatedAt: string;

  global: GlobalPingLimits;
  byRole: Record<string, RolePingSettings>;
  groups: Record<string, GroupPingSettings>;
}
