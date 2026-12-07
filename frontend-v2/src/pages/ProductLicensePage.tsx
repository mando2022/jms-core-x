import { useCallback, useEffect, useMemo, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { activateLicense, getLicenseStatus, refreshLicense, type LicenseStatus } from "../api/license";
import { canAdmin, useAppRole } from "../auth/navigation";
import { Badge, Button, Input, useToast, type BadgeTone } from "../components/ui";
import { product } from "../product/identity";
import "./product.css";

function badgeTone(state?: string): BadgeTone {
  switch (state) {
    case "TRIAL_ACTIVE":
    case "LICENSE_ACTIVE":
    case "DEVELOPMENT_BYPASS": return "success";
    case "OFFLINE_GRACE": return "warning";
    case "ACTIVATION_REQUIRED":
    case "VERIFICATION_REQUIRED": return "danger";
    case "EXPIRED":
    case "LICENSE_SUSPENDED":
    case "LICENSE_REVOKED":
    case "HOST_MISMATCH":
    case "CLOCK_ROLLBACK_DETECTED":
    case "STATE_TAMPERED":
    case "INVALID_LICENSE": return "critical";
    default: return "neutral";
  }
}

function formatDate(raw?: string) {
  if (!raw) return "—";
  const d = new Date(raw);
  return Number.isNaN(d.getTime()) ? raw : d.toLocaleString();
}

function formatRemaining(seconds?: number) {
  if (seconds == null || seconds < 0) return "—";
  const totalMinutes = Math.floor(seconds / 60);
  const days = Math.floor(totalMinutes / 1440);
  const hours = Math.floor((totalMinutes % 1440) / 60);
  const mins = totalMinutes % 60;
  return `${days}d ${hours}h ${mins}m`;
}

export function ProductLicensePage() {
  const { t } = useTranslation();
  const toast = useToast();
  const role = useAppRole();
  const isAdmin = canAdmin(role);
  const [status, setStatus] = useState<LicenseStatus | null>(null);
  const [activationCode, setActivationCode] = useState("");
  const [loading, setLoading] = useState(true);
  const [working, setWorking] = useState<"activate" | "refresh" | null>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try { setStatus(await getLicenseStatus()); }
    catch (e) { setError(e instanceof Error ? e.message : String(e)); }
    finally { setLoading(false); }
  }, []);

  useEffect(() => { void load(); }, [load]);

  const shortHost = useMemo(() => {
    const v = status?.host_id || "";
    return v.length > 20 ? `${v.slice(0, 12)}…${v.slice(-8)}` : (v || "—");
  }, [status?.host_id]);
  const canStartTrial = status?.state === "ACTIVATION_REQUIRED" && status.server_configured;

  async function doActivate(code: string) {
    setWorking("activate"); setError("");
    try {
      const next = await activateLicense(code);
      setStatus(next); setActivationCode("");
      toast.success(t("product.licenseUpdated"), t("product.licenseTitle"));
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e); setError(msg); toast.error(msg, t("product.licenseTitle"));
    } finally { setWorking(null); }
  }

  async function doRefresh() {
    setWorking("refresh"); setError("");
    try {
      const next = await refreshLicense(); setStatus(next);
      toast.success(t("product.licenseVerified"), t("product.licenseTitle"));
    } catch (e) {
      const msg = e instanceof Error ? e.message : String(e); setError(msg); toast.error(msg, t("product.licenseTitle"));
      void load();
    } finally { setWorking(null); }
  }

  return <main className="cxProductPage">
    <section className="cxProductCard cxLicenseHeader">
      <div>
        <h1>{t("product.licenseTitle")}</h1>
        <p>{product.name} · {t("product.version")} {product.version}</p>
      </div>
      <Badge tone={badgeTone(status?.state)} dot>{loading ? t("product.licenseLoading") : (status?.state || "UNKNOWN")}</Badge>
    </section>

    {error && <section className="cxProductCard cxLicenseError" role="alert">{error}</section>}

    <section className="cxProductCard">
      <div className="cxLicenseGrid">
        <div><span>{t("product.licenseState")}</span><strong>{status?.state || "—"}</strong></div>
        <div><span>{t("product.licensePlan")}</span><strong>{status?.plan || (status?.trial ? "TRIAL" : "—")}</strong></div>
        <div><span>{t("product.licenseId")}</span><strong>{status?.license_id || "—"}</strong></div>
        <div><span>{t("product.licenseHost")}</span><strong title={status?.host_id}>{shortHost}</strong></div>
        <div><span>{t("product.licenseExpires")}</span><strong>{formatDate(status?.license_expires_at)}</strong></div>
        <div><span>{t("product.licenseLease")}</span><strong>{formatRemaining(status?.offline_remaining_seconds)}</strong></div>
        <div><span>{t("product.licenseLastVerified")}</span><strong>{formatDate(status?.last_verified_at)}</strong></div>
        <div><span>{t("product.licenseExecution")}</span><strong>{status?.can_execute ? t("product.licenseAllowed") : t("product.licenseRestricted")}</strong></div>
      </div>
      {status?.reason && <p className="cxLicenseReason">{status.reason}</p>}
      {status?.last_error && <p className="cxLicenseReason cxLicenseWarn">{status.last_error}</p>}
    </section>

    <section className="cxProductCard">
      <h2>{t("product.licenseActivation")}</h2>
      <p>{t("product.licenseActivationHint")}</p>
      {isAdmin && canStartTrial && <div className="cxLicenseActions">
        <Button variant="primary" onClick={() => void doActivate("")} loading={working === "activate"} disabled={loading || working !== null}>
          Start free six-month trial
        </Button>
        <span>No license key or payment is needed for the trial. An internet connection is required for activation.</span>
      </div>}
      {status?.state === "EXPIRED" && <p className="cxLicenseReason cxLicenseWarn">Your trial or subscription ended. Enter a JMS activation code to resume operation. Saved data remains available.</p>}
      {!isAdmin && <p className="cxLicenseReason cxLicenseWarn">{t("product.licenseAdminRequired")}</p>}
      <div className="cxLicenseActions">
        <Input
          value={activationCode}
          onChange={(e) => setActivationCode(e.target.value)}
          label={t("product.licenseActivationCode")}
          placeholder="Enter your JMS activation code"
          autoComplete="off"
          disabled={!isAdmin}
        />
        <div className="cxLicenseButtons">
          <Button variant="primary" onClick={() => void doActivate(activationCode)} loading={working === "activate"} disabled={loading || !isAdmin || working !== null || !activationCode.trim()}>{t("product.licenseActivate")}</Button>
          <Button onClick={() => void doRefresh()} loading={working === "refresh"} disabled={loading || !isAdmin || working !== null}>{t("product.licenseVerifyNow")}</Button>
        </div>
      </div>
    </section>

    <section className="cxProductCard cxProductMeta">
      <span>{t("product.licensePolicy")}</span>
      <Link to="/about">{t("product.backAbout")}</Link>
    </section>
  </main>;
}
