import type { UiDevice } from "../../models/UiDevice";
import { buildStableId, normalizeIp, normalizeMac, pickString } from "./normalize";

type AnnouncedDeviceZ4 = {
  mac?: string;
  ipv4?: string;
  ipv6?: string;
  hostname?: string;
  desc?: string;
  port?: string;
  type?: string;
  vendor?: string;
  model?: string;
  platform?: string;
  version?: string;
  firmware?: string;
  ssid?: string;
  capabilities?: string;
  chassis_id?: string;
  protocols?: string[];
  loop_status?: string;
  loop_detail?: string;
  last_seen?: string;
  iface?: string;
  extra?: Record<string, unknown>;
};

export function fromAnnouncedDeviceZ4(raw: unknown): UiDevice {
  const d = (raw ?? {}) as AnnouncedDeviceZ4;
  const mac = normalizeMac(d.mac);
  const ip = normalizeIp(d.ipv4);
  const protocols = Array.isArray(d.protocols)
    ? d.protocols.map((x) => String(x).toUpperCase()).filter(Boolean)
    : [];
  const hostname = pickString(d.hostname);
  const displayName = hostname ?? pickString(d.model) ?? ip ?? mac ?? "Unbound discovery observation";

  return {
    id: buildStableId(mac, ip) + ":" + protocols.join("+").toLowerCase(),
    mac,
    ip,
    displayName,
    hostname,
    vendor: pickString(d.vendor),
    type: pickString(d.type),
    model: pickString(d.model),
    platform: pickString(d.platform),
    version: pickString(d.version),
    firmware: pickString(d.firmware),
    source: protocols.length === 1 ? protocols[0].toLowerCase() as UiDevice["source"] : "multi",
    sources: protocols,
    trusted: false,
    iface: pickString(d.iface),
    desc: pickString(d.desc),
    port: pickString(d.port),
    capabilities: pickString(d.capabilities),
    loopStatus: pickString(d.loop_status),
    loopDetail: pickString(d.loop_detail),
    lastSeenText: pickString(d.last_seen),
    raw,
  };
}
