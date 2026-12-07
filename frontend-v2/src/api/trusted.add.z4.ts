export async function addOrEditTrustedZ4(payload: {
  mac: string;
  ipv4: string;
  name?: string;
  dtype?: string;
  group?: string;
  comment?: string;
}) {
  const res = await fetch("/api/trusted/add_manual", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });

  if (!res.ok) {
    const text = await res.text();
    throw new Error(text || "Failed to save trusted device");
  }
}
