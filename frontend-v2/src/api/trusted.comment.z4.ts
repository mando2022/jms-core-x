export async function updateTrustedCommentZ4(mac: string, comment: string) {
  const res = await fetch("/api/trusted/comment", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ mac, comment }),
  });

  if (!res.ok) {
    const t = await res.text();
    throw new Error(t || "Failed to update comment");
  }
}
