// frontend-v2/src/pages/settings/PingSettingsPage.tsx

import { useEffect, useMemo, useState } from "react";
import {
  fetchPingProfile,
  fetchPingSettings,
  fetchPingStatus,
  patchPingRole,
  resetPingRole,
  addPingRole,
  deletePingRole,
  savePingSettings,
  startPingEngine,
  stopPingEngine,
  fetchPingPolicies,
  patchPingPolicy,
  type PingPolicyRow,
} from "../../api/ping.z4";
import type { SmartPingProfileResponse, RolePingSettings } from "../../models/PingSettings";
import { useToast } from "../../components/ui";
import { useActionDialogs } from "../../components/ui/useActionDialogs";

function HelpTip({ text }: { text: string }) {
  return (
    <span className="helpTip" tabIndex={0} aria-label={text}>
      <span className="helpTipIcon">i</span>
      <span className="helpTipBubble" role="tooltip">{text}</span>
    </span>
  );
}

type MainTab = "global" | "roles" | "probes" | "engine";

const DEFAULT_ROLE_IDS = new Set<string>([
  "client",
  "st_main",
  "st_secondary",
  "ap_main",
  "ap_secondary",
  "server",
]);

function cloneRoleSettings(x: RolePingSettings): RolePingSettings {
  return {
    // Ensure numeric fields are always numbers in state (never locale-formatted strings)
    IntervalSeconds: parseIntSafe(String((x as any).IntervalSeconds ?? ""), 0),
    OfflineAfter: parseIntSafe(String((x as any).OfflineAfter ?? ""), 0),
    RecoverAfter: parseIntSafe(String((x as any).RecoverAfter ?? ""), 0),
    BurstOnFail: x.BurstOnFail,
    BurstCount: parseIntSafe(String((x as any).BurstCount ?? ""), 0),
    ProbesPerCycle: parseIntSafe(String((x as any).ProbesPerCycle ?? ""), 1),
    LatencyGoodMaxMs: parseIntSafe(String((x as any).LatencyGoodMaxMs ?? ""), 50),
    LatencyWarnMaxMs: parseIntSafe(String((x as any).LatencyWarnMaxMs ?? ""), 150),
    LatencyDangerMaxMs: parseIntSafe(String((x as any).LatencyDangerMaxMs ?? ""), 500),
    LossGoodMaxPct: parseIntSafe(String((x as any).LossGoodMaxPct ?? ""), 5),
    LossWarnMaxPct: parseIntSafe(String((x as any).LossWarnMaxPct ?? ""), 15),
    LossDangerMaxPct: parseIntSafe(String((x as any).LossDangerMaxPct ?? ""), 40),
  };
}

function diffRoleSettings(a: RolePingSettings, b: RolePingSettings): Record<string, any> {
  const patch: Record<string, any> = {};
  if (a.IntervalSeconds !== b.IntervalSeconds) patch.IntervalSeconds = a.IntervalSeconds;
  if (a.OfflineAfter !== b.OfflineAfter) patch.OfflineAfter = a.OfflineAfter;
  if (a.RecoverAfter !== b.RecoverAfter) patch.RecoverAfter = a.RecoverAfter;
  if (a.BurstOnFail !== b.BurstOnFail) patch.BurstOnFail = a.BurstOnFail;
  if (a.BurstCount !== b.BurstCount) patch.BurstCount = a.BurstCount;
  if ((a as any).ProbesPerCycle !== (b as any).ProbesPerCycle) patch.ProbesPerCycle = (a as any).ProbesPerCycle;
  if ((a as any).LatencyGoodMaxMs !== (b as any).LatencyGoodMaxMs) patch.LatencyGoodMaxMs = (a as any).LatencyGoodMaxMs;
  if ((a as any).LatencyWarnMaxMs !== (b as any).LatencyWarnMaxMs) patch.LatencyWarnMaxMs = (a as any).LatencyWarnMaxMs;
  if ((a as any).LatencyDangerMaxMs !== (b as any).LatencyDangerMaxMs) patch.LatencyDangerMaxMs = (a as any).LatencyDangerMaxMs;
  if ((a as any).LossGoodMaxPct !== (b as any).LossGoodMaxPct) patch.LossGoodMaxPct = (a as any).LossGoodMaxPct;
  if ((a as any).LossWarnMaxPct !== (b as any).LossWarnMaxPct) patch.LossWarnMaxPct = (a as any).LossWarnMaxPct;
  if ((a as any).LossDangerMaxPct !== (b as any).LossDangerMaxPct) patch.LossDangerMaxPct = (a as any).LossDangerMaxPct;
  return patch;
}

// Some browsers localize <input type="number"> display (e.g., Arabic-Indic digits).
// We keep the UI + API strictly ASCII digits by normalizing any Arabic-Indic numerals.
function normalizeDigitsToAscii(s: string): string {
  return s
    .replace(/[٠-٩]/g, (d) => String("٠١٢٣٤٥٦٧٨٩".indexOf(d)))
    .replace(/[۰-۹]/g, (d) => String("۰۱۲۳۴۵۶۷۸۹".indexOf(d))); // Persian-Indic
}

function parseIntSafe(raw: string, fallback = 0): number {
  const s = normalizeDigitsToAscii(String(raw ?? "")).trim();
  if (s === "") return fallback;
  // keep digits only (avoid locale separators)
  const only = s.replace(/[^0-9]/g, "");
  if (only === "") return fallback;
  const n = Number(only);
  return Number.isFinite(n) ? n : fallback;
}

// Backend stores profile_json using Go struct field names (Mode/Global/ByRole/Groups/UpdatedAt).
// Do NOT send the UI response shape (mode/global/byRole/groups) directly, or LoadProfileFromDB()
// will not populate the struct after restart.
function toBackendProfilePayload(p: SmartPingProfileResponse, mode: string): Record<string, any> {
  return {
    Mode: mode,
    Global: p.global,
    ByRole: p.byRole,
    Groups: p.groups,
    UpdatedAt: p.updatedAt,
  };
}


function parseProbePolicy(row: PingPolicyRow) {
  let v: any = {};
  try { v = JSON.parse(row.probe_json || "{}"); } catch { v = {}; }
  const legacy = String(v.type ?? "").toLowerCase();
  return {
    icmp: typeof v.icmp === "boolean" ? v.icmp : legacy.includes("icmp"),
    tcp: typeof v.tcp === "boolean" ? v.tcp : legacy.includes("tcp"),
    tcpPorts: Array.isArray(v.tcpPorts) ? v.tcpPorts.join(",") : "",
    http: !!v.http,
    httpUrl: String(v.httpUrl ?? ""),
    httpTimeoutMs: parseIntSafe(String(v.httpTimeoutMs ?? "1500"), 1500),
  };
}

export default function PingSettingsPage() {
  const toast = useToast();
  const dialogs = useActionDialogs();
  const [profile, setProfile] = useState<SmartPingProfileResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<string | null>(null);

  const [modeDraft, setModeDraft] = useState<string>("smart");

  const [tab, setTab] = useState<MainTab>("roles");
  const roles = useMemo(() => Object.keys(profile?.byRole ?? {}), [profile]);

  const [roleTab, setRoleTab] = useState<string>("");
  const activeRoleSettings = useMemo(() => {
    if (!profile || !roleTab) return null;
    return profile.byRole[roleTab] ?? null;
  }, [profile, roleTab]);

  const [editRole, setEditRole] = useState<RolePingSettings | null>(null);
  const [busy, setBusy] = useState(false);
  const [useRoleIntervals, setUseRoleIntervals] = useState<boolean>(false);
  const [engineStartupMode, setEngineStartupMode] = useState<"autostart" | "manual" | "disabled">("autostart");
  const [engineStatus, setEngineStatus] = useState<{ running: boolean; mode: string; uptimeSeconds: number } | null>(null);
  const [globalDraft, setGlobalDraft] = useState<{ MaxProbesPerSecond: number; MaxConcurrency: number; TimeoutMs: number }>(
    { MaxProbesPerSecond: 0, MaxConcurrency: 0, TimeoutMs: 0 }
  );
  const [probePolicies, setProbePolicies] = useState<PingPolicyRow[]>([]);
  const [probePolicyId, setProbePolicyId] = useState<string>("");
  const [probeDraft, setProbeDraft] = useState<{icmp:boolean; tcp:boolean; tcpPorts:string; http:boolean; httpUrl:string; httpTimeoutMs:number}>({
    icmp: true, tcp: false, tcpPorts: "", http: false, httpUrl: "", httpTimeoutMs: 1500,
  });

  async function load(): Promise<SmartPingProfileResponse | null> {
    setLoading(true);
    setErr(null);
    try {
      const p = await fetchPingProfile();
      setProfile(p);
      // Keep editable copy of global limits (even if UI later decides to lock it)
      setGlobalDraft({
        MaxProbesPerSecond: parseIntSafe(String(p?.global?.MaxProbesPerSecond ?? 0), 0),
        MaxConcurrency: parseIntSafe(String(p?.global?.MaxConcurrency ?? 0), 0),
        TimeoutMs: parseIntSafe(String(p?.global?.TimeoutMs ?? 0), 0),
      });

      // Keep a local editable copy of mode (UI should not force smart).
      setModeDraft(String(p.mode ?? "smart"));

      // Load ping settings (use_role_intervals)
      try {
        const st = await fetchPingSettings();
        setUseRoleIntervals(!!st.use_role_intervals);
        setEngineStartupMode((st.engine_startup_mode as any) || "autostart");
      } catch {
        // ignore
      }

	  // Load engine runtime status
	  try {
		const st2 = await fetchPingStatus();
		setEngineStatus({ running: !!st2.running, mode: String(st2.mode ?? ""), uptimeSeconds: Number(st2.uptimeSeconds ?? 0) });
	  } catch {
		// ignore
	  }

      try {
        const policies = await fetchPingPolicies();
        setProbePolicies(policies);
        const selected = probePolicyId && policies.some((x) => x.id === probePolicyId) ? probePolicyId : (policies[0]?.id ?? "");
        setProbePolicyId(selected);
        const row = policies.find((x) => x.id === selected);
        if (row) loadProbeDraft(row);
      } catch {
        // Admin-only policy editor may be unavailable to non-admin sessions.
      }

      const r = Object.keys(p.byRole ?? {});
      if (!roleTab && r.length > 0) {
        setRoleTab(r[0]);
      } else if (roleTab && !p.byRole?.[roleTab] && r.length > 0) {
        setRoleTab(r[0]);
      }
      return p;
    } catch (e: any) {
      setErr(String(e?.message || e));
      return null;
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (!activeRoleSettings) {
      setEditRole(null);
      return;
    }
    setEditRole(cloneRoleSettings(activeRoleSettings));
  }, [activeRoleSettings]);

  function loadProbeDraft(row: PingPolicyRow) {
    setProbeDraft(parseProbePolicy(row));
  }

  async function onSaveProbePolicy() {
    if (!probePolicyId) return;
    const ports = probeDraft.tcpPorts.split(",").map((x) => Number(x.trim())).filter((n) => Number.isInteger(n) && n > 0 && n <= 65535);
    const payload = { icmp: probeDraft.icmp, tcp: probeDraft.tcp, tcpPorts: ports, http: probeDraft.http, httpUrl: probeDraft.httpUrl.trim(), httpTimeoutMs: probeDraft.httpTimeoutMs };
    setBusy(true);
    try {
      await patchPingPolicy(probePolicyId, JSON.stringify(payload));
      await load();
    } catch (e: any) { setErr(String(e?.message || e)); } finally { setBusy(false); }
  }

  async function onSaveRole() {
    if (!roleTab || !profile || !activeRoleSettings || !editRole) return;
    const patch = diffRoleSettings(editRole, activeRoleSettings);
    if (Object.keys(patch).length === 0) return;

    setBusy(true);
    try {
      await patchPingRole(roleTab, patch);
      await load();
    } catch (e: any) {
      toast.error(e?.message ?? "Failed to save role");
    } finally {
      setBusy(false);
    }
  }

  async function onResetRole() {
    if (!roleTab) return;
    if (!(await dialogs.confirm(`Reset settings for role "${roleTab}" to defaults?`, true))) return;

    setBusy(true);
    try {
      await resetPingRole(roleTab);
      await load();
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  async function onResetAllSmart() {
    if (!(await dialogs.confirm("This will reset ALL ping roles and global profile to SMART defaults. Continue?", true))) return;
    setBusy(true);
    try {
      await savePingSettings({ applySmart: true });
      const p = await load();
      const rs = Object.keys((p?.byRole ?? {}));
      setRoleTab(rs.includes("client") ? "client" : (rs[0] ?? ""));
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  async function onSaveMode() {
    if (!profile) return;
    const nextMode = (modeDraft || "").trim();
    if (!nextMode) return;
    setBusy(true);
    try {
      await savePingSettings({
        mode: nextMode,
        profile: toBackendProfilePayload(profile, nextMode),
      });
      await load();
    } catch (e: any) {
      toast.error(e?.message ?? "Failed to save mode");
    } finally {
      setBusy(false);
    }
  }

  async function onSaveGlobalLimits() {
    if (!profile) return;
    const nextMode = (modeDraft || String(profile.mode ?? "smart")).trim() || "smart";
    // Apply edits to profile copy
    const nextProfile: SmartPingProfileResponse = {
      ...profile,
      global: { ...globalDraft },
    };
    setBusy(true);
    try {
      await savePingSettings({
        mode: nextMode,
        profile: toBackendProfilePayload(nextProfile, nextMode),
      });
      await load();
    } catch (e: any) {
      toast.error(e?.message ?? "Failed to save global limits");
    } finally {
      setBusy(false);
    }
  }

  async function onSaveEngineStartupMode() {
    const v = String(engineStartupMode || "manual").toLowerCase().trim();
    if (v !== "autostart" && v !== "manual" && v !== "disabled") return;

    let msg = "";
    if (v === "autostart") msg = "Ping Engine will start automatically on application boot.\n(You can stop it anytime using Stop Engine).";
    if (v === "manual") msg = "Ping Engine will NOT auto-start. Use Start/Stop buttons to control it manually.";
    if (v === "disabled") msg = "Ping Engine stays stopped on boot and the Start button will be disabled.\nYou can re-enable it later by switching the startup mode.";

    if (!(await dialogs.confirm(`Confirm engine startup mode change?\n\n${msg}`, true))) return;

    setBusy(true);
    try {
      await savePingSettings({ engine_startup_mode: v });
      // Refresh engine status
      try {
        const st = await fetchPingStatus();
        setEngineStatus({ running: !!st.running, mode: String(st.mode ?? ""), uptimeSeconds: Number(st.uptimeSeconds ?? 0) });
      } catch {
        // ignore
      }
      toast.success("Engine startup setting saved.");
    } catch (e: any) {
      toast.error(e?.message ?? "Failed to save engine settings");
    } finally {
      setBusy(false);
    }
  }

  async function onStartEngine() {
    if (engineStartupMode === "disabled") {
      toast.warning("Ping Engine is disabled. Change startup mode to Manual or Auto-start, then Save.");
      return;
    }
    setBusy(true);
    try {
      await startPingEngine();
      const st = await fetchPingStatus();
      setEngineStatus({ running: !!st.running, mode: String(st.mode ?? ""), uptimeSeconds: Number(st.uptimeSeconds ?? 0) });
    } catch (e: any) {
      toast.error(e?.message ?? "Failed to start engine");
    } finally {
      setBusy(false);
    }
  }

  async function onStopEngine() {
    setBusy(true);
    try {
      await stopPingEngine();
      const st = await fetchPingStatus();
      setEngineStatus({ running: !!st.running, mode: String(st.mode ?? ""), uptimeSeconds: Number(st.uptimeSeconds ?? 0) });
    } catch (e: any) {
      toast.error(e?.message ?? "Failed to stop engine");
    } finally {
      setBusy(false);
    }
  }

  async function onAddRole() {
    if (!profile) return;

    if (!(await dialogs.confirm("Are you sure you want to add a role manually?"))) return;

    const nameRaw = await dialogs.prompt("New role name", "");
    if (!nameRaw) return;

    const roleName = nameRaw.trim();
    if (!roleName) return;

    // Use the entered name directly as the role key (no separate user-visible ID)
    const roleId = roleName;

    if (profile.byRole?.[roleId]) {
      setErr("role_already_exists");
      return;
    }

    try {
      setBusy(true);
      await addPingRole(roleId, roleTab || "");
      const p = await load();
      if (p?.byRole?.[roleId]) setRoleTab(roleId);
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  async function onDeleteRole() {
    if (!roleTab) return;

    const roleKey = roleTab.toLowerCase();
    if (DEFAULT_ROLE_IDS.has(roleKey)) {
      setErr("default_role_protected");
      return;
    }

    if (!(await dialogs.confirm(`Delete role "${roleTab}"?`, true))) return;

    try {
      setBusy(true);
      await deletePingRole(roleTab);
      const p = await load();
      const roles = Object.keys((p?.byRole ?? {}));
      setRoleTab(roles.includes("client") ? "client" : (roles[0] ?? ""));
    } catch (e: any) {
      setErr(String(e?.message || e));
    } finally {
      setBusy(false);
    }
  }

  if (loading) {
    return <div style={{ padding: 16 }}>Loading...</div>;
  }

  if (err) {
    return (
      <div style={{ padding: 16 }}>
        <h1>Ping Settings</h1>
        <div className="text-red-500">{err}</div>
        <button className="px-3 py-2 rounded bg-gray-800 border border-gray-700 text-gray-200" onClick={load}>
          Retry
        </button>
      </div>
    );
  }

  return (
    <div className="pingSettingsPage" style={{ padding: 16 }}>
      {dialogs.node}
      <div className="pingHeader">
        <div>
          <div className="dashTitle3d">Ping Settings</div>
          <div className="pingSubTitle">
            Configure ping thresholds, per-role behavior, and engine control.
          </div>
        </div>

        <div className="pingHeaderRight">
          <div className="pingMeta">Updated: {profile?.updatedAt}</div>

          <div className="pingModeBox">
            <span className="pingModeLabel">Mode</span>
            <select
              className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
              value={modeDraft}
              onChange={(e) => setModeDraft(e.target.value)}
              disabled={busy}
            >
              <option value="smart">smart</option>
              <option value="manual">manual</option>
            </select>
            <button
              className="px-3 py-2 rounded bg-gray-800 border border-gray-700 text-gray-200 disabled:opacity-60"
              onClick={onSaveMode}
              disabled={busy || !profile || String(profile.mode ?? "") === String(modeDraft ?? "")}
            >
              Save Mode
            </button>
          </div>
        </div>
      </div>


      <div className="flex gap-2 mb-4">
        <button
          className={`px-3 py-2 rounded border ${
            tab === "global" ? "bg-gray-800 border-gray-600 text-white" : "bg-gray-900 border-gray-800 text-gray-300"
          }`}
          onClick={() => setTab("global")}
        >
          Global
        </button>

        <button
          className={`px-3 py-2 rounded border ${
            tab === "roles" ? "bg-gray-800 border-gray-600 text-white" : "bg-gray-900 border-gray-800 text-gray-300"
          }`}
          onClick={() => setTab("roles")}
        >
          Roles
        </button>

        <button
          className={`px-3 py-2 rounded border ${
            tab === "probes" ? "bg-gray-800 border-gray-600 text-white" : "bg-gray-900 border-gray-800 text-gray-300"
          }`}
          onClick={() => setTab("probes")}
          disabled={busy}
        >
          Probe Policies
        </button>

        <button
          className={`px-3 py-2 rounded border ${
            tab === "engine" ? "bg-gray-800 border-gray-600 text-white" : "bg-gray-900 border-gray-800 text-gray-300"
          }`}
          onClick={() => setTab("engine")}
        >
          Engine Control
        </button>
      </div>

      {tab === "engine" && (
        <div className="space-y-4" style={{ maxWidth: 720 }}>
          <div className="text-gray-300 font-semibold">Ping Engine Manager</div>
          <div className="text-gray-400 text-sm">
            Control how the Ping Engine starts (auto-start / manual / disabled) and view live engine status.
          </div>

          <div className="flex items-center gap-3 flex-wrap">
            <div className="text-gray-300">
              Status:{" "}
              <span className={engineStatus?.running ? "text-green-400" : "text-red-400"}>
                {engineStatus?.running ? "RUNNING" : "STOPPED"}
              </span>
            </div>
            <div className="text-gray-400">Uptime: {engineStatus?.uptimeSeconds ?? 0}s</div>
            <div className="text-gray-400">Mode: {engineStatus?.mode ?? ""}</div>

            <button
              className="px-3 py-2 rounded bg-gray-800 border border-gray-700 text-gray-200 disabled:opacity-60"
              onClick={async () => {
                try {
                  setBusy(true);
                  const st = await fetchPingStatus();
                  setEngineStatus({ running: !!st.running, mode: String(st.mode ?? ""), uptimeSeconds: Number(st.uptimeSeconds ?? 0) });
                } catch {
                  // ignore
                } finally {
                  setBusy(false);
                }
              }}
              disabled={busy}
            >
              Refresh Status
            </button>
          </div>

          <div className="rounded border border-gray-800 bg-gray-900 p-4 space-y-2">
            <div className="text-gray-200 font-semibold">Startup behavior</div>

            <label className="flex items-start gap-2">
              <input
                type="radio"
                checked={engineStartupMode === "autostart"}
                onChange={() => setEngineStartupMode("autostart")}
                disabled={busy}
              />
              <div>
                <div className="text-gray-200">Auto-start on boot</div>
                <div className="text-gray-400 text-sm">Starts automatically when the application boots.</div>
              </div>
            </label>

            <label className="flex items-start gap-2">
              <input
                type="radio"
                checked={engineStartupMode === "manual"}
                onChange={() => setEngineStartupMode("manual")}
                disabled={busy}
              />
              <div>
                <div className="text-gray-200">Manual</div>
                <div className="text-gray-400 text-sm">Does not auto-start. Use Start/Stop controls.</div>
              </div>
            </label>

            <label className="flex items-start gap-2">
              <input
                type="radio"
                checked={engineStartupMode === "disabled"}
                onChange={() => setEngineStartupMode("disabled")}
                disabled={busy}
              />
              <div>
                <div className="text-gray-200">Disabled</div>
                <div className="text-gray-400 text-sm">Stays stopped on boot (Start button disabled).</div>
              </div>
            </label>

            <div className="flex items-center gap-2 pt-2">
              <button
                className="px-3 py-2 rounded border bg-green-700 text-white disabled:opacity-60"
                onClick={onSaveEngineStartupMode}
                disabled={busy}
              >
                Save Startup Setting
              </button>
            </div>
          </div>

          <div className="flex items-center gap-2 flex-wrap">
            <button
              className="px-3 py-2 rounded border bg-blue-700 text-white disabled:opacity-60"
              onClick={onStartEngine}
              disabled={busy || engineStartupMode === "disabled"}
              title={engineStartupMode === "disabled" ? "Change startup mode from Disabled to start the engine" : ""}
            >
              Start Engine
            </button>

            <button
              className="px-3 py-2 rounded border bg-red-700 text-white disabled:opacity-60"
              onClick={onStopEngine}
              disabled={busy}
            >
              Stop Engine
            </button>
          </div>
        </div>
      )}

      {tab === "global" && (
        <div className="space-y-3">
          <div className="text-gray-300 font-semibold">Global limits</div>
          <div className="text-gray-400 text-sm">These limits are enforced by the monitoring engine in both Smart and Manual modes.</div>
          <div className="grid gap-3" style={{ maxWidth: 520 }}>
            <label className="flex flex-col gap-1">
              <span className="text-gray-300">
                Max Probes / Second <HelpTip text="Global rate limit: maximum ping probes allowed per second." />
              </span>
              <input
                className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                type="text"
                inputMode="numeric"
                pattern="[0-9]*"
                lang="en"
                dir="ltr"
                value={String(globalDraft.MaxProbesPerSecond ?? 0)}
                onChange={(e) => setGlobalDraft({ ...globalDraft, MaxProbesPerSecond: parseIntSafe(e.target.value, 0) })}
                disabled={busy}
              />
            </label>

            <label className="flex flex-col gap-1">
              <span className="text-gray-300">
                Max Concurrency <HelpTip text="Global cap on how many ping probes can run in parallel." />
              </span>
              <input
                className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                type="text"
                inputMode="numeric"
                pattern="[0-9]*"
                lang="en"
                dir="ltr"
                value={String(globalDraft.MaxConcurrency ?? 0)}
                onChange={(e) => setGlobalDraft({ ...globalDraft, MaxConcurrency: parseIntSafe(e.target.value, 0) })}
                disabled={busy}
              />
            </label>

            <label className="flex flex-col gap-1">
              <span className="text-gray-300">
                Timeout (ms) <HelpTip text="Probe timeout in milliseconds before it's counted as failed." />
              </span>
              <input
                className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                type="text"
                inputMode="numeric"
                pattern="[0-9]*"
                lang="en"
                dir="ltr"
                value={String(globalDraft.TimeoutMs ?? 0)}
                onChange={(e) => setGlobalDraft({ ...globalDraft, TimeoutMs: parseIntSafe(e.target.value, 0) })}
                disabled={busy}
              />
            </label>
          </div>

          <button
            className="px-3 py-2 rounded border bg-green-700 text-white disabled:opacity-60"
            disabled={busy}
            onClick={onSaveGlobalLimits}
            title="Global limits are enforced in both Smart and Manual modes."
          >
            Save Global Limits
          </button>

          <div className="mt-4 space-y-3" style={{ maxWidth: 520 }}>
            <label className="flex items-center gap-2">
              <input
                type="checkbox"
                checked={useRoleIntervals}
                onChange={(e) => setUseRoleIntervals(e.target.checked)}
                disabled={busy}
              />
              <span className="text-gray-200">
                Use role intervals <HelpTip text="If enabled, each role uses its own Interval Seconds. If disabled, global scheduling is used." />
              </span>
            </label>

            <button
              className="px-3 py-2 rounded border bg-gray-800 border-gray-600 text-white"
              disabled={busy}
              onClick={async () => {
                try {
                  setBusy(true);
                  await savePingSettings({ use_role_intervals: useRoleIntervals });
                  await load();
                } catch (e: any) {
                  setErr(String(e?.message || e));
                } finally {
                  setBusy(false);
                }
              }}
            >
              Save Global
            </button>
          </div>

        </div>
      )}

      {tab === "probes" && (
        <div className="space-y-4" style={{ maxWidth: 720 }}>
          <div className="text-gray-300">Configure the actual reachability sequence used by managed devices. Order is ICMP → TCP ports → HTTP.</div>
          <select className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200" value={probePolicyId} onChange={(e) => { const id=e.target.value; setProbePolicyId(id); const row=probePolicies.find((x)=>x.id===id); if(row) loadProbeDraft(row); }}>
            {probePolicies.map((p) => <option key={p.id} value={p.id}>{p.name || p.id} ({p.id})</option>)}
          </select>
          <label className="flex items-center gap-2"><input type="checkbox" checked={probeDraft.icmp} onChange={(e)=>setProbeDraft({...probeDraft,icmp:e.target.checked})}/><span>ICMP</span></label>
          <label className="flex items-center gap-2"><input type="checkbox" checked={probeDraft.tcp} onChange={(e)=>setProbeDraft({...probeDraft,tcp:e.target.checked})}/><span>TCP fallback</span></label>
          <label className="flex flex-col gap-1"><span>TCP ports (comma separated)</span><input className="px-3 py-2 rounded bg-gray-900 border border-gray-700" value={probeDraft.tcpPorts} onChange={(e)=>setProbeDraft({...probeDraft,tcpPorts:e.target.value})} placeholder="80,443"/></label>
          <label className="flex items-center gap-2"><input type="checkbox" checked={probeDraft.http} onChange={(e)=>setProbeDraft({...probeDraft,http:e.target.checked})}/><span>HTTP fallback</span></label>
          <label className="flex flex-col gap-1"><span>HTTP URL / path</span><input className="px-3 py-2 rounded bg-gray-900 border border-gray-700" value={probeDraft.httpUrl} onChange={(e)=>setProbeDraft({...probeDraft,httpUrl:e.target.value})} placeholder="/ or http://{ip}/health"/><span className="text-xs text-gray-500">Empty = http://device-ip/. Absolute URLs must target the managed device IP or use {'{ip}'}.</span></label>
          <label className="flex flex-col gap-1"><span>HTTP timeout (ms)</span><input className="px-3 py-2 rounded bg-gray-900 border border-gray-700" value={String(probeDraft.httpTimeoutMs)} onChange={(e)=>setProbeDraft({...probeDraft,httpTimeoutMs:parseIntSafe(e.target.value,1500)})}/></label>
          <button className="px-3 py-2 rounded bg-green-700 text-white disabled:opacity-60" onClick={onSaveProbePolicy} disabled={busy || !probePolicyId}>Save Probe Policy</button>
        </div>
      )}

      {tab === "roles" && (
        <div className="space-y-3">
          <div className="flex items-center gap-2 flex-wrap">
            <span className="text-gray-300">Role</span>

            <select
              className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
              value={roleTab}
              onChange={(e) => setRoleTab(e.target.value)}
              disabled={busy}
            >
              {roles.map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
              ))}
            </select>

            <button
              className="px-3 py-2 rounded bg-gray-800 border border-gray-700 text-gray-200 disabled:opacity-60"
              onClick={load}
              disabled={busy}
            >
              Reload
            </button>

            <button
              className="px-3 py-2 rounded bg-gray-800 border border-gray-700 text-gray-200 disabled:opacity-60"
              onClick={onAddRole}
              disabled={busy}
            >
              Add Role
            </button>

            <button
              className="px-3 py-2 rounded bg-red-700 text-white disabled:opacity-60"
              onClick={onDeleteRole}
              disabled={busy || !roleTab}
            >
              Delete Role
            </button>

            <button
              className="px-3 py-2 rounded bg-green-700 text-white disabled:opacity-60"
              onClick={onSaveRole}
              disabled={busy || !editRole || !activeRoleSettings || Object.keys(diffRoleSettings(editRole!, activeRoleSettings!)).length === 0}
            >
              Save
            </button>

            <button
              className="px-3 py-2 rounded bg-gray-700 text-white disabled:opacity-60"
              onClick={onResetRole}
              disabled={busy || !roleTab}
            >
              Reset Role
            </button>

            <button
              className="px-3 py-2 rounded bg-red-800 text-white disabled:opacity-60"
              onClick={onResetAllSmart}
              disabled={busy}
              title="Reset ALL roles & profile to smart defaults"
            >
              Reset ALL (Smart Defaults)
            </button>
          </div>

          {!editRole ? (
            <div className="text-gray-400">Select a role to view settings.</div>
          ) : (
            <div className="grid gap-3" style={{ maxWidth: 520 }}>
              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Interval Seconds <HelpTip text="How often this role is probed (seconds)." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.IntervalSeconds ?? 0)}
                  onChange={(e) => setEditRole({ ...editRole, IntervalSeconds: parseIntSafe(e.target.value, 0) })}
                  disabled={busy}
                />
              </label>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Offline After (fails) <HelpTip text="Mark device OFFLINE after this many consecutive failed intervals." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.OfflineAfter ?? 0)}
                  onChange={(e) => setEditRole({ ...editRole, OfflineAfter: parseIntSafe(e.target.value, 0) })}
                  disabled={busy}
                />
              </label>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Recover After (successes) <HelpTip text="Return to ONLINE after this many consecutive successful intervals." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.RecoverAfter ?? 0)}
                  onChange={(e) => setEditRole({ ...editRole, RecoverAfter: parseIntSafe(e.target.value, 0) })}
                  disabled={busy}
                />
              </label>

              <label className="flex items-center gap-2">
                <input
                  type="checkbox"
                  checked={!!editRole.BurstOnFail}
                  onChange={(e) => setEditRole({ ...editRole, BurstOnFail: e.target.checked })}
                  disabled={busy}
                />
                <span className="text-gray-300">
                  Burst On Fail <HelpTip text="When enabled, run up to Burst Count extra probes after a failed monitoring cycle. The burst stops on first success and does not count as multiple OfflineAfter intervals." />
                </span>
              </label>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Burst Count <HelpTip text="How many extra probes to run when Burst On Fail is enabled." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.BurstCount ?? 0)}
                  onChange={(e) => setEditRole({ ...editRole, BurstCount: parseIntSafe(e.target.value, 0) })}
                  disabled={busy}
                />
              </label>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Probes Per Cycle <HelpTip text="How many probes run inside each interval cycle (1 = legacy behavior)." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.ProbesPerCycle ?? 1)}
                  onChange={(e) => setEditRole({ ...editRole, ProbesPerCycle: parseIntSafe(e.target.value, 1) })}
                  disabled={busy}
                />
                <span className="text-gray-500 text-xs" aria-hidden="true"></span>
              </label>

              <div className="mt-2 text-gray-300 font-semibold">RTT Thresholds (ms)</div>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Good Max (ms) <HelpTip text="RTT up to this value is considered GOOD (similar to CLI ping time=...)." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.LatencyGoodMaxMs ?? 50)}
                  onChange={(e) => setEditRole({ ...editRole, LatencyGoodMaxMs: parseIntSafe(e.target.value, 50) })}
                  disabled={busy}
                />
                <span className="text-gray-500 text-xs" aria-hidden="true"></span>
              </label>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Warning Max (ms) <HelpTip text="RTT above Good Max and up to this value is considered WARNING." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.LatencyWarnMaxMs ?? 150)}
                  onChange={(e) => setEditRole({ ...editRole, LatencyWarnMaxMs: parseIntSafe(e.target.value, 150) })}
                  disabled={busy}
                />
                <span className="text-gray-500 text-xs" aria-hidden="true"></span>
              </label>

              <label className="flex flex-col gap-1">
                <span className="text-gray-300">
                  Danger Max (ms) <HelpTip text="RTT above Warning Max and up to this value is considered DANGER (above is CRITICAL)." />
                </span>
                <input
                  className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200"
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  lang="en"
                  dir="ltr"
                  value={String(editRole.LatencyDangerMaxMs ?? 500)}
                  onChange={(e) => setEditRole({ ...editRole, LatencyDangerMaxMs: parseIntSafe(e.target.value, 500) })}
                  disabled={busy}
                />
                <span className="text-gray-500 text-xs" aria-hidden="true"></span>
              </label>

              <div className="mt-2 text-gray-300 font-semibold">Packet Loss Thresholds (%)</div>

              <label className="flex flex-col gap-1"><span className="text-gray-300">Good Max (%)</span><input className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200" value={String(editRole.LossGoodMaxPct ?? 5)} onChange={(e)=>setEditRole({...editRole,LossGoodMaxPct:parseIntSafe(e.target.value,5)})} disabled={busy}/></label>
              <label className="flex flex-col gap-1"><span className="text-gray-300">Warning Max (%)</span><input className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200" value={String(editRole.LossWarnMaxPct ?? 15)} onChange={(e)=>setEditRole({...editRole,LossWarnMaxPct:parseIntSafe(e.target.value,15)})} disabled={busy}/></label>
              <label className="flex flex-col gap-1"><span className="text-gray-300">Danger Max (%)</span><input className="px-3 py-2 rounded bg-gray-900 border border-gray-700 text-gray-200" value={String(editRole.LossDangerMaxPct ?? 40)} onChange={(e)=>setEditRole({...editRole,LossDangerMaxPct:parseIntSafe(e.target.value,40)})} disabled={busy}/></label>

              <div className="text-gray-400">
                Save uses a safe PATCH contract (diff only). No full profile overwrite.
              </div>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
