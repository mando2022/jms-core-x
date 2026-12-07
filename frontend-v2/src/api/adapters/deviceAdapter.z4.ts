import type { UiDevice } from "../../models/UiDevice";
import { buildStableId, normalizeIp, normalizeMac, pickString } from "./normalize";

type LldpZ4Device = {
  mac: string;
  ipv4: string;
  hostname: string;
  desc: string;
  port: string;
  type: string;
  last_seen: string;
  iface: string;
  extra?: Record<string, any>;
};

export function fromLldpDeviceZ4(raw: unknown): UiDevice {
  const d = (raw ?? {}) as Partial<LldpZ4Device>;

  const mac = normalizeMac(d.mac);
  const ip  = normalizeIp(d.ipv4);

  const hostname = pickString(d.hostname);
  const displayName = hostname ?? ip ?? mac ?? "Unknown device";

  return {
    id: buildStableId(mac, ip),
    mac,
    ip,
    displayName,
    hostname,

    type: pickString(d.type),
    source: "lldp",
    trusted: false,

    iface: d.iface,
    desc: d.desc,
    port: d.port,
    lastSeenText: d.last_seen,

    raw,
  };
}
