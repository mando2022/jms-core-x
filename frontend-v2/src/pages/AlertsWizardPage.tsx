import React, { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { fetchAlertPolicies, saveAlertPolicies } from "../api/alerts.z4";
import type { AlertPolicies, KindPolicy } from "../api/alerts.z4";
import { fetchGroupsZ4 } from "../api/groups.z4";
import { fetchTrustedReadZ4 } from "../api/trusted.read.z4";
import type { GroupZ4 } from "../api/groups.z4";
import type { UiDevice } from "../models/UiDevice";

const severities = ["critical", "major", "minor", "warning", "info"] as const;

type Profile = "balanced" | "aggressive" | "conservative" | "custom";

function Card({ children }: { children: React.ReactNode }) {
  return (
    <div
      style={{
        padding: 12,
        borderRadius: 12,
        border: "1px solid rgba(255,255,255,0.12)",
        background: "rgba(255,255,255,0.04)",
      }}
    >
      {children}
    </div>
  );
}

function Btn({
  children,
  onClick,
  disabled,
  tone,
}: {
  children: React.ReactNode;
  onClick?: () => void;
  disabled?: boolean;
  tone?: "primary" | "default" | "danger";
}) {
  const bg =
    tone === "primary"
      ? "rgba(59,130,246,0.18)"
      : tone === "danger"
      ? "rgba(239,68,68,0.14)"
      : "rgba(255,255,255,0.06)";
  return (
    <button
      onClick={onClick}
      disabled={disabled}
      style={{
        padding: "8px 12px",
        borderRadius: 10,
        border: "1px solid rgba(255,255,255,0.12)",
        background: bg,
        color: "inherit",
        cursor: disabled ? "not-allowed" : "pointer",
        opacity: disabled ? 0.7 : 1,
      }}
    >
      {children}
    </button>
  );
}

function SelectSeverity({
  value,
  onChange,
  allowed,
}: {
  value: string;
  onChange: (v: string) => void;
  allowed?: readonly string[];
}) {
  const list = (allowed || severities) as readonly string[];
  return (
    <select
      value={value}
      onChange={(e) => onChange(e.target.value)}
      style={{
        padding: "6px 10px",
        borderRadius: 10,
        border: "1px solid rgba(255,255,255,0.12)",
        background: "rgba(0,0,0,0.15)",
        color: "inherit",
      }}
    >
      {list.map((s) => (
        <option key={s} value={s}>
          {s}
        </option>
      ))}
    </select>
  );
}

function clampInt(v: number, min: number, max: number) {
  if (Number.isNaN(v)) return min;
  return Math.max(min, Math.min(max, Math.trunc(v)));
}

function presetFromProfile(base: AlertPolicies, p: Profile): AlertPolicies {
  const out: AlertPolicies = JSON.parse(JSON.stringify(base));
  out.enabled = true;
  out.device = out.device || { enabled: true, min_severity: "major" };
  out.location = out.location || { enabled: true, min_severity: "minor" };
  out.role_overrides = out.role_overrides || {};
  out.group_overrides = out.group_overrides || {};
  out.flap_min_seconds = out.flap_min_seconds || { critical: 120, major: 60, minor: 0, warning: 0, info: 0 };

  if (p === "balanced") {
    // keep defaults
  } else if (p === "aggressive") {
    out.device.enabled = true;
    out.device.min_severity = "warning";
    out.location.enabled = true;
    out.location.min_severity = "minor";
    out.flap_min_seconds = { critical: 60, major: 30, minor: 0, warning: 0, info: 0 };
  } else if (p === "conservative") {
    out.device.enabled = true;
    out.device.min_severity = "critical";
    out.location.enabled = true;
    out.location.min_severity = "major";
    out.flap_min_seconds = { critical: 180, major: 120, minor: 30, warning: 0, info: 0 };
  }
  return out;
}

export default function AlertsWizardPage() {
  const nav = useNavigate();

  const [step, setStep] = useState(1);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [policy, setPolicy] = useState<AlertPolicies | null>(null);
  const [profile, setProfile] = useState<Profile>("balanced");

  const [roles, setRoles] = useState<string[]>([]);
  const [locations, setLocations] = useState<GroupZ4[]>([]);
  const [trusted, setTrusted] = useState<UiDevice[]>([]);

  // Step 3 flap fields (numbers)
  const [flapCritical, setFlapCritical] = useState(120);
  const [flapMajor, setFlapMajor] = useState(60);
  const [flapMinor, setFlapMinor] = useState(0);
  const [flapWarning, setFlapWarning] = useState(0);
  const [flapInfo, setFlapInfo] = useState(0);

  // Step 4 role overrides UI state
  const [roleRows, setRoleRows] = useState<Array<{ role: string; enabled: boolean; min: string }>>([]);

  // Step 5 location overrides UI state
  const [locRows, setLocRows] = useState<Array<{ id: string; name: string; enabled: boolean; min: string }>>([]);

  async function loadAll() {
    setLoading(true);
    setError(null);
    try {
      const [pRes, gList, tList] = await Promise.all([fetchAlertPolicies(), fetchGroupsZ4(), fetchTrustedReadZ4()]);
      const base = pRes.policy;
      setPolicy(base);
      setTrusted(tList);

      const locs = (gList || []).filter((g) => g.group_type === "location");
      locs.sort((a, b) => (a.name || "").localeCompare(b.name || ""));
      setLocations(locs);

      // roles from trusted dtype (mapped as UiDevice.type)
      const rs = Array.from(new Set((tList || []).map((d) => (d.type || "").trim()).filter(Boolean))).sort((a, b) =>
        a.localeCompare(b)
      );
      setRoles(rs);

      // init wizard state from policy
      setProfile("balanced");

      // flap
      const flap = base.flap_min_seconds || {};
      setFlapCritical(clampInt(flap["critical"] ?? 120, 0, 3600));
      setFlapMajor(clampInt(flap["major"] ?? 60, 0, 3600));
      setFlapMinor(clampInt(flap["minor"] ?? 0, 0, 3600));
      setFlapWarning(clampInt(flap["warning"] ?? 0, 0, 3600));
      setFlapInfo(clampInt(flap["info"] ?? 0, 0, 3600));

      // role rows
      const role_overrides = base.role_overrides || {};
      const rr = rs.map((r) => {
        const ov = (role_overrides as any)[r.toLowerCase()];
        const enabled = typeof ov?.enabled === "boolean" ? ov.enabled : false;
        const min = typeof ov?.min_severity === "string" && ov.min_severity ? ov.min_severity : "major";
        return { role: r, enabled, min };
      });
      setRoleRows(rr);

      // location rows
      const group_overrides = base.group_overrides || {};
      const lr = locs.map((g) => {
        const mm = (group_overrides as any)[g.id];
        const ov = mm ? mm["location"] : undefined;
        const enabled = typeof ov?.enabled === "boolean" ? ov.enabled : false;
        const min = typeof ov?.min_severity === "string" && ov.min_severity ? ov.min_severity : "minor";
        return { id: g.id, name: g.name, enabled, min };
      });
      setLocRows(lr);
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const effectivePreview = useMemo(() => {
    if (!policy) return null;
    const flap = {
      critical: flapCritical,
      major: flapMajor,
      minor: flapMinor,
      warning: flapWarning,
      info: flapInfo,
    };
    return {
      enabled: policy.enabled,
      device: policy.device,
      location: policy.location,
      flap,
      roleOverridesCount: roleRows.filter((r) => r.enabled).length,
      locOverridesCount: locRows.filter((r) => r.enabled).length,
    };
  }, [policy, flapCritical, flapMajor, flapMinor, flapWarning, flapInfo, roleRows, locRows]);

  function applyProfile(p: Profile) {
    if (!policy) return;
    const next = presetFromProfile(policy, p);
    setPolicy(next);
    setProfile(p);

    const flap = next.flap_min_seconds || {};
    setFlapCritical(clampInt(flap["critical"] ?? 120, 0, 3600));
    setFlapMajor(clampInt(flap["major"] ?? 60, 0, 3600));
    setFlapMinor(clampInt(flap["minor"] ?? 0, 0, 3600));
    setFlapWarning(clampInt(flap["warning"] ?? 0, 0, 3600));
    setFlapInfo(clampInt(flap["info"] ?? 0, 0, 3600));
  }

  async function saveWizard() {
    if (!policy) return;
    setSaving(true);
    setError(null);
    try {
      const role_overrides: Record<string, KindPolicy> = {};
      roleRows.forEach((r) => {
        if (!r.role) return;
        if (!r.enabled) return;
        role_overrides[r.role.toLowerCase()] = { enabled: true, min_severity: r.min };
      });

      const group_overrides: Record<string, Record<string, KindPolicy>> = {};
      locRows.forEach((l) => {
        if (!l.enabled) return;
        group_overrides[l.id] = {
          location: { enabled: true, min_severity: l.min },
        };
      });

      const flap_min_seconds = {
        critical: clampInt(flapCritical, 0, 3600),
        major: clampInt(flapMajor, 0, 3600),
        minor: clampInt(flapMinor, 0, 3600),
        warning: clampInt(flapWarning, 0, 3600),
        info: clampInt(flapInfo, 0, 3600),
      };

      const payload: AlertPolicies = {
        ...policy,
        role_overrides,
        group_overrides,
        flap_min_seconds,
      };

      const res = await saveAlertPolicies(payload);
      setPolicy(res.policy);
      nav("/alerts");
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setSaving(false);
    }
  }

  function StepHeader({ title, subtitle }: { title: string; subtitle?: string }) {
    return (
      <div style={{ marginBottom: 12 }}>
        <div style={{ fontWeight: 800, fontSize: 18 }}>{title}</div>
        {subtitle ? <div className="pageSubtitle">Step-by-step guidance to configure alert rules and thresholds.</div> : null}
      </div>
    );
  }

  if (loading) {
    return <div className="trustedPage" style={{ padding: 16 }}>Loading…</div>;
  }

  return (
    <div className="trustedPage" style={{ padding: 16, maxWidth: 980 }}>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
        <div>
          <div className="dashTitle3d">Alerts Wizard</div>
          <div className="pageSubtitle">
            Guided setup to configure alert rules and thresholds.
          </div>
        </div>
        <div style={{ display: "flex", gap: 10 }}>
          <Btn onClick={() => nav("/alerts")} tone="default">
            Back to Alerts
          </Btn>
        </div>
      </div>

      {error ? <div style={{ marginTop: 12, color: "#ef4444" }}>Error: {error}</div> : null}

      <div style={{ marginTop: 14, display: "flex", gap: 8, flexWrap: "wrap", opacity: 0.8, fontSize: 12 }}>
        <span>Step {step} / 6</span>
        <span>•</span>
        <span>Profile: {profile}</span>
        {trusted.length ? (
          <>
            <span>•</span>
            <span>Roles: {roles.length}</span>
          </>
        ) : null}
        <span>•</span>
        <span>Locations: {locations.length}</span>
      </div>

      <div style={{ marginTop: 14, display: "grid", gap: 12 }}>
        {step === 1 ? (
          <Card>
            <StepHeader title="Choose a starting profile" subtitle="You can customize everything in the next steps." />
            <div style={{ display: "flex", gap: 10, flexWrap: "wrap" }}>
              <Btn onClick={() => applyProfile("balanced")} tone={profile === "balanced" ? "primary" : "default"}>
                Balanced (recommended)
              </Btn>
              <Btn onClick={() => applyProfile("aggressive")} tone={profile === "aggressive" ? "primary" : "default"}>
                Aggressive (detect early)
              </Btn>
              <Btn onClick={() => applyProfile("conservative")} tone={profile === "conservative" ? "primary" : "default"}>
                Conservative (less noise)
              </Btn>
              <Btn onClick={() => applyProfile("custom")} tone={profile === "custom" ? "primary" : "default"}>
                Custom
              </Btn>
            </div>
          </Card>
        ) : null}

        {step === 2 && policy ? (
          <Card>
            <StepHeader title="Enable alerts and set thresholds" subtitle="This only filters readiness candidates (no notifications)." />
            <div style={{ display: "grid", gap: 10 }}>
              <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 10 }}>
                <div>
                  <div style={{ fontWeight: 700 }}>Global</div>
                  <div style={{ opacity: 0.7, fontSize: 12 }}>Turn everything on/off.</div>
                </div>
                <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
                  <input type="checkbox" checked={!!policy.enabled} onChange={(e) => setPolicy({ ...policy, enabled: e.target.checked })} />
                  <span style={{ fontSize: 12, opacity: 0.85 }}>{policy.enabled ? "Enabled" : "Disabled"}</span>
                </label>
              </div>

              <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 12 }}>
                <div style={{ padding: 10, borderRadius: 10, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(255,255,255,0.02)" }}>
                  <div style={{ fontWeight: 700 }}>Devices</div>
                  <div style={{ marginTop: 8, display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                    <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <input type="checkbox" checked={!!policy.device.enabled} onChange={(e) => setPolicy({ ...policy, device: { ...policy.device, enabled: e.target.checked } })} />
                      <span style={{ fontSize: 12, opacity: 0.85 }}>{policy.device.enabled ? "Enabled" : "Disabled"}</span>
                    </label>
                    <div style={{ fontSize: 12, opacity: 0.75 }}>Minimum severity:</div>
                    <SelectSeverity value={policy.device.min_severity || "major"} onChange={(v) => setPolicy({ ...policy, device: { ...policy.device, min_severity: v } })} />
                  </div>
                </div>

                <div style={{ padding: 10, borderRadius: 10, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(255,255,255,0.02)" }}>
                  <div style={{ fontWeight: 700 }}>Locations</div>
                  <div style={{ marginTop: 8, display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                    <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <input type="checkbox" checked={!!policy.location.enabled} onChange={(e) => setPolicy({ ...policy, location: { ...policy.location, enabled: e.target.checked } })} />
                      <span style={{ fontSize: 12, opacity: 0.85 }}>{policy.location.enabled ? "Enabled" : "Disabled"}</span>
                    </label>
                    <div style={{ fontSize: 12, opacity: 0.75 }}>Minimum severity:</div>
                    <SelectSeverity value={policy.location.min_severity || "minor"} onChange={(v) => setPolicy({ ...policy, location: { ...policy.location, min_severity: v } })} />
                  </div>
                </div>
              </div>
            </div>
          </Card>
        ) : null}

        {step === 3 ? (
          <Card>
            <StepHeader title="Flap protection" subtitle="Wait a little before showing alerts to avoid noisy flapping." />
            <div style={{ display: "grid", gridTemplateColumns: "repeat(2, minmax(0, 1fr))", gap: 12 }}>
              {[
                ["critical", flapCritical, setFlapCritical],
                ["major", flapMajor, setFlapMajor],
                ["minor", flapMinor, setFlapMinor],
                ["warning", flapWarning, setFlapWarning],
                ["info", flapInfo, setFlapInfo],
              ].map(([name, val, setter]) => (
                <div key={String(name)} style={{ padding: 10, borderRadius: 10, border: "1px solid rgba(255,255,255,0.12)", background: "rgba(255,255,255,0.02)" }}>
                  <div style={{ fontWeight: 700, textTransform: "capitalize" }}>{String(name)}</div>
                  <div style={{ marginTop: 8, display: "flex", alignItems: "center", gap: 10 }}>
                    <input
                      type="number"
                      min={0}
                      max={3600}
                      value={val as number}
                      onChange={(e) => (setter as any)(clampInt(Number(e.target.value), 0, 3600))}
                      style={{
                        width: 120,
                        padding: "6px 10px",
                        borderRadius: 10,
                        border: "1px solid rgba(255,255,255,0.12)",
                        background: "rgba(0,0,0,0.15)",
                        color: "inherit",
                      }}
                    />
                    <span style={{ opacity: 0.75, fontSize: 12 }}>seconds</span>
                  </div>
                </div>
              ))}
            </div>
          </Card>
        ) : null}

        {step === 4 ? (
          <Card>
            <StepHeader title="Overrides by device role" subtitle="Optional: make certain roles more (or less) sensitive." />
            <div style={{ opacity: 0.75, fontSize: 12, marginBottom: 8 }}>
              Roles are discovered from trusted devices (dtype). If you don't see a role, add it to Trusted first.
            </div>

            {roles.length === 0 ? (
              <div style={{ opacity: 0.75, fontSize: 12 }}>No roles found yet.</div>
            ) : (
              <div style={{ display: "grid", gap: 8 }}>
                {roleRows.map((r, idx) => (
                  <div
                    key={r.role}
                    style={{
                      display: "grid",
                      gridTemplateColumns: "220px 120px 1fr",
                      gap: 10,
                      alignItems: "center",
                      padding: 10,
                      borderRadius: 10,
                      border: "1px solid rgba(255,255,255,0.12)",
                      background: "rgba(255,255,255,0.02)",
                    }}
                  >
                    <div style={{ fontWeight: 700 }}>{r.role}</div>
                    <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <input
                        type="checkbox"
                        checked={r.enabled}
                        onChange={(e) => {
                          const next = [...roleRows];
                          next[idx] = { ...next[idx], enabled: e.target.checked };
                          setRoleRows(next);
                        }}
                      />
                      <span style={{ fontSize: 12, opacity: 0.85 }}>{r.enabled ? "Override ON" : "Override OFF"}</span>
                    </label>
                    <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                      <div style={{ fontSize: 12, opacity: 0.75 }}>Minimum severity:</div>
                      <SelectSeverity
                        value={r.min}
                        onChange={(v) => {
                          const next = [...roleRows];
                          next[idx] = { ...next[idx], min: v };
                          setRoleRows(next);
                        }}
                      />
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Card>
        ) : null}

        {step === 5 ? (
          <Card>
            <StepHeader title="Overrides by location" subtitle="Optional: make specific locations more sensitive." />
            <div style={{ opacity: 0.75, fontSize: 12, marginBottom: 8 }}>
              Select locations by name. IDs are handled internally.
            </div>

            {locations.length === 0 ? (
              <div style={{ opacity: 0.75, fontSize: 12 }}>No location groups found.</div>
            ) : (
              <div style={{ display: "grid", gap: 8 }}>
                {locRows.map((l, idx) => (
                  <div
                    key={l.id}
                    style={{
                      display: "grid",
                      gridTemplateColumns: "1fr 140px 1fr",
                      gap: 10,
                      alignItems: "center",
                      padding: 10,
                      borderRadius: 10,
                      border: "1px solid rgba(255,255,255,0.12)",
                      background: "rgba(255,255,255,0.02)",
                    }}
                  >
                    <div style={{ fontWeight: 700 }}>{l.name}</div>
                    <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
                      <input
                        type="checkbox"
                        checked={l.enabled}
                        onChange={(e) => {
                          const next = [...locRows];
                          next[idx] = { ...next[idx], enabled: e.target.checked };
                          setLocRows(next);
                        }}
                      />
                      <span style={{ fontSize: 12, opacity: 0.85 }}>{l.enabled ? "Override ON" : "Override OFF"}</span>
                    </label>
                    <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
                      <div style={{ fontSize: 12, opacity: 0.75 }}>Minimum severity:</div>
                      <SelectSeverity
                        value={l.min}
                        onChange={(v) => {
                          const next = [...locRows];
                          next[idx] = { ...next[idx], min: v };
                          setLocRows(next);
                        }}
                      />
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Card>
        ) : null}

        {step === 6 && effectivePreview ? (
          <Card>
            <StepHeader title="Review & Apply" subtitle="This will save policies and return to Alerts." />
            <div style={{ display: "grid", gap: 10 }}>
              <div style={{ opacity: 0.85, fontSize: 13 }}>
                <b>Global:</b> {effectivePreview.enabled ? "ON" : "OFF"}
              </div>
              <div style={{ opacity: 0.85, fontSize: 13 }}>
                <b>Devices:</b> {effectivePreview.device.enabled ? `ON (>= ${effectivePreview.device.min_severity})` : "OFF"}
              </div>
              <div style={{ opacity: 0.85, fontSize: 13 }}>
                <b>Locations:</b> {effectivePreview.location.enabled ? `ON (>= ${effectivePreview.location.min_severity})` : "OFF"}
              </div>

              <div style={{ opacity: 0.85, fontSize: 13 }}>
                <b>Flap protection:</b> critical {effectivePreview.flap.critical}s, major {effectivePreview.flap.major}s, minor {effectivePreview.flap.minor}s
              </div>

              <div style={{ opacity: 0.85, fontSize: 13 }}>
                <b>Overrides:</b> {effectivePreview.roleOverridesCount} roles, {effectivePreview.locOverridesCount} locations
              </div>

              <div style={{ display: "flex", gap: 10, marginTop: 8 }}>
                <Btn tone="primary" onClick={saveWizard} disabled={saving}>
                  {saving ? "Applying…" : "Apply"}
                </Btn>
                <Btn onClick={() => nav("/alerts")} tone="default" disabled={saving}>
                  Cancel
                </Btn>
              </div>
            </div>
          </Card>
        ) : null}
      </div>

      <div style={{ marginTop: 14, display: "flex", justifyContent: "space-between" }}>
        <Btn onClick={() => setStep((s) => Math.max(1, s - 1))} disabled={step <= 1 || saving}>
          Back
        </Btn>
        <div style={{ display: "flex", gap: 10 }}>
          <Btn onClick={() => setStep((s) => Math.min(6, s + 1))} disabled={step >= 6 || saving} tone="primary">
            Next
          </Btn>
        </div>
      </div>
    </div>
  );
}
