import type { GroupActionCapability, RebootCapability } from "../api/deviceActions";

export function presetRebootTransport(cap: GroupActionCapability) {
  const method = cap.methods.find(m => m.enabled);
  return method?.type === "adapter" && method.transport ? method.transport : "https";
}

// The backend evaluates the chosen firmware's authentication policy. Older
// servers retain the existing username/password availability behavior.
export function rebootAccess(cap: RebootCapability | null) {
  const ready = cap?.credentials_ready ?? Boolean(cap?.credential?.username_available && cap?.credential?.password_available);
  return {
    ready,
    needsUsername: !ready && !cap?.credential?.username_available,
    needsPassword: !ready && !cap?.credential?.password_available,
    transport: cap?.management_transport || cap?.credential?.transport || "https",
  };
}
