export async function replaceTrustedMembershipsZ4(input: {
  mac: string;
  kind: string;
  group_ids: string[];
}) {
  const res = await fetch("/api/trusted/memberships/replace", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(input),
  });

  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || "Failed to replace trusted memberships");
  }

  // backend returns { ok: true } or { ok:false, error }
  const json = await res.json().catch(() => null);
  if (json && json.ok === false) {
    throw new Error(json.error || "Failed to replace trusted memberships");
  }
}
