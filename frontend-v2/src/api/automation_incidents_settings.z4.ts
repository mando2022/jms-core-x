export type AutoIncidentsSettings = {
  auto_create_enabled: boolean;
  auto_resolve_enabled: boolean;
  auto_create_critical_minutes: number;
  auto_min_open_minutes: number;
  auto_eval_interval_seconds: number;

  // Phase 4.3 flap protection (OFF by default)
  flap_cooldown_enabled: boolean;
  flap_debounce_enabled: boolean;
  cooldown_after_resolve_minutes: number;
  debounce_minutes: number;
};

export async function fetchAutoIncidentsSettings(): Promise<{ ok: boolean; settings: AutoIncidentsSettings }> {
  const res = await fetch("/api/automation/incidents/settings");
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function saveAutoIncidentsSettings(patch: Partial<AutoIncidentsSettings>): Promise<{ ok: boolean; settings: AutoIncidentsSettings }> {
  const res = await fetch("/api/automation/incidents/settings", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(patch),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}
