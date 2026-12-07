export async function downloadSystemBackup(passphrase: string): Promise<void> {
  const form = new FormData();
  form.append("pass", passphrase);

  const res = await fetch(`/api/system/backup/create`, { method: "POST", body: form });
  if (!res.ok) throw new Error(await res.text());

  const blob = await res.blob();
  const cd = res.headers.get("content-disposition") || "";
  const m = /filename="([^"]+)"/i.exec(cd);
  const filename = m?.[1] || "corex-backup.cxb";

  const url = window.URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.URL.revokeObjectURL(url);
}
