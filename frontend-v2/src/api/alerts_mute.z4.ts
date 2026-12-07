// frontend-v2/src/api/alerts_mute.z4.ts

export type MuteResponse = {
  mac: string;
  mute_until: string;
};

export async function muteAlerts(mac: string, minutes: number): Promise<MuteResponse> {
  const res = await fetch("/api/alerts/mute", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac, minutes }),
  });
  if (!res.ok) {
    const t = await res.text();
    throw new Error(t || `HTTP ${res.status}`);
  }
  return (await res.json()) as MuteResponse;
}

export async function unmuteAlerts(mac: string): Promise<{ ok: boolean; mac: string }> {
  const res = await fetch("/api/alerts/unmute", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac }),
  });
  if (!res.ok) {
    const t = await res.text();
    throw new Error(t || `HTTP ${res.status}`);
  }
  return (await res.json()) as { ok: boolean; mac: string };
}

export type MuteMapResponse = {
  mutes: Record<string, string>; // mac -> mute_until (RFC3339)
};

export async function fetchMuteMap(): Promise<MuteMapResponse> {
  const res = await fetch("/api/alerts/mute/map", {
    method: "GET",
    headers: { "Accept": "application/json" },
  });
  if (!res.ok) {
    const t = await res.text();
    throw new Error(t || `HTTP ${res.status}`);
  }
  return (await res.json()) as MuteMapResponse;
}
