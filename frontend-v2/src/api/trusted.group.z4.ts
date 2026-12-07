export async function updateTrustedGroupZ4(mac: string, group: string) {
  const res = await fetch("/api/trusted/update-group", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac, group }),
  });

  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || "Failed to update group");
  }
}
