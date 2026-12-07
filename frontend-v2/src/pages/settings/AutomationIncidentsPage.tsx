import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { StatusPill } from "../../components/StatusPill";
import {
  fetchAutoIncidentsSettings,
  saveAutoIncidentsSettings,
  type AutoIncidentsSettings,
} from "../../api/automation_incidents_settings.z4";

// Keep digits ASCII to avoid locale numerals in number inputs.
function normalizeDigitsToAscii(s: string): string {
  return s
    .replace(/[٠-٩]/g, (d) => String("٠١٢٣٤٥٦٧٨٩".indexOf(d)))
    .replace(/[۰-۹]/g, (d) => String("۰۱۲۳۴۵۶۷۸۹".indexOf(d)));
}

function parseIntSafe(raw: string, fallback = 0): number {
  const s = normalizeDigitsToAscii(String(raw ?? "")).trim();
  if (s === "") return fallback;
  const only = s.replace(/[^0-9]/g, "");
  if (only === "") return fallback;
  const n = Number(only);
  return Number.isFinite(n) ? n : fallback;
}

// Match the app dark theme (avoid white cards in Settings).
const cardStyle: React.CSSProperties = {
  border: "1px solid #1f2937",
  borderRadius: 12,
  padding: 14,
  background: "#0a1020",
  color: "#e5e7eb",
  maxWidth: 780,
};

const rowStyle: React.CSSProperties = {
  display: "flex",
  alignItems: "center",
  gap: 10,
  marginTop: 10,
  flexWrap: "wrap",
};

const labelStyle: React.CSSProperties = { minWidth: 260, color: "#e5e7eb" };
const hintStyle: React.CSSProperties = { color: "#94a3b8", fontSize: 12 };

const inputStyle: React.CSSProperties = {
  width: 120,
  padding: "6px 8px",
  background: "#0b1220",
  color: "#e5e7eb",
  border: "1px solid #334155",
  borderRadius: 8,
};

const secondaryBtn: React.CSSProperties = {
  padding: "8px 10px",
  background: "#111827",
  color: "#e5e7eb",
  border: "1px solid #334155",
  borderRadius: 8,
};

export default function AutomationIncidentsPage() {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [st, setSt] = useState<AutoIncidentsSettings | null>(null);
  const [draft, setDraft] = useState<AutoIncidentsSettings | null>(null);
  const [savedMsg, setSavedMsg] = useState<string | null>(null);

  async function load() {
    setLoading(true);
    setErr(null);
    setSavedMsg(null);
    try {
      const res = await fetchAutoIncidentsSettings();
      setSt(res.settings);
      setDraft({ ...res.settings });
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  async function onSave() {
    if (!draft) return;
    setSaving(true);
    setErr(null);
    setSavedMsg(null);
    try {
      const res = await saveAutoIncidentsSettings(draft);
      setSt(res.settings);
      setDraft({ ...res.settings });
      setSavedMsg("Saved.");
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setSaving(false);
    }
  }

  const dirty = !!st && !!draft && JSON.stringify(st) !== JSON.stringify(draft);

  return (
    <div className="trustedPage" style={{ padding: 16 }}>
      <div className="dashTitle3d">{t("automationUx.title")}</div>
      <div className="pageSubtitle">{t("automationUx.subtitle")}</div>
      <div className="cxStateRail" style={{ marginBottom: 14 }}>
        <span className="cxStateRailLabel">{t("automationUx.policy")}</span>
        <StatusPill tone={draft?.auto_create_enabled ? "ok" : "muted"}>{draft?.auto_create_enabled ? t("automationUx.active") : t("automationUx.safe_off")}</StatusPill>
        <StatusPill tone={dirty ? "warning" : "ok"}>{dirty ? t("automationUx.review") : "SAVED"}</StatusPill>
      </div>

      {loading && <div>Loading…</div>}
      {!loading && err && (
        <div style={{ ...cardStyle, borderColor: "#7f1d1d", background: "#1f0b10", color: "#fecaca" }}>
          {err}
        </div>
      )}

      {!loading && !err && draft && (
        <div className="cxSectionCard" style={cardStyle}>
          <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
            <div>
              <div style={{ fontWeight: 700 }}>Policy Controls</div>
              <div style={hintStyle}>Changes apply immediately after you save.</div>
            </div>
            <div style={{ display: "flex", gap: 8 }}>
              <button onClick={load} disabled={saving} style={secondaryBtn}>
                Reload
              </button>
              <button
                onClick={onSave}
                disabled={saving || !dirty}
                style={{
                  padding: "8px 10px",
                  background: dirty ? "#2563eb" : "#334155",
                  color: "#fff",
                  border: 0,
                  borderRadius: 8,
                }}
              >
                {saving ? "Saving…" : "Save"}
              </button>
            </div>
          </div>

          {savedMsg && <div style={{ marginTop: 10, color: "#86efac" }}>{savedMsg}</div>}

          <div style={{ marginTop: 14, borderTop: "1px solid #1f2937", paddingTop: 10 }}>
            <div style={rowStyle}>
              <label style={labelStyle}>
                <input
                  type="checkbox"
                  checked={!!draft.auto_create_enabled}
                  onChange={(e) => setDraft({ ...draft, auto_create_enabled: e.target.checked })}
                />{" "}
                Auto-create incidents
              </label>
              <span style={hintStyle}>Creates incidents for sustained <b>critical</b> root-cause groups.</span>
            </div>

            <div style={rowStyle}>
              <div style={labelStyle}>Critical duration (minutes)</div>
              <input
                type="number"
                value={draft.auto_create_critical_minutes}
                min={1}
                max={120}
                onChange={(e) => setDraft({ ...draft, auto_create_critical_minutes: parseIntSafe(e.target.value, 5) })}
                style={inputStyle}
              />
              <span style={hintStyle}>Clamp: 1–120. Default 5.</span>
            </div>

            <div style={{ height: 10 }} />

            <div style={{ marginTop: 8, borderTop: "1px solid #1f2937", paddingTop: 10 }}>
              <div style={{ fontWeight: 700 }}>Flap protection</div>
              <div style={hintStyle}>
                These guards reduce open/resolve "flapping". They are <b>OFF by default</b>.
              </div>

              <div style={rowStyle}>
                <label style={labelStyle}>
                  <input
                    type="checkbox"
                    checked={!!draft.flap_cooldown_enabled}
                    onChange={(e) => setDraft({ ...draft, flap_cooldown_enabled: e.target.checked })}
                  />{" "}
                  Cooldown after resolve
                </label>
                <span style={hintStyle}>
                  Prevents auto-create for the same root-cause key for a period after resolve.
                </span>
              </div>

              <div style={rowStyle}>
                <div style={labelStyle}>Cooldown window (minutes)</div>
                <input
                  type="number"
                  value={draft.cooldown_after_resolve_minutes}
                  min={1}
                  max={1440}
                  onChange={(e) =>
                    setDraft({ ...draft, cooldown_after_resolve_minutes: parseIntSafe(e.target.value, 10) })
                  }
                  style={inputStyle}
                />
                <span style={hintStyle}>Clamp: 1–1440. Default 10.</span>
              </div>

              <div style={{ height: 8 }} />

              <div style={rowStyle}>
                <label style={labelStyle}>
                  <input
                    type="checkbox"
                    checked={!!draft.flap_debounce_enabled}
                    onChange={(e) => setDraft({ ...draft, flap_debounce_enabled: e.target.checked })}
                  />{" "}
                  Debounce before auto-create
                </label>
                <span style={hintStyle}>Requires the critical state to be continuous for the debounce duration.</span>
              </div>

              <div style={rowStyle}>
                <div style={labelStyle}>Debounce duration (minutes)</div>
                <input
                  type="number"
                  value={draft.debounce_minutes}
                  min={1}
                  max={120}
                  onChange={(e) => setDraft({ ...draft, debounce_minutes: parseIntSafe(e.target.value, 5) })}
                  style={inputStyle}
                />
                <span style={hintStyle}>
                  Clamp: 1–120. Default matches critical duration when unset.
                </span>
              </div>
            </div>

            <div style={rowStyle}>
              <label style={labelStyle}>
                <input
                  type="checkbox"
                  checked={!!draft.auto_resolve_enabled}
                  onChange={(e) => setDraft({ ...draft, auto_resolve_enabled: e.target.checked })}
                />{" "}
                Auto-resolve incidents
              </label>
              <span style={hintStyle}>Resolves open/ack incidents when their root-cause is no longer active.</span>
            </div>

            <div style={rowStyle}>
              <div style={labelStyle}>Minimum open time (minutes)</div>
              <input
                type="number"
                value={draft.auto_min_open_minutes}
                min={1}
                max={1440}
                onChange={(e) => setDraft({ ...draft, auto_min_open_minutes: parseIntSafe(e.target.value, 5) })}
                style={inputStyle}
              />
              <span style={hintStyle}>Clamp: 1–1440. Default 5.</span>
            </div>

            <div style={{ height: 10 }} />

            <div style={rowStyle}>
              <div style={labelStyle}>Evaluator interval (seconds)</div>
              <input
                type="number"
                value={draft.auto_eval_interval_seconds}
                min={15}
                max={600}
                onChange={(e) => setDraft({ ...draft, auto_eval_interval_seconds: parseIntSafe(e.target.value, 60) })}
                style={inputStyle}
              />
              <span style={hintStyle}>Clamp: 15–600. Default 60. Lower = faster but higher CPU.</span>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
