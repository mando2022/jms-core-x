import type { UiDevice } from "../models/UiDevice";
import { fromLldpDeviceZ4 } from "./adapters/deviceAdapter.z4";
import { fromTrustedItemZ4 } from "./adapters/trustedAdapter.z4";
import { fromUbntDeviceZ4 } from "./adapters/ubntAdapter.z4";

type TrustedRaw = any;
type LldpResp = { devices?: any[] };
type UbntResp = { devices?: any[] } | any[];

export type GroupStat = {
  group: string;
  total: number;
  online: number;
  offline: number;
  unknown: number;
};

export type DashboardModel = {
  trustedTotal: number;
  trustedOnline: number;
  trustedOffline: number;
  trustedUnknown: number;

  detectedCount: number; // discovered only (not added)
  groups: GroupStat[];
};

function isArray(x: any): x is any[] {
  return Array.isArray(x);
}

/**
 * ملاحظة مهمة:
 * - z4 trusted/list ما فيهش online/offline رسمي.
 * - لذلك نحدد حالة trusted عبر “ظهور MAC” في الاكتشاف (LLDP/UBNT).
 * - إذا MAC trusted ظهر في LLDP/UBNT => Online
 * - إذا لم يظهر => Offline (مبدئيًا) أو Unknown حسب قرارك لاحقًا.
 */
export async function fetchDashboardModelZ4(): Promise<DashboardModel> {
  // 1) Trusted
  const tJson: TrustedRaw[] = await fetch("/api/trusted/list").then(r => r.json());
  const trusted = (isArray(tJson) ? tJson : []).map(fromTrustedItemZ4);

  // 2) LLDP
  const dJson: LldpResp = await fetch("/api/devices").then(r => r.json());
  const lldp = (isArray(dJson?.devices) ? dJson.devices : []).map(fromLldpDeviceZ4);

  // 3) UBNT (يرجع object {devices: []})
  const uJson: UbntResp = await fetch("/api/ubnt-devices").then(r => r.json());
  const ubntRaw = isArray(uJson) ? uJson : isArray((uJson as any)?.devices) ? (uJson as any).devices : [];
  const ubnt = ubntRaw.map(fromUbntDeviceZ4);

  // ====== حساب Online/Offline للـ Trusted عبر ظهور MAC ======
  const seenMac = new Set<string>();
  for (const x of [...lldp, ...ubnt]) {
    if (x.mac) seenMac.add(x.mac);
  }

  const trustedOnlineList: UiDevice[] = [];
  const trustedOfflineList: UiDevice[] = [];
  const trustedUnknownList: UiDevice[] = [];

  for (const t of trusted) {
    if (!t.mac) {
      trustedUnknownList.push(t);
      continue;
    }
    if (seenMac.has(t.mac)) trustedOnlineList.push(t);
    else trustedOfflineList.push(t);
  }

  // ====== Detected not added ======
  const trustedMac = new Set(trusted.filter(t => t.mac).map(t => t.mac!));
  const detectedAll = [...lldp, ...ubnt].filter(d => d.mac && !trustedMac.has(d.mac));

  // ====== Groups stats (من Trusted فقط) ======
  const groupMap = new Map<string, { total: number; online: number; offline: number; unknown: number }>();

  function bump(group: string, field: "total" | "online" | "offline" | "unknown") {
    const key = group || "ungrouped";
    const g = groupMap.get(key) ?? { total: 0, online: 0, offline: 0, unknown: 0 };
    g[field] += 1;
    groupMap.set(key, g);
  }

  // total per group
  for (const t of trusted) bump(t.groupName || "ungrouped", "total");
  // online/offline/unknown per group
  for (const t of trustedOnlineList) bump(t.groupName || "ungrouped", "online");
  for (const t of trustedOfflineList) bump(t.groupName || "ungrouped", "offline");
  for (const t of trustedUnknownList) bump(t.groupName || "ungrouped", "unknown");

  const groups: GroupStat[] = Array.from(groupMap.entries())
    .map(([group, v]) => ({ group, ...v }))
    .sort((a, b) => b.offline - a.offline || b.total - a.total);

  return {
    trustedTotal: trusted.length,
    trustedOnline: trustedOnlineList.length,
    trustedOffline: trustedOfflineList.length,
    trustedUnknown: trustedUnknownList.length,
    detectedCount: detectedAll.length,
    groups,
  };
}
