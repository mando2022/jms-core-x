export type RestoreResult = {
  ok: boolean;
  restart: boolean;
  manual_restart: boolean;
  started_at: string;
  countdown: number;
};

export async function restoreSystemFromFile(file: File, passphrase: string): Promise<RestoreResult> {
  if (!file) throw new Error("Missing file");
  const form = new FormData();
  form.append("file", file);
  form.append("pass", passphrase);

  const res = await fetch(`/api/system/restore/upload`, {
    method: "POST",
    body: form,
  });

  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export async function waitForRestoredRuntime(previous: string, signal: AbortSignal): Promise<boolean> {
  for (let i = 0; i < 45 && !signal.aborted; i++) {
    try {
      const res = await fetch("/api/system/runtime", { cache: "no-store", signal: AbortSignal.any([signal, AbortSignal.timeout(1500)]) });
      if (res.ok) {
        const runtime = await res.json() as { started_at?: string };
        if (runtime.started_at && runtime.started_at !== previous) return true;
      }
    } catch {
      // The old process may already be gone while the replacement is starting.
    }
    if (!signal.aborted) await new Promise((resolve) => window.setTimeout(resolve, 1000));
  }
  return false;
}
