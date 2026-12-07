import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { fetchAlertPolicies } from "../api/alerts.z4";
import type { AlertPolicies } from "../api/alerts.z4";

function Pill({ label, tone }: { label: string; tone: "on" | "off" | "neutral" }) {
  const bg =
    tone === "on"
      ? "rgba(34,197,94,0.18)"
      : tone === "off"
      ? "rgba(239,68,68,0.14)"
      : "rgba(255,255,255,0.06)";
  const border =
    tone === "on"
      ? "1px solid rgba(34,197,94,0.22)"
      : tone === "off"
      ? "1px solid rgba(239,68,68,0.22)"
      : "1px solid rgba(255,255,255,0.12)";
  return (
    <span
      style={{
        padding: "4px 10px",
        borderRadius: 999,
        border,
        background: bg,
        fontSize: 12,
        opacity: 0.95,
      }}
    >
      {label}
    </span>
  );
}

export default function AlertsPoliciesPage() {
  const nav = useNavigate();
  const [loading, setLoading] = useState(true);
  const [policy, setPolicy] = useState<AlertPolicies | null>(null);
  const [error, setError] = useState<string | null>(null);

  async function load() {
    setLoading(true);
    setError(null);
    try {
      const res = await fetchAlertPolicies();
      setPolicy(res.policy);
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    load();
  }, []);

  const summary = useMemo(() => {
    if (!policy) return null;

    const flap = policy.flap_min_seconds || {};
    const critical = flap["critical"] ?? 0;
    const major = flap["major"] ?? 0;

    return {
      enabled: policy.enabled,
      deviceEnabled: policy.device?.enabled ?? false,
      deviceMin: policy.device?.min_severity || "major",
      locationEnabled: policy.location?.enabled ?? false,
      locationMin: policy.location?.min_severity || "minor",
      critical,
      major,
      roleCount: Object.keys(policy.role_overrides || {}).length,
      groupCount: Object.keys(policy.group_overrides || {}).length,
    };
  }, [policy]);

  return (
    <div className="trustedPage" style={{ padding: 16 }}>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
        <div>
          <div className="dashTitle3d">Alerts</div>
          <div className="pageSubtitle">Configure alert readiness and policy controls for your network.</div>
        </div>

        <div style={{ display: "flex", gap: 10, alignItems: "center" }}>
          <button
            onClick={load}
            style={{
              padding: "8px 12px",
              borderRadius: 10,
              border: "1px solid rgba(255,255,255,0.12)",
              background: "rgba(255,255,255,0.06)",
              color: "inherit",
              cursor: "pointer",
            }}
          >
            Refresh
          </button>
          <button
            onClick={() => nav("/alerts/wizard")}
            style={{
              padding: "8px 12px",
              borderRadius: 10,
              border: "1px solid rgba(255,255,255,0.12)",
              background: "rgba(59,130,246,0.18)",
              color: "inherit",
              cursor: "pointer",
            }}
          >
            Open Wizard
          </button>
        </div>
      </div>

      {loading ? <div style={{ marginTop: 12 }}>Loading…</div> : null}
      {error ? <div style={{ marginTop: 12, color: "#ef4444" }}>Error: {error}</div> : null}

      {!loading && summary ? (
        <div style={{ marginTop: 14, display: "grid", gap: 12, maxWidth: 820 }}>
          <div
            style={{
              padding: 12,
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.12)",
              background: "rgba(255,255,255,0.04)",
            }}
          >
            <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
              <div style={{ fontWeight: 700 }}>Effective Policy Summary</div>
              <Pill label={summary.enabled ? "Global: ON" : "Global: OFF"} tone={summary.enabled ? "on" : "off"} />
            </div>

            <div style={{ marginTop: 10, display: "flex", gap: 8, flexWrap: "wrap" }}>
              <Pill
                label={summary.deviceEnabled ? `Devices: >= ${summary.deviceMin}` : "Devices: OFF"}
                tone={summary.deviceEnabled ? "neutral" : "off"}
              />
              <Pill
                label={summary.locationEnabled ? `Locations: >= ${summary.locationMin}` : "Locations: OFF"}
                tone={summary.locationEnabled ? "neutral" : "off"}
              />
              <Pill label={`Flap: critical ${summary.critical}s`} tone="neutral" />
              <Pill label={`Flap: major ${summary.major}s`} tone="neutral" />
              <Pill label={`Role overrides: ${summary.roleCount}`} tone="neutral" />
              <Pill label={`Location overrides: ${summary.groupCount}`} tone="neutral" />
            </div>

            <div style={{ marginTop: 10, opacity: 0.7, fontSize: 12 }}>
              This project is in readiness mode (it does not send notifications). Incidents/notifications will be added later.
            </div>
          </div>

          <div
            style={{
              padding: 12,
              borderRadius: 12,
              border: "1px solid rgba(255,255,255,0.12)",
              background: "rgba(255,255,255,0.03)",
            }}
          >
            <div style={{ fontWeight: 700 }}>Why the wizard?</div>
            <div style={{ opacity: 0.75, fontSize: 12, marginTop: 6 }}>
              The wizard replaces the old JSON editor to keep configuration simple and safe for everyday users.
            </div>
          </div>
        </div>
      ) : null}
    </div>
  );
}
