export function normalizeMac(input?: unknown): string | undefined {
  if (!input) return undefined;
  const s = String(input).trim().toLowerCase();
  if (!s) return undefined;
  const cleaned = s.replace(/-/g, ":");
  if (!/^([0-9a-f]{2}:){5}[0-9a-f]{2}$/.test(cleaned)) return undefined;
  return cleaned;
}

export function normalizeIp(input?: unknown): string | undefined {
  if (!input) return undefined;
  const s = String(input).trim();
  if (!s) return undefined;

  // IPv4 validation (aligns with backend net.ParseIP + no ':')
  // - Reject IPv6
  // - Require 4 octets 0..255
  const parts = s.split(".");
  if (parts.length !== 4) return undefined;
  for (const p of parts) {
    if (!/^[0-9]{1,3}$/.test(p)) return undefined;
    const n = Number(p);
    if (!Number.isFinite(n) || n < 0 || n > 255) return undefined;
  }
  return parts.join(".");
}

export function pickString(...vals: unknown[]): string | undefined {
  for (const v of vals) {
    if (typeof v === "string") {
      const t = v.trim();
      if (t) return t;
    }
  }
  return undefined;
}

export function buildStableId(mac?: string, ip?: string): string {
  if (mac) return `mac:${mac}`;
  if (ip) return `ip:${ip}`;
  return `anon:${Math.random().toString(16).slice(2)}`;
}
