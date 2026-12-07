import type { UiDevice } from "../../models/UiDevice";
import { buildStableId, normalizeIp, normalizeMac, pickString } from "./normalize";

type UbntZ4Station = {
  mac: string;
  ip: string;
  name: string;
  signal: number;
  ccq: number;
  rx: number;
  tx: number;
  uptime: number;
  iface: string;
  device: string;
};

export function fromUbntDeviceZ4(raw: unknown): UiDevice {
  const s = (raw ?? {}) as Partial<UbntZ4Station>;

  const mac = normalizeMac(s.mac);
  const ip  = normalizeIp(s.ip);

  const displayName = pickString(s.name) ?? ip ?? mac ?? "UBNT station";

  return {
    id: buildStableId(mac, ip),
    mac,
    ip,
    displayName,

    source: "ubnt",
    trusted: false,

    type: "ubnt",
    model: pickString(s.device),
    iface: s.iface,

    lastSeenAt:
      typeof s.uptime === "number"
        ? Date.now() - s.uptime * 1000
        : undefined,

    raw,
  };
}
