import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { StatusPill } from "../../components/StatusPill";
import NotificationQueueOperations from "./NotificationQueueOperations";
import { fetchGroupsZ4, type GroupZ4 } from "../../api/groups.z4";
import { Button } from "../../components/ui";
import {
	devSendTestNotification,
	fetchTelegramConfig,
	fetchNotificationInboxPage,
	fetchNotificationSettings,
	fetchNotificationDeliveryStatus,
	markAllNotificationsRead,
	markNotificationRead,
	markNotificationUnread,
	saveTelegramConfig,
	saveNotificationSettings,
	sendTelegramTest,
} from "../../api/notifications.z4";

import type { NotificationDeliveryStatus, NotificationInboxItem, NotificationInboxPage, NotificationSetting, TelegramConfig } from "../../api/notifications.z4";

const isNotificationsEnabled = () => {
	const v = (import.meta as any).env?.VITE_NOTIFICATIONS_ENABLED;
	if (v == null || v === "") return true; // stable foundation: enabled by default
	return !(v === "0" || v === "false" || v === "off" || v === "no");
};

const isDevMode = () => {
	const v = (import.meta as any).env?.VITE_DEV_MODE;
	return v === "1" || v === "true" || v === "yes" || v === "on";
};

const isTelegramEnabled = () => {
	const v = (import.meta as any).env?.VITE_TELEGRAM_ENABLED;
	if (v == null || v === "") return true; // channel available by default (still needs config)
	return !(v === "0" || v === "false" || v === "off" || v === "no");
};

const DEFAULT_EVENTS = [
	{ key: "incident_created", label: "Incident created" },
	{ key: "incident_resolved", label: "Incident resolved" },
	{ key: "loop_started", label: "Network loop detected" },
	{ key: "loop_cleared", label: "Network loop cleared" },
	{ key: "traffic_quota", label: "Traffic plan remaining" },
];

export default function NotificationsPage() {
	const { t } = useTranslation();
	const enabled = useMemo(() => isNotificationsEnabled(), []);
	const devMode = useMemo(() => isDevMode(), []);
	const telegramEnabled = useMemo(() => isTelegramEnabled(), []);
	const [loading, setLoading] = useState(false);
	const [err, setErr] = useState<string>("");
	const [telegramStatus, setTelegramStatus] = useState<string>("");
	const [deliveryStatus, setDeliveryStatus] = useState<NotificationDeliveryStatus>({ pending: 0, sending: 0, sent: 0, retrying: 0, failed: 0 });
	const [items, setItems] = useState<NotificationSetting[]>([]);
	const [groups, setGroups] = useState<GroupZ4[]>([]);
	const [scopeEvent, setScopeEvent] = useState("incident_created");
	const [scopeGroupID, setScopeGroupID] = useState("");
	const [tg, setTg] = useState<TelegramConfig>({
		enabled: false,
		bot_token: "",
		bot_token_set: false,
		chat_ids: [],
		message_template_created: "",
		message_template_resolved: "",
	});
	const [inbox, setInbox] = useState<NotificationInboxItem[]>([]);
	const [page, setPage] = useState<NotificationInboxPage>({ items: [], total: 0, limit: 50, offset: 0, has_more: false });
	const [unreadOnly, setUnreadOnly] = useState(true);
	const [severityFilter, setSeverityFilter] = useState<string>("all");
	const [search, setSearch] = useState<string>("");
	const [autoRefresh, setAutoRefresh] = useState(true);
	const [pageSize, setPageSize] = useState<number>(50);
	const [offset, setOffset] = useState<number>(0);
	const [activeTab, setActiveTab] = useState<"inapp" | "telegram">("inapp");

	async function loadAll() {
		setErr("");
		setLoading(true);
		try {
			const s = await fetchNotificationSettings();
			setItems(s);
			try { setGroups((await fetchGroupsZ4()) || []); } catch { setGroups([]); }
			try {
				setDeliveryStatus(await fetchNotificationDeliveryStatus());
			} catch {
				// Delivery diagnostics are additive; keep the page usable if unavailable.
			}
			if (telegramEnabled) {
				try {
					const c = await fetchTelegramConfig();
					setTg(c);
					setTelegramStatus("");
				} catch (e: unknown) {
					const message = e instanceof Error ? e.message : String(e);
					setTelegramStatus(`Telegram config unavailable: ${message}`);
				}
			}
			const p = await fetchNotificationInboxPage(unreadOnly, pageSize, offset);
			setPage(p);
			setInbox(p.items || []);
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	async function loadInboxOnly(nextOffset?: number) {
		try {
			const off = typeof nextOffset === "number" ? nextOffset : offset;
			const p = await fetchNotificationInboxPage(unreadOnly, pageSize, off);
			setPage(p);
			setInbox(p.items || []);
		} catch {
			// best-effort: auto refresh should never break the page
		}
	}

	useEffect(() => {
		if (!enabled) return;
		loadAll();
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [enabled, unreadOnly, pageSize, offset]);

	useEffect(() => {
		if (!enabled) return;
		if (!autoRefresh) return;
		const id = window.setInterval(() => {
			// avoid hammering during actions
			if (document.hidden) return;
			if (loading) return;
			loadInboxOnly();
		}, 15000);
		return () => window.clearInterval(id);
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [enabled, autoRefresh, unreadOnly, loading, pageSize, offset]);

	useEffect(() => {
		if (!enabled) return;
		const id = window.setInterval(() => {
			if (!document.hidden) void fetchNotificationDeliveryStatus().then(setDeliveryStatus).catch(() => {});
		}, 15000);
		return () => window.clearInterval(id);
	}, [enabled]);

	useEffect(() => {
		// reset pagination when toggling filters that conceptually change the dataset
		setOffset(0);
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [unreadOnly, pageSize]);

	const filteredInbox = useMemo(() => {
		let arr = inbox;
		const sf = severityFilter.trim().toLowerCase();
		if (sf && sf !== "all") {
			arr = arr.filter((x) => (x.severity || "").toLowerCase() === sf);
		}
		const q = search.trim().toLowerCase();
		if (q) {
			arr = arr.filter((x) => {
				const t = `${x.title || ""} ${x.body || ""}`.toLowerCase();
				return t.includes(q);
			});
		}
		return arr;
	}, [inbox, severityFilter, search]);

	function getSetting(channel: "inapp" | "telegram", event_type: string): NotificationSetting {
		const found = items.find((x) => x.channel === channel && x.event_type === event_type && x.scope_type === "all");
		if (found) return found;
		return {
			id: "",
			enabled: channel === "inapp" && event_type === "traffic_quota" &&
				!items.some((x) => x.channel === channel && x.event_type === event_type),
			channel,
			event_type,
			scope_type: "all",
		};
	}

	function setEnabled(channel: "inapp" | "telegram", event_type: string, enabled: boolean) {
		const base = getSetting(channel, event_type);
		const next = items.filter(
			(x) => !(x.channel === channel && x.event_type === event_type && x.scope_type === "all")
		);
		next.push({ ...base, enabled });
		setItems(next);
	}

	function addScopedRule() {
		const group = groups.find((g) => g.id === scopeGroupID);
		if (!group || (group.group_type !== "location" && group.group_type !== "role")) return;
		const scopeType = group.group_type;
		setItems((prev) => {
			const matching = prev.find((row) => row.channel === activeTab && row.event_type === scopeEvent && row.scope_group_id === group.id);
			if (matching) return prev;
			return [...prev, {
				id: "", channel: activeTab, event_type: scopeEvent, enabled: true,
				scope_type: scopeType, scope_group_id: group.id,
			}];
		});
	}

	async function save() {
		setErr("");
		setLoading(true);
		try {
			// keep only non-empty event_type items (foundation)
			const cleaned = items.filter((x) => x.event_type && (x.channel === "inapp" || x.channel === "telegram"));
			if (telegramEnabled && activeTab === "telegram") {
				await saveTelegramConfig(tg);
			}
			await saveNotificationSettings(cleaned);
			await loadAll();
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	async function testNotify() {
		setErr("");
		setLoading(true);
		try {
			await devSendTestNotification();
			await loadAll();
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	async function testTelegram() {
		setErr("");
		setTelegramStatus("");
		setLoading(true);
		try {
			await sendTelegramTest();
			setTelegramStatus("Telegram test message delivered successfully.");
		} catch (e: any) {
			const message = e?.message || String(e);
			setTelegramStatus(`Telegram test failed: ${message}`);
			setErr(message);
		} finally {
			setLoading(false);
		}
	}

	async function markRead(id: string) {
		setErr("");
		setLoading(true);
		try {
			await markNotificationRead(id);
			await loadInboxOnly();
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	async function markUnread(id: string) {
		setErr("");
		setLoading(true);
		try {
			await markNotificationUnread(id);
			await loadInboxOnly();
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	async function markAllRead() {
		setErr("");
		setLoading(true);
		try {
			await markAllNotificationsRead();
			setOffset(0);
			await loadInboxOnly(0);
		} catch (e: any) {
			setErr(e?.message || String(e));
		} finally {
			setLoading(false);
		}
	}

	if (!enabled) {
		return (
			<div className="trustedPage" style={{ padding: 16, maxWidth: 980 }}>
				<div className="dashTitle3d">{t("notificationsUx.title")}</div>
      <div className="pageSubtitle">{t("notificationsUx.subtitle")}</div>
				<div style={{ opacity: 0.85 }}>
					Notifications is disabled by configuration.
					<div style={{ marginTop: 8, color: "#94a3b8", fontSize: 12 }}>Please contact your administrator to enable notifications.</div>
				</div>
			</div>
		);
	}

	return (
		<div className="trustedPage" style={{ padding: 16, maxWidth: 980 }}>
			<div className="dashTitle3d">{t("notificationsUx.title")}</div>
      <div className="pageSubtitle">{t("notificationsUx.subtitle")}</div>
      <div className="cxStateRail" style={{ marginBottom: 14 }}>
        <span className="cxStateRailLabel">Telegram</span>
        <StatusPill tone={tg.enabled ? "ok" : "muted"}>{tg.enabled ? t("status.enabled") : t("status.disabled")}</StatusPill>
        <StatusPill tone={tg.bot_token_set ? "ok" : "warning"}>{tg.bot_token_set ? t("notificationsUx.telegram_ready") : t("notificationsUx.telegram_missing")}</StatusPill>
        <StatusPill tone={(tg.chat_ids || []).length > 0 ? "info" : "unknown"}>{(tg.chat_ids || []).length} chat{(tg.chat_ids || []).length === 1 ? "" : "s"}</StatusPill>
        <span className="cxStateRailLabel">Queue</span>
        <StatusPill tone={deliveryStatus.retrying > 0 ? "warning" : deliveryStatus.pending > 0 || deliveryStatus.sending > 0 ? "info" : "ok"}>
          {deliveryStatus.pending + deliveryStatus.sending} pending
        </StatusPill>
        {deliveryStatus.retrying > 0 && <StatusPill tone="warning">{deliveryStatus.retrying} retrying</StatusPill>}
        {deliveryStatus.failed > 0 && <StatusPill tone="error">{deliveryStatus.failed} failed</StatusPill>}
      </div>
			{err && (
				<div style={{ background: "#7f1d1d", color: "#fff", padding: 10, borderRadius: 8, marginBottom: 12 }}>
					{err}
				</div>
			)}
			<NotificationQueueOperations onChange={async () => { setDeliveryStatus(await fetchNotificationDeliveryStatus()); }} />


			<div style={{ display: "flex", flexWrap: "wrap", gap: 12, alignItems: "center", marginBottom: 12 }}>
			<Button variant="primary" onClick={() => void save()} disabled={loading}>
					Save
			</Button>

				<div style={{ display: "flex", gap: 8, alignItems: "center" }}>
					<button
						onClick={() => setActiveTab("inapp")}
						disabled={loading}
						style={{
							padding: "6px 10px",
							borderRadius: 10,
							background: activeTab === "inapp" ? "#0b3b8f" : "#111827",
							border: "1px solid #1f2937",
						}}
					>
						In-app
					</button>
					{telegramEnabled && (
						<button
							onClick={() => setActiveTab("telegram")}
							disabled={loading}
							style={{
								padding: "6px 10px",
								borderRadius: 10,
								background: activeTab === "telegram" ? "#0b3b8f" : "#111827",
								border: "1px solid #1f2937",
							}}
						>
							Telegram
						</button>
					)}
				</div>

				{activeTab === "inapp" && (
					<>
						{devMode && (
							<button onClick={testNotify} disabled={loading}>
								Send test notification
							</button>
						)}
						<label style={{ display: "flex", gap: 8, alignItems: "center" }}>
							<input
								type="checkbox"
								checked={autoRefresh}
								onChange={(e) => setAutoRefresh(e.target.checked)}
							/>
							Auto refresh
						</label>
						<label style={{ display: "flex", gap: 8, alignItems: "center" }}>
							<input
								type="checkbox"
								checked={unreadOnly}
								onChange={(e) => setUnreadOnly(e.target.checked)}
							/>
							Unread only
						</label>
						<label style={{ display: "flex", gap: 8, alignItems: "center" }}>
							<span style={{ opacity: 0.85 }}>Severity</span>
							<select value={severityFilter} onChange={(e) => setSeverityFilter(e.target.value)}>
								<option value="all">All</option>
								<option value="info">info</option>
								<option value="warn">warn</option>
								<option value="critical">critical</option>
							</select>
						</label>
						<label style={{ display: "flex", gap: 8, alignItems: "center" }}>
							<span style={{ opacity: 0.85 }}>Search</span>
							<input
								value={search}
								onChange={(e) => setSearch(e.target.value)}
								placeholder="title/body"
								style={{ minWidth: 220 }}
							/>
						</label>
						<button onClick={loadAll} disabled={loading}>
							Refresh
						</button>
					</>
				)}
			</div>

			<div className="cxSectionCard" style={{ marginBottom: 14 }}>
				<div className="cxSectionTitle">Location and role rules</div>
				<p className="cxSectionHint">Send through this channel when the event includes a device in the selected group. Turn off the global rule for that event to receive only matching notifications.</p>
				<div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
					<select aria-label="Event for scoped rule" value={scopeEvent} onChange={(e) => setScopeEvent(e.target.value)}>
						{DEFAULT_EVENTS.map((e) => <option value={e.key} key={e.key}>{e.label}</option>)}
					</select>
					<select aria-label="Group for scoped rule" value={scopeGroupID} onChange={(e) => setScopeGroupID(e.target.value)}>
						<option value="">Select a location or role</option>
						{groups.filter((g) => g.group_type === "location" || g.group_type === "role").map((g) => <option value={g.id} key={g.id}>{g.name} ({g.group_type})</option>)}
					</select>
					<Button onClick={addScopedRule} disabled={!scopeGroupID || loading}>Add rule</Button>
				</div>
				{items.map((rule, index) => rule.scope_type !== "all" && rule.channel === activeTab && (
					<div key={`${rule.event_type}:${rule.scope_group_id}`} style={{ display: "flex", gap: 12, alignItems: "center", flexWrap: "wrap", marginTop: 8 }}>
						<label><input type="checkbox" checked={rule.enabled} onChange={(e) => setItems((prev) => prev.map((row, i) => i === index ? { ...row, enabled: e.target.checked } : row))} /> {DEFAULT_EVENTS.find((event) => event.key === rule.event_type)?.label || rule.event_type} · {groups.find((g) => g.id === rule.scope_group_id)?.name || rule.scope_group_id}</label>
						<Button variant="ghost" size="sm" onClick={() => setItems((prev) => prev.filter((_, i) => i !== index))}>Remove</Button>
					</div>
				))}
			</div>

			<div style={{ display: "grid", gridTemplateColumns: "1fr", gap: 10, marginBottom: 18 }}>
				{activeTab === "inapp" && (
					<div style={{ background: "#111827", borderRadius: 12, padding: 12 }}>
						<div style={{ fontWeight: 700, marginBottom: 8 }}>In-app events</div>
						{DEFAULT_EVENTS.map((ev) => {
						const st = getSetting("inapp", ev.key);
						return (
							<label key={ev.key} style={{ display: "flex", gap: 10, alignItems: "center", padding: "6px 0" }}>
								<input
									type="checkbox"
									checked={!!st.enabled}
									onChange={(e) => setEnabled("inapp", ev.key, e.target.checked)}
								/>
								<span>{ev.label}</span>
							</label>
						);
					})}
					</div>
				)}
				{telegramEnabled && activeTab === "telegram" && (
					<div className="cxSectionCard">
						<div className="cxSectionHeader">
                            <div>
							<div className="cxSectionTitle">Telegram channel</div>
                            <div className="cxSectionHint">{t("notificationsUx.secret_note")}</div>
                            </div>
							<button onClick={testTelegram} disabled={loading}>
								Send test message
							</button>
						</div>
						{telegramStatus && (
							<div style={{ marginBottom: 8, fontSize: 12, opacity: 0.9 }}>{telegramStatus}</div>
						)}
						<div style={{ display: "grid", gap: 8 }}>
							<label style={{ display: "flex", gap: 8, alignItems: "center" }}>
								<input
									type="checkbox"
									checked={!!tg.enabled}
									onChange={(e) => setTg({ ...tg, enabled: e.target.checked })}
								/>
								<span>Enable Telegram</span>
							</label>
							<label style={{ display: "grid", gap: 6 }}>
								<span style={{ opacity: 0.8, fontSize: 12 }}>
									Bot token {tg.bot_token_set ? "(configured)" : "(not configured)"}
								</span>
								<input
									type="password"
									autoComplete="new-password"
									value={tg.bot_token || ""}
									onChange={(e) => setTg({ ...tg, bot_token: e.target.value })}
									placeholder={tg.bot_token_set ? "Leave blank to keep current token" : "123456:ABC..."}
								/>
							</label>
							<label style={{ display: "grid", gap: 6 }}>
								<span style={{ opacity: 0.8, fontSize: 12 }}>Chat IDs (one per line)</span>
								<textarea
									value={(tg.chat_ids || []).join("\n")}
									onChange={(e) =>
										setTg({
											...tg,
											chat_ids: (e.target.value || "")
												.split("\n")
												.map((x) => x.trim())
												.filter(Boolean),
										})
									}
									rows={3}
									placeholder="e.g. 123456789\n-1001234567890"
								/>
							</label>
							<div style={{ marginTop: 10, opacity: 0.85, fontSize: 12 }}>
								<div style={{ fontWeight: 700, marginBottom: 6 }}>Telegram message templates</div>
								<div style={{ opacity: 0.8 }}>
									Supported placeholders: <code>{"{{device.name}}"}</code>, <code>{"{{device.mac}}"}</code>, <code>{"{{device.ip}}"}</code>, <code>{"{{device.location}}"}</code>, <code>{"{{device.firmware}}"}</code>, <code>{"{{impact.devices}}"}</code>, <code>{"{{impact.locations}}"}</code>, <code>{"{{incident.title}}"}</code>, <code>{"{{incident.severity}}"}</code>, <code>{"{{incident.root_cause}}"}</code>.
								</div>
							</div>
							<label style={{ display: "grid", gap: 6, marginTop: 10 }}>
								<span style={{ opacity: 0.8, fontSize: 12 }}>Template: Incident Created</span>
								<textarea
									value={tg.message_template_created || ""}
									onChange={(e) => setTg({ ...tg, message_template_created: e.target.value })}
									rows={8}
									placeholder="Leave empty to use default template"
								/>
							</label>
							<label style={{ display: "grid", gap: 6, marginTop: 10 }}>
								<span style={{ opacity: 0.8, fontSize: 12 }}>Template: Incident Resolved</span>
								<textarea
									value={tg.message_template_resolved || ""}
									onChange={(e) => setTg({ ...tg, message_template_resolved: e.target.value })}
									rows={8}
									placeholder="Leave empty to use default template"
								/>
							</label>
							<div style={{ marginTop: 6, fontWeight: 700 }}>Telegram events</div>
							{DEFAULT_EVENTS.map((ev) => {
								const st = getSetting("telegram", ev.key);
								return (
									<label key={ev.key} style={{ display: "flex", gap: 10, alignItems: "center", padding: "6px 0" }}>
										<input
											type="checkbox"
											checked={!!st.enabled}
											onChange={(e) => setEnabled("telegram", ev.key, e.target.checked)}
										/>
										<span>{ev.label}</span>
									</label>
								);
							})}
							<div style={{ marginTop: 8, opacity: 0.7, fontSize: 12 }}>
								Durable delivery: failed Telegram destinations are retried from the persisted queue. Successful destinations are not resent on later retries.
							</div>
						</div>
					</div>
				)}
			</div>

			{activeTab === "inapp" && (
				<div style={{ background: "#0b1220", borderRadius: 12, padding: 12 }}>
				<div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
					<div style={{ fontWeight: 700 }}>Inbox</div>
					<div style={{ display: "flex", gap: 10, alignItems: "center" }}>
						<label style={{ display: "flex", gap: 8, alignItems: "center" }}>
							<span style={{ opacity: 0.75, fontSize: 12 }}>Page size</span>
							<select
								value={pageSize}
								onChange={(e) => {
									const v = Number(e.target.value || 50);
									setPageSize(v);
									setOffset(0);
								}}
							>
								<option value={25}>25</option>
								<option value={50}>50</option>
								<option value={100}>100</option>
							</select>
						</label>
						<button
							onClick={() => {
								const next = Math.max(0, offset - pageSize);
								setOffset(next);
								loadInboxOnly(next);
							}}
							disabled={loading || offset <= 0}
						>
							Prev
						</button>
						<button
							onClick={() => {
								const next = offset + pageSize;
								setOffset(next);
								loadInboxOnly(next);
							}}
							disabled={loading || !page.has_more}
						>
							Next
						</button>
						{inbox.some((x) => !x.read_at) && (
							<button onClick={markAllRead} disabled={loading}>
								Mark all read
							</button>
						)}
						<div style={{ opacity: 0.75, fontSize: 12 }}>
							{(() => {
								const total = typeof page.total === "number" ? page.total : inbox.length;
								const start = total === 0 ? 0 : offset + 1;
								const end = Math.min(offset + inbox.length, total);
								return `${filteredInbox.length} shown / ${inbox.length} in page • ${start}-${end} of ${total}`;
							})()}
						</div>
					</div>
				</div>
				<div style={{ marginTop: 10, display: "grid", gap: 8 }}>
					{filteredInbox.length === 0 ? (
						<div style={{ opacity: 0.7 }}>No notifications.</div>
					) : (
						filteredInbox.map((n) => (
							<div
								key={n.id}
								style={{
									background: "#111827",
									borderRadius: 12,
									padding: 12,
									cursor: n.read_at ? "default" : "pointer",
									opacity: n.read_at ? 0.85 : 1,
								}}
								onClick={() => {
									if (n.read_at) return;
									markRead(n.id);
								}}
							>
								<div style={{ display: "flex", justifyContent: "space-between", gap: 12 }}>
									<div>
										<div style={{ fontWeight: 700 }}>{n.title}</div>
										<div style={{ opacity: 0.85, marginTop: 6 }}>{n.body}</div>
										<div style={{ opacity: 0.6, fontSize: 12, marginTop: 6 }}>
											{n.created_at} • {n.severity}
											{n.read_at ? " • read" : ""}
										</div>
									</div>
									{!n.read_at ? (
										<button
											onClick={(e) => {
												e.stopPropagation();
												markRead(n.id);
											}}
											disabled={loading}
										>
											Mark read
										</button>
									) : (
										<button
											onClick={(e) => {
												e.stopPropagation();
												markUnread(n.id);
											}}
											disabled={loading}
										>
											Mark unread
										</button>
									)}
								</div>
							</div>
						))
					)}
				</div>
				</div>
			)}
		</div>
	);
}
