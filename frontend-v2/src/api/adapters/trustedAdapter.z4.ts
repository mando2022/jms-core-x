import type { UiDevice } from "../../models/UiDevice";
import type { UiGroup } from "../../models/UiGroup";
import {
  buildStableId,
  normalizeIp,
  normalizeMac,
  pickString,
} from "./normalize";
const PRIORITY_SCORE: Record<string, number> = { LOW: 1, NORMAL: 2, HIGH: 3 };

function pickPrimaryGroupNameFromAny(groupsAny: unknown): string {
  if (!Array.isArray(groupsAny) || groupsAny.length === 0) return "";

  // Expect backend group object: { id, name, color, description, priority, kind }
  const list = groupsAny
    .map((g) => ({
      name: typeof (g as any)?.name === "string" ? (g as any).name : "",
      priority: typeof (g as any)?.priority === "string" ? (g as any).priority : "NORMAL",
    }))
    .filter((x) => x.name);

  if (list.length === 0) return "";

  list.sort((a, b) => {
    const pa = PRIORITY_SCORE[a.priority] ?? 2;
    const pb = PRIORITY_SCORE[b.priority] ?? 2;
    if (pa !== pb) return pb - pa; // higher first
    return a.name.localeCompare(b.name);
  });

  return list[0].name;
}

/**
 * Trusted device shape as returned by z4 backend
 * NOTE:
 * - backend uses `ip`
 * - backend uses `dtype` (not `type`)
 */
type TrustedZ4 = {
  mac?: string;
  ip?: string;
  ipv4?: string
  hostname?: string;
  vendor?: string;
  dtype?: string;
  group?: string;
  comment?: string;

  // backend multi-group fields (read-only in Phase 1)
  groups?: unknown[];
  effective_priority?: string;
};

function normalizeUiGroups(groupsAny: unknown): UiGroup[] {
  if (!Array.isArray(groupsAny)) return [];
  return groupsAny
    .map((g) => {
      const id = typeof (g as any)?.id === "string" ? (g as any).id : "";
      const name = typeof (g as any)?.name === "string" ? (g as any).name : "";
      const color = typeof (g as any)?.color === "string" ? (g as any).color : "";
      const description = typeof (g as any)?.description === "string" ? (g as any).description : undefined;
      const priority = typeof (g as any)?.priority === "string" ? (g as any).priority : undefined;
      if (!id || !name || !color) return null;
      return { id, name, color, description, priority } as UiGroup;
    })
    .filter((x): x is UiGroup => !!x);
}

export function fromTrustedItemZ4(t: TrustedZ4): UiDevice {
  const mac = normalizeMac(t.mac);
  const ip = normalizeIp(t.ip ?? t.ipv4);

  const id = buildStableId(mac, ip);
  const displayName = pickString((t as any).name, t.hostname, mac, ip) || "unknown";

  const raw = t;

  return {
    id,

    mac,
    ip,

    displayName,
    hostname: pickString(t.hostname),

    vendor: pickString(t.vendor),

    source: "trusted",
    trusted: true,

    // ✅ mapping confirmed from backend
    type: pickString(t.dtype),

    // Legacy single-group (kept)
        groupName: pickString(pickPrimaryGroupNameFromAny(t.groups), t.group),
    comment: pickString(t.comment),

    /**
     * Phase 1: passthrough only (no behavior change)
     * Mirrors backend fields when present
     */
    groups: normalizeUiGroups(t.groups),
    effectivePriority: pickString(t.effective_priority),

    raw,
  };
}
