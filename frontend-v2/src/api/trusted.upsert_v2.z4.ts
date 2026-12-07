import { setDeviceTopologyParent } from "./topology.z4";

type UpsertV2Req = {
  device: {
    mac: string;
    ipv4: string;
    name?: string;
    dtype?: string;
    comment?: string;
    group?: string; // legacy, kept for backward compatibility
  };
  memberships: Record<string, string[]>;
  topology?: {
    upstream_mac?: string;
    downstream_mac?: string;
  };
};

export async function upsertTrustedV2Z4(payload: UpsertV2Req) {
  const res = await fetch("/api/trusted/upsert_v2", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });

  const json = await res.json().catch(() => null);

  if (!res.ok) {
    // backend may still return plain text on errors in some routes
    const text = typeof json === "string" ? json : "";
    throw new Error(text || (json?.error ?? "Failed to upsert trusted device"));
  }

  if (json && json.ok === false) {
    if (json.error === "ip_conflict") {
      throw new Error(`IPv4 ${json.ipv4 || payload.device.ipv4} is already assigned to Managed device ${json.owner_mac || "(unknown)"}. No changes were saved.`);
    }
    throw new Error(json.error || "Failed to upsert trusted device");
  }

  if (Array.isArray(json?.warnings) && json.warnings.length > 0) {
    window.dispatchEvent(new CustomEvent("corex:warning", {
      detail: {
        source: "trusted_upsert_v2",
        warnings: json.warnings,
      },
    }));
  }

  return json;
}

// The inventory save is authoritative. If the optional parent operation fails,
// report that exact partial outcome instead of claiming the device was rejected.
export async function upsertTrustedWithParent(
  payload: UpsertV2Req,
  parent: { changed?: boolean; mac?: string },
) {
  const result = await upsertTrustedV2Z4(payload);
  if (parent.changed) {
    try {
      await setDeviceTopologyParent(payload.device.mac, parent.mac || "");
    } catch (e) {
      window.dispatchEvent(new CustomEvent("corex:warning", { detail: {
        source: "trusted_upsert_v2",
        warnings: [{ code: "topology_parent_not_applied", detail: `Device saved, but its parent connection was not saved: ${e instanceof Error ? e.message : String(e)}` }],
      }}));
    }
  }
  return result;
}
