export type GroupTypeZ4 = "role" | "firmware" | "location" | "tag";

// Backward-compatible type aliases used across the UI.
export type GroupType = GroupTypeZ4;

export type GroupZ4 = {
  id: string;
  name: string;
  color: string;
  description?: string;
  priority?: string;

  // Backend-aligned fields (G1)
  group_type?: GroupTypeZ4;
  role_id?: string | null;
  policy_id?: string | null;
};

// Backward-compatible type alias used across the UI.
export type Group = GroupZ4;

/**
 * G2 – normalize payload before sending to backend
 * Enforces backend rules without touching UI
 */
function normalizeGroupPayload(
  g: Partial<GroupZ4>
): Partial<GroupZ4> {
  const out: Partial<GroupZ4> = { ...g };

  if (out.group_type !== "role") {
    delete out.role_id;
    delete out.policy_id;
  } else {
    if (!out.role_id || out.role_id === "") {
      throw new Error(
        "role_id is required when group_type is 'role'"
      );
    }
  }
  return out;
}

export async function fetchGroupsZ4(): Promise<GroupZ4[]> {
  const r = await fetch("/api/groups/list");
  if (!r.ok) {
    const t = await r.text();
    throw new Error(t);
  }
  return (await r.json()) as GroupZ4[];
}

export async function addGroupZ4(g: {
  name: string;
  color: string;
  description?: string;
  priority?: string;

  // Backend-aligned fields (G1)
  group_type?: GroupTypeZ4;
  role_id?: string | null;
  policy_id?: string | null;
}): Promise<GroupZ4> {
  const r = await fetch("/api/groups/add", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(normalizeGroupPayload(g)),
  });
  if (!r.ok) throw new Error((await r.text()) || r.statusText);
  return (await r.json()) as GroupZ4;
}

export async function updateGroupZ4(g: GroupZ4): Promise<void> {
  const r = await fetch("/api/groups/update", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(normalizeGroupPayload(g)),
  });
  if (!r.ok) throw new Error((await r.text()) || r.statusText);
}

export async function deleteGroupZ4(id: string) {
  const response = await fetch("/api/groups/delete", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id }),
  });
  if (!response.ok) {
    if (response.headers.get("content-type")?.includes("application/json")) {
      const body = await response.json() as { error?: string };
      throw new Error(body.error || response.statusText);
    }
    throw new Error((await response.text()) || response.statusText);
  }
}
