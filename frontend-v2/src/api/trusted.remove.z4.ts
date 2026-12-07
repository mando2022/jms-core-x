export async function removeTrustedZ4(mac: string) {
  const res = await fetch("/api/trusted/remove", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac }),
  });

  if (!res.ok) {
    const t = await res.text();
    throw new Error(t || "Failed to remove trusted device");
  }
}
