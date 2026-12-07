import { useEffect, useMemo, useState } from "react";
import { fetchAuditPage } from "../../api/audit.z4";
import { adminAuditClear, adminAuditPurge, adminUpdateAuditConfig, fetchAuditConfig } from "../../api/audit_config.z4";
import type { AuditPage, AuditRow } from "../../api/audit.z4";
import type { AuditConfig } from "../../api/audit_config.z4";
import { useActionDialogs } from "../../components/ui/useActionDialogs";

type TabKey = "trusted" | "groups" | "technology";

const TABS: { key: TabKey; label: string }[] = [
	{ key: "trusted", label: "Trusted" },
	{ key: "groups", label: "Groups" },
	{ key: "technology", label: "Technology" },
];

function safeParseJSON(s: string): any {
	if (!s) return null;
	try {
		return JSON.parse(s);
	} catch {
		return null;
	}
}

function compactSummary(row: AuditRow): string {
	const after = safeParseJSON(row.after_json);
	const before = safeParseJSON(row.before_json);
	const obj = after || before;
	if (!obj || typeof obj !== "object") return "";
	// Best-effort summaries (no assumptions): pick common keys if present.
	const parts: string[] = [];
	for (const k of ["name", "title", "mac", "id", "group_type", "role", "firmware"]) {
		if (obj && obj[k] != null && String(obj[k]).trim() !== "") {
			parts.push(`${k}: ${String(obj[k])}`);
		}
	}
	return parts.slice(0, 2).join(" • ");
}

export default function AuditPage() {
  const dialogs = useActionDialogs();
	const [cfg, setCfg] = useState<AuditConfig | null>(null);
	const [cfgLoading, setCfgLoading] = useState(false);
	const [cfgErr, setCfgErr] = useState<string>("");
	const [cfgSaving, setCfgSaving] = useState(false);
	const [cfgMsg, setCfgMsg] = useState<string>("");
	const [retentionDays, setRetentionDays] = useState<number>(7);
	const [purgeIntervalHours, setPurgeIntervalHours] = useState<number>(168);
	const [purgeOnStart, setPurgeOnStart] = useState<boolean>(false);
	const [auditEnabled, setAuditEnabled] = useState<boolean>(true);

	const [tab, setTab] = useState<TabKey>("trusted");
	const [loading, setLoading] = useState(false);
	const [err, setErr] = useState<string>("");
	const [page, setPage] = useState<AuditPage>({ items: [], total: 0, limit: 50, offset: 0, has_more: false });
	const [limit, setLimit] = useState<number>(50);
	const [offset, setOffset] = useState<number>(0);
	const [entityId, setEntityId] = useState<string>("");
	const [search, setSearch] = useState<string>("");
	const [expanded, setExpanded] = useState<Record<string, boolean>>({});

	async function load(nextOffset: number) {
		setErr("");
		setLoading(true);
		try {
			const p = await fetchAuditPage(tab, entityId.trim(), limit, nextOffset);
			setPage(p);
			setOffset(nextOffset);
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	async function loadConfig() {
		setCfgErr("");
		setCfgMsg("");
		setCfgLoading(true);
		try {
			const c = await fetchAuditConfig();
			setCfg(c);
			setRetentionDays(c.retention_days || 7);
			setPurgeIntervalHours(c.purge_interval_hours || 168);
			setPurgeOnStart(Boolean(c.purge_on_start));
			setAuditEnabled(Boolean(c.enabled));
		} catch (e: any) {
			setCfgErr(e?.message || String(e));
		} finally {
			setCfgLoading(false);
		}
	}

	async function saveConfig() {
		setCfgErr("");
		setCfgMsg("");
		setCfgSaving(true);
		try {
			await adminUpdateAuditConfig({
				enabled: auditEnabled,
				retention_days: Math.max(1, Math.min(365, Number(retentionDays) || 7)),
				purge_interval_hours: Math.max(1, Math.min(24 * 365, Number(purgeIntervalHours) || 168)),
				purge_on_start: Boolean(purgeOnStart),
			});
			await loadConfig();
			setCfgMsg("Saved.");
		} catch (e: any) {
			setCfgErr(e?.message || String(e));
		} finally {
			setCfgSaving(false);
		}
	}

	async function doPurge(dryRun: boolean) {
		setCfgErr("");
		setCfgMsg("");
		setCfgSaving(true);
		try {
			const res = await adminAuditPurge(Math.max(1, Number(retentionDays) || 7), dryRun);
			setCfgMsg(dryRun ? `Dry-run: would delete ${res.older_than_count} rows` : `Deleted ${res.deleted} rows`);
			await load(0);
		} catch (e: any) {
			setCfgErr(e?.message || String(e));
		} finally {
			setCfgSaving(false);
		}
	}

	async function doClear(dryRun: boolean) {
		setCfgErr("");
		setCfgMsg("");
		setCfgSaving(true);
		try {
			const res = await adminAuditClear(dryRun);
			setCfgMsg(dryRun ? `Dry-run: would delete ${res.deleted} rows` : `Deleted ${res.deleted} rows`);
			await load(0);
		} catch (e: any) {
			setCfgErr(e?.message || String(e));
		} finally {
			setCfgSaving(false);
		}
	}

	useEffect(() => {
		load(0);
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [tab, limit, entityId]);

	useEffect(() => {
		loadConfig();
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, []);

	const filtered = useMemo(() => {
		const q = search.trim().toLowerCase();
		if (!q) return page.items || [];
		return (page.items || []).filter((r) => {
			const hay = [r.action, r.entity_id, r.created_at, r.before_json, r.after_json, r.meta_json].join(" ").toLowerCase();
			return hay.includes(q);
		});
	}, [page.items, search]);

	const start = page.total ? Math.min(page.total, offset + 1) : 0;
	const end = Math.min(page.total || 0, offset + (page.items?.length || 0));

	return (
		<div className="trustedPage" style={{ padding: 16 }}>
            {dialogs.node}
			<div style={{ border: "1px solid #334155", borderRadius: 12, padding: 12, background: "#0b1220" }}>
				<div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12, flexWrap: "wrap" }}>
					<div>
						<div className="dashTitle3d">Audit Log</div>
						<div className="pageSubtitle">Review configuration changes and administrative actions.</div>
					</div>
					<div style={{ display: "flex", gap: 8, alignItems: "center" }}>
						<label style={{ display: "flex", gap: 6, alignItems: "center", fontSize: 12, opacity: 0.9 }}>
							<input type="checkbox" checked={auditEnabled} onChange={(e) => setAuditEnabled(e.target.checked)} />
							Enable Audit
						</label>
						<button
							onClick={saveConfig}
							disabled={cfgSaving || !cfg?.admin_enabled}
							style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#111827", color: "#e2e8f0", cursor: "pointer" }}
						>
							{cfgSaving ? "Saving…" : "Save"}
						</button>
						<button
							onClick={loadConfig}
							disabled={cfgLoading}
							style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", cursor: "pointer" }}
						>
							Reload
						</button>
					</div>
				</div>

				<div style={{ display: "flex", gap: 12, marginTop: 12, flexWrap: "wrap" }}>
					<div style={{ display: "flex", gap: 8, alignItems: "center" }}>
						<label style={{ fontSize: 12, opacity: 0.8 }}>Retention days</label>
						<input
							type="number"
							min={1}
							max={365}
							value={retentionDays}
							onChange={(e) => setRetentionDays(Number(e.target.value))}
							style={{ width: 90 }}
						/>
					</div>
					<div style={{ display: "flex", gap: 8, alignItems: "center" }}>
						<label style={{ fontSize: 12, opacity: 0.8 }}>Purge interval (hours)</label>
						<input
							type="number"
							min={1}
							max={24 * 365}
							value={purgeIntervalHours}
							onChange={(e) => setPurgeIntervalHours(Number(e.target.value))}
							style={{ width: 120 }}
						/>
					</div>
					<label style={{ display: "flex", gap: 6, alignItems: "center", fontSize: 12, opacity: 0.9 }}>
						<input type="checkbox" checked={purgeOnStart} onChange={(e) => setPurgeOnStart(e.target.checked)} />
						Purge on start
					</label>
				</div>

				<div style={{ display: "flex", gap: 8, marginTop: 12, flexWrap: "wrap" }}>
					<button
						onClick={() => doPurge(true)}
						disabled={cfgSaving || !cfg?.admin_enabled}
						style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", cursor: "pointer" }}
					>
						Dry-run Purge
					</button>
					<button
						onClick={() => doPurge(false)}
						disabled={cfgSaving || !cfg?.admin_enabled}
						style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#111827", color: "#e2e8f0", cursor: "pointer" }}
					>
						Purge Now
					</button>
					<button
						onClick={async () => {
							if (!(await dialogs.confirm("Clear ALL audit logs?", true))) return;
							doClear(false);
						}}
						disabled={cfgSaving || !cfg?.admin_enabled}
						style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #7f1d1d", background: "#3f1111", color: "#fca5a5", cursor: "pointer" }}
					>
						Clear All
					</button>
				</div>

				{cfgErr ? <div style={{ marginTop: 10, color: "#fca5a5", whiteSpace: "pre-wrap" }}>{cfgErr}</div> : null}
				{cfgMsg ? <div style={{ marginTop: 10, color: "#86efac" }}>{cfgMsg}</div> : null}
			</div>

			<div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
				<h3 style={{ margin: 0, marginTop: 14 }}>Events</h3>
				<div style={{ display: "flex", gap: 8, alignItems: "center" }}>
					<label style={{ fontSize: 12, opacity: 0.8 }}>Page size</label>
					<select
						value={limit}
						onChange={(e) => {
							setLimit(Number(e.target.value));
							setOffset(0);
						}}
					>
						<option value={25}>25</option>
						<option value={50}>50</option>
						<option value={100}>100</option>
						<option value={200}>200</option>
					</select>
				</div>
			</div>

			<div style={{ display: "flex", gap: 8, marginTop: 12, flexWrap: "wrap", alignItems: "center" }}>
				{TABS.map((t) => (
					<button
						key={t.key}
						onClick={() => setTab(t.key)}
						style={{
							padding: "8px 10px",
							borderRadius: 8,
							border: "1px solid #334155",
							background: tab === t.key ? "#1d4ed8" : "#0b1220",
							color: "#e2e8f0",
							cursor: "pointer",
						}}
					>
						{t.label}
					</button>
				))}

				<input
					placeholder="Entity ID (optional)"
					value={entityId}
					onChange={(e) => setEntityId(e.target.value)}
					style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", minWidth: 220 }}
				/>
				<input
					placeholder="Search in current page"
					value={search}
					onChange={(e) => setSearch(e.target.value)}
					style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", minWidth: 260 }}
				/>
				<button
					onClick={() => load(0)}
					disabled={loading}
					style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", cursor: "pointer" }}
				>
					Refresh
				</button>
			</div>

			{err && <div style={{ marginTop: 10, color: "#fca5a5" }}>{err}</div>}

			<div style={{ marginTop: 12, display: "flex", justifyContent: "space-between", alignItems: "center" }}>
				<div style={{ fontSize: 12, opacity: 0.85 }}>
					{page.total ? (
						<>
							Showing <b>{start}</b>–<b>{end}</b> of <b>{page.total}</b> (filtered: <b>{filtered.length}</b>)
						</>
					) : (
						<>No audit items</>
					)}
				</div>
				<div style={{ display: "flex", gap: 8 }}>
					<button
						onClick={() => load(Math.max(0, offset - limit))}
						disabled={loading || offset === 0}
						style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", cursor: "pointer" }}
					>
						Prev
					</button>
					<button
						onClick={() => load(offset + limit)}
						disabled={loading || !page.has_more}
						style={{ padding: "8px 10px", borderRadius: 8, border: "1px solid #334155", background: "#0b1220", color: "#e2e8f0", cursor: "pointer" }}
					>
						Next
					</button>
				</div>
			</div>

			<div style={{ marginTop: 10, border: "1px solid #334155", borderRadius: 12, overflow: "hidden" }}>
				<div style={{ display: "grid", gridTemplateColumns: "180px 140px 1fr 1fr 70px", gap: 0, background: "#0f172a", color: "#e2e8f0", fontSize: 12 }}>
					<div style={{ padding: 10, opacity: 0.9 }}>Time</div>
					<div style={{ padding: 10, opacity: 0.9 }}>Action</div>
					<div style={{ padding: 10, opacity: 0.9 }}>Entity ID</div>
					<div style={{ padding: 10, opacity: 0.9 }}>Summary</div>
					<div style={{ padding: 10, opacity: 0.9 }}>JSON</div>
				</div>
				{filtered.map((r) => {
					const isOpen = !!expanded[r.id];
					return (
						<div key={r.id} style={{ borderTop: "1px solid #334155", background: "#0b1220", color: "#e2e8f0" }}>
							<div style={{ display: "grid", gridTemplateColumns: "180px 140px 1fr 1fr 70px" }}>
								<div style={{ padding: 10, fontSize: 12, opacity: 0.9 }}>{r.created_at || ""}</div>
								<div style={{ padding: 10, fontSize: 12 }}>
									<b>{r.action}</b>
								</div>
								<div style={{ padding: 10, fontSize: 12, fontFamily: "monospace" }}>{r.entity_id}</div>
								<div style={{ padding: 10, fontSize: 12, opacity: 0.9 }}>{compactSummary(r)}</div>
								<div style={{ padding: 10 }}>
									<button
										onClick={() => setExpanded((p) => ({ ...p, [r.id]: !p[r.id] }))}
										style={{ padding: "4px 8px", borderRadius: 6, border: "1px solid #334155", background: "#0f172a", color: "#e2e8f0", cursor: "pointer" }}
									>
										{isOpen ? "Hide" : "Show"}
									</button>
								</div>
							</div>
							{isOpen && (
								<div style={{ padding: 10, display: "grid", gridTemplateColumns: "1fr 1fr 1fr", gap: 10 }}>
									<div>
										<div style={{ fontSize: 12, opacity: 0.8, marginBottom: 4 }}>Before</div>
										<pre style={{ margin: 0, padding: 10, borderRadius: 10, border: "1px solid #334155", background: "#020617", overflow: "auto", maxHeight: 260 }}>
											{r.before_json || ""}
										</pre>
									</div>
									<div>
										<div style={{ fontSize: 12, opacity: 0.8, marginBottom: 4 }}>After</div>
										<pre style={{ margin: 0, padding: 10, borderRadius: 10, border: "1px solid #334155", background: "#020617", overflow: "auto", maxHeight: 260 }}>
											{r.after_json || ""}
										</pre>
									</div>
									<div>
										<div style={{ fontSize: 12, opacity: 0.8, marginBottom: 4 }}>Meta</div>
										<pre style={{ margin: 0, padding: 10, borderRadius: 10, border: "1px solid #334155", background: "#020617", overflow: "auto", maxHeight: 260 }}>
											{r.meta_json || ""}
										</pre>
									</div>
								</div>
							)}
						</div>
					);
				})}
			</div>
		</div>
	);
}
