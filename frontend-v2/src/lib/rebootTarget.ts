import type {RebootTargetSelector} from "../api/deviceActions";

export function matchesEveryRebootGroup(target: RebootTargetSelector | undefined, membership: (kind: "location" | "role" | "firmware" | "tag") => string[]): boolean {
  const normalize = (id: string) => id.trim().toLowerCase();
  const categories = ["location", "role", "firmware", "tag"] as const;
  return categories.every(kind => {
    const selected = target?.[`${kind}_group_ids`] || [];
    const ids = new Set(membership(kind).map(normalize));
    return selected.every(id => ids.has(normalize(id)));
  });
}

// Undefined is the explicit Reboot All scope; an empty group selection is never All.
export function hasRebootGroups(target?: RebootTargetSelector): boolean {
  return ["location", "role", "firmware", "tag"].some(kind =>
    (target?.[`${kind}_group_ids` as keyof RebootTargetSelector] || []).some(id => id.trim() !== ""));
}
export function matchesRebootScope(target: RebootTargetSelector | undefined, membership: (kind: "location" | "role" | "firmware" | "tag") => string[]): boolean {
  return target === undefined || (hasRebootGroups(target) && matchesEveryRebootGroup(target, membership));
}
export function canStartRebootPreflight(preflight: {ready: number; not_ready: number} | null, readyOnly: boolean): boolean {
  return !!preflight && preflight.ready > 0 && (readyOnly || preflight.not_ready === 0);
}
