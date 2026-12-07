import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { createPortal } from "react-dom";
import { StatusPill } from "./StatusPill";
import {
  fetchDeviceActionCredential,
  saveDeviceActionCredential,
  resetDeviceActionCredential,
  fetchSSHHostKey, resetSSHHostKey, fetchHTTPSCertKey, resetHTTPSCertKey,
  type DeviceIdentityPin,
  type CredentialMode,
  type CredentialSummary,
} from "../api/deviceActions";

type DeviceRef = {
  mac: string;
  name?: string;
  ip?: string;
};

type Props = {
  open: boolean;
  device: DeviceRef | null;
  onClose: () => void;
  onSaved?: () => void | Promise<void>;
};

export function ManagementAccessModal({ open, device, onClose, onSaved }: Props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [err, setErr] = useState("");
  const [credentialReadState, setCredentialReadState] = useState<"idle" | "loading" | "ready" | "error">("idle");
  const [saved, setSaved] = useState<CredentialSummary | null>(null);

  const [usernameMode, setUsernameMode] = useState<CredentialMode>("inherit");
  const [username, setUsername] = useState("");
  const [passwordMode, setPasswordMode] = useState<CredentialMode>("inherit");
  const [password, setPassword] = useState("");
  const [passwordTouched, setPasswordTouched] = useState(false);
  const [transportMode, setTransportMode] = useState<CredentialMode>("inherit");
  const [transport, setTransport] = useState("https");
  const [sshPin, setSshPin] = useState<DeviceIdentityPin | null>(null);
  const [httpsPin, setHttpsPin] = useState<DeviceIdentityPin | null>(null);
  const [securityAdmin, setSecurityAdmin] = useState(false);

  useEffect(() => {
    if (!open || !device?.mac) return;
    let alive = true;
    setLoading(true);
    setCredentialReadState("loading");
    setErr("");
    setSaved(null);
    setPassword("");
    setPasswordTouched(false);

    fetchDeviceActionCredential(device.mac)
      .then((info) => {
        if (!alive) return;
        setSaved(info);
        setUsernameMode(info.username_mode || "inherit");
        setUsername(info.username_mode === "custom" ? (info.username || "") : "");
        setPasswordMode(info.password_mode || "inherit");
        setTransportMode(info.transport_mode || "inherit");
        setTransport(info.transport || "https");
        setCredentialReadState("ready");
      })
      .catch((e) => {
        if (!alive) return;
        setCredentialReadState("error");
        setErr(e instanceof Error ? e.message : String(e));
      })
      .finally(() => alive && setLoading(false));

    Promise.all([fetchSSHHostKey(device.mac), fetchHTTPSCertKey(device.mac)])
      .then(([ssh, https]) => { if (alive) { setSecurityAdmin(true); setSshPin(ssh); setHttpsPin(https); } })
      .catch(() => { if (alive) { setSecurityAdmin(false); setSshPin(null); setHttpsPin(null); } });

    return () => { alive = false; };
  }, [open, device?.mac]);

  async function resetUnreadableCredential() {
    if (!device?.mac) return;
    setSaving(true);
    setErr("");
    try {
      await resetDeviceActionCredential(device.mac);
      setSaved(null);
      setUsernameMode("inherit");
      setUsername("");
      setPasswordMode("inherit");
      setPassword("");
      setPasswordTouched(false);
      setTransportMode("inherit");
      setTransport("https");
      setCredentialReadState("ready");
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  }

  async function save() {
    if (!device?.mac) return;
    if (credentialReadState === "error") {
      setErr("Management Access could not be read. Reload or explicitly reset it before saving.");
      return;
    }
    if (usernameMode === "custom" && !username.trim()) {
      setErr("Custom username cannot be empty. Choose Inherit or None instead.");
      return;
    }
    const existingCustomPassword = passwordMode === "custom" && !!saved?.password_available;
    if (passwordMode === "custom" && !existingCustomPassword && !passwordTouched) {
      setErr("Enter a password, or use Set empty password if this device intentionally has a blank password.");
      return;
    }

    setSaving(true);
    setErr("");
    try {
      await saveDeviceActionCredential({
        mac: device.mac,
        username_mode: usernameMode,
        username: usernameMode === "custom" ? username.trim() : undefined,
        password_mode: passwordMode,
        ...(passwordMode === "custom" && passwordTouched ? { password } : {}),
        transport_mode: transportMode,
        transport: transportMode === "custom" ? transport : undefined,
      });
      if (onSaved) await onSaved();
      onClose();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  }

  if (!open || !device) return null;

  return createPortal(
    <div className="modal" style={{ zIndex: 1450 }}>
      <div className="modal-content" style={{ maxWidth: 650 }}>
        <div className="modal-body">
          <div className="trustedModalHeader">
            <div>
              <h3 className="trustedModalTitle" style={{ marginBottom: 3 }}>{t("management.title")}</h3>
              <div style={{ fontSize: 12, opacity: 0.65 }}>
                {device.name || device.mac} · {device.ip || "no IP"} · {device.mac}
              </div>
            </div>
            <button type="button" className="trustedModalClose" onClick={onClose} aria-label="Close">×</button>
          </div>
          <div className="trustedModalDivider" />

          <div style={{ fontSize: 12, opacity: 0.72, marginBottom: 12 }}>
            {t("management.optional")}
          </div>

          <div className="cxStateRail" style={{ marginBottom: 12 }}>
            <span className="cxStateRailLabel">Security</span>
            <StatusPill tone={window.isSecureContext ? "ok" : "error"}>
              {window.isSecureContext ? t("managementUx.secure_context") : t("managementUx.insecure_context")}
            </StatusPill>
            <StatusPill tone={sshPin?.pinned ? "ok" : "unknown"}>SSH: {sshPin?.pinned ? t("managementUx.identity_pinned") : t("managementUx.identity_pending")}</StatusPill>
            <StatusPill tone={httpsPin?.pinned ? "ok" : "unknown"}>HTTPS: {httpsPin?.pinned ? t("managementUx.identity_pinned") : t("managementUx.identity_pending")}</StatusPill>
          </div>

          {loading && <div style={{ opacity: 0.7, padding: 10 }}>{t("management.loading")}</div>}
          {err && <div className="trustedModalWarning" style={{ marginBottom: 10 }}>{err}</div>}
          {credentialReadState === "error" && (
            <div style={{ display: "flex", gap: 8, marginBottom: 12 }}>
              <button type="button" onClick={() => window.location.reload()} disabled={saving}>Reload</button>
              <button type="button" onClick={resetUnreadableCredential} disabled={saving}>Reset unreadable override</button>
            </div>
          )}

          {!loading && (
            <div className="cxFormResponsive">
              <select className="trustedModalSelect" value={usernameMode} onChange={(e) => setUsernameMode(e.target.value as CredentialMode)}>
                <option value="inherit">Username: inherit Firmware default</option>
                <option value="custom">Username: custom for this device</option>
                <option value="none">Username: none</option>
              </select>
              <input
                className="trustedModalField"
                value={username}
                disabled={usernameMode !== "custom"}
                onChange={(e) => setUsername(e.target.value)}
                placeholder={usernameMode === "inherit" ? "Inherited from Firmware Group" : "Device username"}
                autoComplete="off"
              />

              <select className="trustedModalSelect" value={passwordMode} onChange={(e) => { setPasswordMode(e.target.value as CredentialMode); setPassword(""); setPasswordTouched(false); }}>
                <option value="inherit">Password: inherit Firmware default</option>
                <option value="custom">Password: custom for this device</option>
                <option value="none">Password: none</option>
              </select>
              <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
                <input
                  className="trustedModalField"
                  style={{ flex: 1 }}
                  type="password"
                  disabled={passwordMode !== "custom"}
                  value={password}
                  onChange={(e) => { setPassword(e.target.value); setPasswordTouched(true); }}
                  placeholder={
                    passwordMode !== "custom"
                      ? "Not stored on this device"
                      : saved?.password_available && !passwordTouched
                        ? "Saved password unchanged"
                        : "Device password"
                  }
                  autoComplete="new-password"
                />
                {passwordMode === "custom" && (
                  <button type="button" onClick={() => { setPassword(""); setPasswordTouched(true); }}>
                    Set empty
                  </button>
                )}
              </div>

              <select className="trustedModalSelect" value={transportMode} onChange={(e) => setTransportMode(e.target.value as CredentialMode)}>
                <option value="inherit">Transport: inherit Firmware default</option>
                <option value="custom">Transport: custom for this device</option>
              </select>
              <select className="trustedModalSelect" value={transport} disabled={transportMode !== "custom"} onChange={(e) => setTransport(e.target.value)}>
                <option value="https">HTTPS</option>
                <option value="auto">Auto (HTTPS → HTTP if required)</option>
                <option value="http">HTTP</option>
              </select>
            </div>
          )}

          {!window.isSecureContext && (
            <div className="trustedModalWarning" style={{ marginTop: 12 }}>
              Core-X itself is open over HTTP. Use HTTPS (or localhost) before entering management credentials across the LAN.
            </div>
          )}
          {transportMode === "custom" && transport !== "https" && (
            <div className="trustedModalWarning" style={{ marginTop: 8 }}>
              HTTP may expose device credentials on the LAN. Use only when the device cannot support HTTPS.
            </div>
          )}

          <div style={{ marginTop: 14, padding: 12, borderRadius: 12, border: "1px solid rgba(255,255,255,.08)", background: "rgba(255,255,255,.03)", fontSize: 12 }}>
            <div style={{ fontWeight: 900, marginBottom: 8 }}>{t("management.security")}</div>
            <div style={{ opacity: .72, marginBottom: 4 }}>{t("management.auto_tofu")}</div>
            <div style={{ opacity: .62, marginBottom: 10 }}>{t("managementUx.identity_help")}</div>
            {securityAdmin ? (
              <div style={{ display: "grid", gap: 8 }}>
                {[{label:t("management.ssh_key"), pin:sshPin, reset:resetSSHHostKey},{label:t("management.https_cert"), pin:httpsPin, reset:resetHTTPSCertKey}].map((row) => (
                  <div key={row.label} style={{ display:"flex", justifyContent:"space-between", gap:10, alignItems:"center", padding:"8px 10px", borderRadius:9, background:"rgba(0,0,0,.14)" }}>
                    <div style={{ minWidth:0 }}><b>{row.label}</b><div style={{ opacity:.65, overflow:"hidden", textOverflow:"ellipsis" }}>{row.pin?.pinned ? (row.pin.key?.host_key_sha256 || row.pin.key?.cert_sha256 || "Pinned") : t("management.not_pinned")}</div></div>
                    {row.pin?.pinned && <button type="button" onClick={async()=>{try{await row.reset(device.mac); const [ssh,https]=await Promise.all([fetchSSHHostKey(device.mac),fetchHTTPSCertKey(device.mac)]);setSshPin(ssh);setHttpsPin(https);}catch(e){setErr(e instanceof Error?e.message:String(e));}}}>{t("management.reset")}</button>}
                  </div>
                ))}
              </div>
            ) : <div style={{ opacity:.62 }}>Security identity is managed automatically. Admin access is required to inspect or reset learned keys.</div>}
          </div>
        </div>

        <div className="modal-footer">
          <button disabled={saving} onClick={onClose}>Cancel</button>
          <button disabled={saving || loading || credentialReadState === "error"} onClick={save}>{saving ? t("management.saving") : t("management.save")}</button>
        </div>
      </div>
    </div>,
    document.body,
  );
}
