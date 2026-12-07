import { useEffect, useMemo, useRef, useState } from "react";
import { ConfirmDialog } from "../components/ConfirmDialog";
import { downloadSystemBackup } from "../api/system_backup.z4";
import { restoreSystemFromFile, waitForRestoredRuntime } from "../api/system_restore_upload.z4";
import { Button } from "../components/ui";

const MAX_RESTORE_FILE_BYTES = 550 * 1024 * 1024;

export function SystemBackupRestorePage() {
  const [busy, setBusy] = useState<null | "backup" | "restore">(null);
  const [passphrase, setPassphrase] = useState<string>("");
  const [msg, setMsg] = useState<string | null>(null);
  const [err, setErr] = useState<string | null>(null);

  const [file, setFile] = useState<File | null>(null);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const restartProbe = useRef<AbortController | null>(null);
  useEffect(() => () => restartProbe.current?.abort(), []);

  const canRestore = useMemo(() => !!file && busy === null, [file, busy]);

  async function doBackup() {
    if (!passphrase) {
      setErr("Please enter a passphrase.");
      return;
    }

    setBusy("backup");
    setMsg(null);
    setErr(null);
    try {
      await downloadSystemBackup(passphrase);
      setMsg("تم تنزيل نسخة الحفظ بنجاح.");
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  async function doRestore() {
    if (!passphrase) {
      setErr("Please enter a passphrase.");
      return;
    }

    if (!file) return;
    setBusy("restore");
    setMsg(null);
    setErr(null);
    try {
      const res = await restoreSystemFromFile(file, passphrase);
      if (!res.ok) throw new Error("Restore could not be confirmed.");
      setFile(null);
      if (res.restart && res.started_at) {
        setMsg("Restore saved. Waiting for the new Core-X process to come online…");
        const controller = new AbortController();
        restartProbe.current = controller;
        const recovered = await waitForRestoredRuntime(res.started_at, controller.signal);
        if (controller.signal.aborted) return;
        if (recovered) {
          setMsg("Restore completed. Core-X is back online. Sign in again to continue.");
        } else {
          setMsg(null);
          setErr("The restore committed, but Core-X did not respond after restart. Check the running Core-X process.");
        }
      } else {
        setMsg("Restore saved. Reopen Core-X to load the restored data.");
      }
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(null);
    }
  }

  return (
    <div style={{ maxWidth: 1024, margin: "0 auto" }}>
      <div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 12 }}>
        <div>
          <h2 style={{ margin: 0, fontSize: 22 }}>Backup &amp; Restore</h2>
          <div style={{ opacity: 0.75, marginTop: 6 }}>
            Create a portable backup file and restore it safely when needed.
          </div>
        </div>
      </div>

      <div style={{ marginTop: 14, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 14, padding: 14, background: "rgba(255,255,255,0.03)" }}>
        <div style={{ fontWeight: 700, marginBottom: 8 }}>Create Backup</div>
        <div style={{ opacity: 0.8, fontSize: 13, lineHeight: 1.5 }}>
          This will download a <code>.cxb</code> file containing the current local data store.
        </div>

        <div style={{ marginTop: 10, display: "flex", gap: 10, flexWrap: "wrap", alignItems: "center" }}>
          <input
            type="password"
            value={passphrase}
            onChange={(e) => setPassphrase(e.target.value)}
            placeholder="Passphrase (required)"
            style={{
              flex: "1 1 320px",
              minWidth: 240,
              padding: "8px 10px",
              borderRadius: 10,
              border: "1px solid rgba(255,255,255,0.14)",
              background: "rgba(0,0,0,0.25)",
              color: "inherit",
            }}
          />
        </div>

        <div style={{ marginTop: 10 }}>
          <Button
            variant="primary"
            loading={busy === "backup"}
            disabled={busy !== null}
            onClick={() => void doBackup()}
            style={{
              padding: "10px 14px",
              borderRadius: 10,
              border: "1px solid rgba(255,255,255,0.14)",
              background: busy === null ? "rgba(255,255,255,0.08)" : "rgba(255,255,255,0.04)",
              color: "inherit",
              cursor: busy === null ? "pointer" : "not-allowed",
              fontWeight: 700,
              minWidth: 180,
            }}
          >
            {busy === "backup" ? "Preparing..." : "Download Backup"}
          </Button>
        </div>

        <div style={{ marginTop: 10, opacity: 0.75, fontSize: 12 }}>
          Endpoint: <code>POST /api/system/backup/create</code>
        </div>
      </div>

      <div style={{ marginTop: 14, border: "1px solid rgba(255,255,255,0.08)", borderRadius: 14, padding: 14, background: "rgba(255,255,255,0.03)" }}>
        <div style={{ fontWeight: 700, marginBottom: 8 }}>Restore Backup</div>
        <div style={{ opacity: 0.8, fontSize: 13, lineHeight: 1.5 }}>
          Select a previously exported <code>.cxb</code> file to restore. The system creates an automatic backup before applying. <b>بعد الاسترجاع سيتم إعادة التشغيل تلقائيًا</b> to reload all modules cleanly.
        </div>

        <div style={{ marginTop: 10, display: "flex", gap: 10, flexWrap: "wrap", alignItems: "center" }}>
          <input
            type="file"
            accept=".cxb,application/octet-stream"
            onChange={(e) => {
              const f = e.target.files?.[0] || null;
              if (f && f.size > MAX_RESTORE_FILE_BYTES) {
                setErr(`File too large. Max allowed is ${(MAX_RESTORE_FILE_BYTES / (1024*1024)).toFixed(0)} MB.`);
                setFile(null);
                e.currentTarget.value = "";
                return;
              }
              setFile(f);
            }}
            style={{
              flex: "1 1 420px",
              minWidth: 280,
              padding: "8px 10px",
              borderRadius: 10,
              border: "1px solid rgba(255,255,255,0.14)",
              background: "rgba(0,0,0,0.25)",
              color: "inherit",
            }}
          />

          <Button
            variant="danger"
            loading={busy === "restore"}
            disabled={!canRestore}
            onClick={() => setConfirmOpen(true)}
            style={{
              padding: "10px 14px",
              borderRadius: 10,
              border: "1px solid rgba(255,255,255,0.14)",
              background: canRestore ? "rgba(255,255,255,0.08)" : "rgba(255,255,255,0.04)",
              color: "inherit",
              cursor: canRestore ? "pointer" : "not-allowed",
              fontWeight: 700,
              minWidth: 180,
            }}
          >
            {busy === "restore" ? "Restoring..." : "Start Restore"}
          </Button>
        </div>

        {file && (
          <div style={{ marginTop: 10, opacity: 0.8, fontSize: 13 }}>
            Selected: <code>{file.name}</code>
          </div>
        )}

      </div>

      {msg && (
        <div style={{ marginTop: 14, padding: 10, borderRadius: 10, background: "rgba(0,255,0,0.06)", border: "1px solid rgba(0,255,0,0.12)" }}>
          {msg}
        </div>
      )}
      {err && (
        <div style={{ marginTop: 14, padding: 10, borderRadius: 10, background: "rgba(255,0,0,0.06)", border: "1px solid rgba(255,0,0,0.12)" }}>
          {err}
        </div>
      )}

      <ConfirmDialog
        open={confirmOpen}
        title="Confirm Restore"
        message="Restoring will overwrite the current local data store. An automatic backup will be created first. Continue?"
        confirmText="Restore Now"
        cancelText="Cancel"
        onConfirm={() => {
          setConfirmOpen(false);
          void doRestore();
        }}
        onCancel={() => setConfirmOpen(false)}
      />
    </div>
  );
}
