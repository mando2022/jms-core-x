export type Incident = {
  id: string;
  root_cause_key: string;
  title: string;
  severity: string;
  status: "open" | "ack" | "resolved" | string;
  created_at: string;
  updated_at: string;
  resolved_at?: string | null;
};

export type IncidentEvent = {
  id: string;
  incident_id: string;
  type: string;
  message: string;
  at: string;
};

export type IncidentEntity = {
  incident_id?: string;
  entity_type: "location" | "device" | string;
  entity_id: string;
  role: string;
};

export type CreateIncidentRequest = {
  root_cause_key: string;
  title: string;
  severity: string;
  entities: IncidentEntity[];
};

export async function createIncident(req: CreateIncidentRequest): Promise<{ ok: boolean; incident: Incident; created: boolean }>
{
  const res = await fetch("/api/incidents/create", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function fetchIncident(id: string): Promise<{ ok: boolean; incident: Incident; events: IncidentEvent[]; entities: IncidentEntity[] }>
{
  const res = await fetch(`/api/incidents/get?id=${encodeURIComponent(id)}`);
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function listIncidents(params?: { status?: string; limit?: number }): Promise<{ ok: boolean; items: Incident[] }>
{
  const status = params?.status ? `status=${encodeURIComponent(params.status)}` : "";
  const limit = typeof params?.limit === "number" ? `limit=${encodeURIComponent(String(params.limit))}` : "";
  const qs = [status, limit].filter(Boolean).join("&");
  const res = await fetch(`/api/incidents/list${qs ? `?${qs}` : ""}`);
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function ackIncident(id: string): Promise<{ ok: boolean; incident: Incident }>
{
  const res = await fetch("/api/incidents/ack", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id }),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function resolveIncident(id: string): Promise<{ ok: boolean; incident: Incident }>
{
  const res = await fetch("/api/incidents/resolve", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id }),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}

export async function commentIncident(id: string, message: string): Promise<{ ok: boolean; incident: Incident }>
{
  const res = await fetch("/api/incidents/comment", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id, message }),
  });
  if (!res.ok) throw new Error(`HTTP ${res.status}`);
  return res.json();
}
