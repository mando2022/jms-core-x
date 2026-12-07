import { useState } from "react";
import { useNavigate } from "react-router-dom";

async function apiChangePassword(oldPassword: string, newPassword: string) {
  const res = await fetch("/api/auth/change_password", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ old_password: oldPassword, new_password: newPassword }),
  });
  if (!res.ok) throw new Error(await res.text());
  return await res.json();
}

export function ChangePasswordPage() {
  const nav = useNavigate();
  const [oldPass, setOldPass] = useState("");
  const [newPass, setNewPass] = useState("");
  const [newPass2, setNewPass2] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [okMsg, setOkMsg] = useState<string | null>(null);

  async function submit() {
    setErr(null);
    setOkMsg(null);

    if (!oldPass || !newPass || !newPass2) {
      setErr("Please fill all fields.");
      return;
    }
    if (newPass !== newPass2) {
      setErr("New passwords do not match.");
      return;
    }
    if (newPass.length < 8) {
      setErr("New password is too short (min 8).");
      return;
    }

    setBusy(true);
    try {
      await apiChangePassword(oldPass, newPass);
      setOldPass("");
      setNewPass("");
      setNewPass2("");
      setOkMsg("Password updated. Please login again.");
      setTimeout(() => nav("/login", { replace: true }), 700);
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div style={{ padding: 18, maxWidth: 720 }}>
      <div style={{ fontSize: 18, fontWeight: 800, marginBottom: 8 }}>Change Password</div>
      <div style={{ opacity: 0.8, marginBottom: 14 }}>Update your account password.</div>

      {err && (
        <div
          style={{
            marginBottom: 12,
            padding: 10,
            borderRadius: 12,
            background: "rgba(255,0,0,0.08)",
            border: "1px solid rgba(255,0,0,0.25)",
          }}
        >
          {err}
        </div>
      )}
      {okMsg && (
        <div
          style={{
            marginBottom: 12,
            padding: 10,
            borderRadius: 12,
            background: "rgba(0,255,0,0.06)",
            border: "1px solid rgba(0,255,0,0.20)",
          }}
        >
          {okMsg}
        </div>
      )}

      <div
        style={{
          padding: 14,
          borderRadius: 16,
          border: "1px solid rgba(255,255,255,0.12)",
          background: "rgba(0,0,0,0.18)",
        }}
      >
        <div style={{ display: "grid", gap: 10 }}>
          <input
            type="password"
            value={oldPass}
            onChange={(e) => setOldPass(e.target.value)}
            placeholder="Current password"
            style={{
              padding: "10px 12px",
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.14)",
              background: "rgba(0,0,0,0.25)",
              color: "inherit",
            }}
          />
          <input
            type="password"
            value={newPass}
            onChange={(e) => setNewPass(e.target.value)}
            placeholder="New password (min 8)"
            style={{
              padding: "10px 12px",
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.14)",
              background: "rgba(0,0,0,0.25)",
              color: "inherit",
            }}
          />
          <input
            type="password"
            value={newPass2}
            onChange={(e) => setNewPass2(e.target.value)}
            placeholder="Confirm new password"
            style={{
              padding: "10px 12px",
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.14)",
              background: "rgba(0,0,0,0.25)",
              color: "inherit",
            }}
          />

          <button
            disabled={busy}
            onClick={submit}
            style={{
              padding: "10px 12px",
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.14)",
              background: "rgba(255,255,255,0.10)",
              color: "inherit",
              cursor: "pointer",
              width: 200,
            }}
          >
            {busy ? "Please wait..." : "Update"}
          </button>
        </div>

        <div style={{ fontSize: 12, opacity: 0.75, marginTop: 10 }}>
          After changing the password, you will be signed out for security.
        </div>
      </div>
    </div>
  );
}
