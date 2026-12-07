import { RebootOperationsCard } from "../components/RebootOperationsCard";
import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { RefObject, MouseEvent as ReactMouseEvent } from "react";
import { createPortal } from "react-dom";
import {
	fetchDashboardSummaryZ4,
	type DashboardGroupRow,
	type DashboardSummary,
	type DashboardDeviceStatusRow,
} from "../api/dashboard_summary.z4";
import { fetchDashboardTechnologyZ4, type DashboardTechnology } from "../api/dashboard_technology.z4";
import { fetchDashboardOnlineSeriesZ4, type DashboardOnlineSeries, type OnlineSeriesPoint } from "../api/dashboard_online_series.z4";
import { fetchDashboardOperationsZ4, type DashboardOperations } from "../api/dashboard_operations.z4";

import type { UiDevice } from "../models/UiDevice";
import { fetchTrustedReadZ4 } from "../api/trusted.read.z4";
import { fetchPingHealthSummary, type PingHealthSummaryRow } from "../api/ping.z4";
import { useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { getMessageLang } from "../i18n";
import { NetworkMapWorkspace } from "../components/NetworkMapWorkspace";
import { MaintenanceAlert } from "../components/MaintenanceAlert";
import { StatusPill } from "../components/StatusPill";
import { canAdmin, useAppRole, ROUTES } from "../auth/navigation";

type TabKey = "overview" | "analytics" | "technology";

type DonutItem = { key: string; label: string; value: number; color: string };

function moveFixedPopover(el: HTMLDivElement, x: number, y: number) {
	// Imperative positioning: stable even with animations/re-renders.
	if (typeof window === "undefined") return;
	if (!Number.isFinite(x) || !Number.isFinite(y)) return;
	const vw = window.innerWidth || 0;
	const vh = window.innerHeight || 0;
	const w = el.offsetWidth || 340;
	const h = el.offsetHeight || 280;

	// Prefer below-right of cursor, but flip above if we would overflow bottom.
	let left = x + 16;
	let top = y + 16;
	const pad = 8;
	if (left + w > vw - pad) left = vw - w - pad;
	if (left < pad) left = pad;
	if (top + h > vh - pad) top = y - h - 16;
	if (top < pad) top = pad;

	el.style.transform = `translate3d(${Math.round(left)}px, ${Math.round(top)}px, 0)`;
}

function hideFixedPopover(el: HTMLDivElement | null) {
	if (!el) return;
	el.style.transform = "translate3d(-9999px, -9999px, 0)";
}

function SparklineStock({ points }: { points: OnlineSeriesPoint[] }) {
	// Stock-like mini chart with tooltip. Zero-crash on empty/constant data.
	const wrapRef = useRef<HTMLDivElement | null>(null);
	const [w, setW] = useState(520);
	const [hoverIdx, setHoverIdx] = useState<number | null>(null);
	const [hoverXY, setHoverXY] = useState<{ x: number; y: number } | null>(null);

	useLayoutEffect(() => {
		const el = wrapRef.current;
		if (!el) return;
		const apply = () => {
			const rect = el.getBoundingClientRect();
			const nw = Math.max(320, Math.min(960, Math.floor(rect.width || 520)));
			setW(nw);
		};
		apply();
		// ResizeObserver is supported in modern browsers; fallback is fine.
		const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(apply) : null;
		ro?.observe(el);
		return () => ro?.disconnect();
	}, []);

	const height = 190;
	const pad = 10;
	const values = (points || []).map((p) => (typeof p?.online === 'number' ? p.online : 0));
	const width = w;
	const innerW = Math.max(1, width - pad * 2);
	const innerH = Math.max(1, height - pad * 2);

	if (!values || values.length < 2) {
		return (
			<div ref={wrapRef} style={{ width: '100%' }}>
				<svg width={width} height={height} viewBox={`0 0 ${width} ${height}`} style={{ display: 'block' }}>
					<rect x={0} y={0} width={width} height={height} rx={12} ry={12} fill="rgba(255,255,255,0.02)" stroke="rgba(255,255,255,0.06)" />
					<text x={width / 2} y={height / 2} textAnchor="middle" dominantBaseline="middle" style={{ fill: '#94a3b8', fontSize: 12 }}>
						Collecting…
					</text>
				</svg>
			</div>
		);
	}

	const min = Math.min(...values);
	const max = Math.max(...values);
	const range = Math.max(1, max - min);
	const stepX = innerW / (values.length - 1);

	const pts = values
		.map((v, i) => {
			const x = pad + i * stepX;
			const y = pad + (1 - (v - min) / range) * innerH;
			return [x, y];
		});

	const path = pts.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(2)},${y.toFixed(2)}`).join(' ');

	const onMove = (ev: ReactMouseEvent<SVGSVGElement>) => {
		const r = (ev.currentTarget as SVGSVGElement).getBoundingClientRect();
		const lx = ev.clientX - r.left;
		const clamped = Math.min(width - pad, Math.max(pad, lx));
		const i = Math.round((clamped - pad) / stepX);
		const idx = Math.min(values.length - 1, Math.max(0, i));
		setHoverIdx(idx);
		setHoverXY({ x: pts[idx][0], y: pts[idx][1] });
	};

	const clear = () => {
		setHoverIdx(null);
		setHoverXY(null);
	};

	const tip = hoverIdx != null ? points?.[hoverIdx] : null;
	const tipV = hoverIdx != null ? values[hoverIdx] : null;
	const tipX = hoverXY?.x ?? 0;
	const tipY = hoverXY?.y ?? 0;
	const tipLeft = Math.min(width - 220, Math.max(10, tipX - 90));
	const tipTop = Math.max(10, tipY - 56);

	return (
		<div ref={wrapRef} style={{ width: '100%', position: 'relative' }}>
			<svg
				width={width}
				height={height}
				viewBox={`0 0 ${width} ${height}`}
				style={{ display: 'block', cursor: 'crosshair' }}
				onMouseMove={onMove}
				onMouseLeave={clear}
			>
				<defs>
					<linearGradient id="sparkFill" x1="0" y1="0" x2="0" y2="1">
						<stop offset="0" stopColor="rgba(56,189,248,0.22)" />
						<stop offset="1" stopColor="rgba(56,189,248,0.01)" />
					</linearGradient>
				</defs>
				<rect x={0} y={0} width={width} height={height} rx={12} ry={12} fill="rgba(255,255,255,0.02)" stroke="rgba(255,255,255,0.06)" />
				{/* chart grid */}
				{[0.25, 0.5, 0.75, 1].map((f) => (
					<line key={f} x1={pad} y1={pad + innerH * f} x2={pad + innerW} y2={pad + innerH * f} stroke="rgba(148,163,184,0.09)" strokeDasharray={f === 1 ? undefined : "4 6"} />
				))}
				{/* filled area */}
				<path d={`${path} L${(pad + innerW).toFixed(2)},${(pad + innerH).toFixed(2)} L${pad.toFixed(2)},${(pad + innerH).toFixed(2)} Z`} fill="url(#sparkFill)" />
				{/* line */}
				<path d={path} fill="none" stroke="rgba(56,189,248,0.96)" strokeWidth={2.6} strokeLinejoin="round" strokeLinecap="round" />
				{/* hover marker */}
				{hoverIdx != null && hoverXY ? (
					<>
						<line x1={tipX} y1={pad} x2={tipX} y2={pad + innerH} stroke="rgba(255,255,255,0.10)" />
						<circle cx={tipX} cy={tipY} r={5.2} fill="rgba(56,189,248,0.96)" stroke="rgba(0,0,0,0.45)" strokeWidth={1.2} />
					</>
				) : null}
			</svg>

			{tip && hoverIdx != null && tipV != null ? (
				<div
					style={{
						position: 'absolute',
						left: tipLeft,
						top: tipTop,
						padding: '8px 10px',
						borderRadius: 12,
						background: 'rgba(2,6,23,0.92)',
						border: '1px solid rgba(255,255,255,0.10)',
						boxShadow: '0 10px 30px rgba(0,0,0,0.45)',
						backdropFilter: 'blur(10px)',
						minWidth: 180,
						pointerEvents: 'none',
					}}
				>
					<div style={{ fontSize: 12, color: '#e5e7eb', fontWeight: 800 }}>Online: {tipV}</div>
					<div style={{ fontSize: 11, color: '#94a3b8', marginTop: 2 }}>{safeDate(tip.at)}</div>
				</div>
			) : null}
		</div>
	);
}

function OnlineTrendPanel({ series }: { series: DashboardOnlineSeries | null }) {
	const pts = series?.points || [];
	const values = pts.map((p) => (typeof p.online === "number" ? p.online : 0));
	const now = values.length ? values[values.length - 1] : 0;
	const prev = values.length ? values[0] : 0;
	const delta = now - prev;
	const deltaPct = prev > 0 ? (delta / prev) * 100 : 0;
	const hi = values.length ? Math.max(...values) : 0;
	const lo = values.length ? Math.min(...values) : 0;

	return (
		<div style={{ display: "grid", gap: 10 }}>
			<div style={{ display: "flex", alignItems: "baseline", justifyContent: "space-between", gap: 12 }}>
				<div>
					<div style={{ fontSize: 12, color: "#94a3b8", letterSpacing: 0.2 }}>Online Trend (24h)</div>
					<div style={{ fontSize: 22, fontWeight: 800, lineHeight: 1.1 }}>{now} <span style={{ fontSize: 12, color: "#9ca3af", fontWeight: 600 }}>devices</span></div>
					<div style={{ fontSize: 12, color: delta >= 0 ? "#86efac" : "#fca5a5" }}>
						{delta >= 0 ? "▲" : "▼"} {Math.abs(delta)} ({Math.abs(deltaPct).toFixed(1)}%) vs first sample
					</div>
				</div>
				<div style={{ display: "grid", gap: 4, justifyItems: "end" }}>
					<div style={{ fontSize: 12, color: "#94a3b8" }}>High: {hi}</div>
					<div style={{ fontSize: 12, color: "#94a3b8" }}>Low: {lo}</div>
				</div>
			</div>
			<SparklineStock points={pts} />
			<div style={{ fontSize: 11, color: "#64748b" }}>
				{series?.from && series?.to ? `Range: ${safeDate(series.from)} → ${safeDate(series.to)} • step: ${Math.max(1, Math.round((series.step_sec || 300) / 60))}m` : "Range: collecting"}
			</div>
		</div>
	);
}

function fmtUptime(sec: number): string {
	if (!Number.isFinite(sec) || sec < 0) return "-";
	const s = Math.floor(sec);
	const days = Math.floor(s / 86400);
	const hours = Math.floor((s % 86400) / 3600);
	const mins = Math.floor((s % 3600) / 60);
	if (days > 0) return `${days}d ${hours}h ${mins}m`;
	if (hours > 0) return `${hours}h ${mins}m`;
	return `${mins}m`;
}

function safeDate(s: string): string {
	const t = Date.parse(s);
	if (!Number.isFinite(t)) return "-";
	return new Date(t).toLocaleString();
}

function Card({ title, children }: { title: string; children: any }) {
	return (
		<div className="cxDashCard">
			<div className="cxDashCardHeader">
				<div className="cxDashCardTitle">{title}</div>
				<div className="cxDashCardRule" />
			</div>
			{children}
		</div>
	);
}

function KPI({ label, value, color }: { label: string; value: any; color: string }) {
	return (
		<div style={{ minWidth: 170 }}>
			<div style={{ color: "#9ca3af", fontSize: 12 }}>{label}</div>
			<div style={{ fontSize: 26, fontWeight: 800, color }}>{value}</div>
		</div>
	);
}


function KPIChip({
	label,
	value,
	color,
	muted,
}: {
	label: string;
	value: any;
	color: string;
	muted?: boolean;
}) {
	return (
		<div
			className="cxKpiChip"
			style={{ opacity: muted ? 0.55 : 1 }}
		>
			<div style={{ color: "#9ca3af", fontSize: 12 }}>{label}</div>
			<div style={{ fontSize: 18, fontWeight: 900, color, letterSpacing: 0.2 }}>{value}</div>
		</div>
	);
}





function ActionItem({
	label,
	value,
	color,
	hint,
	actionLabel,
	onClick,
	muted,
}: {
	label: string;
	value: number;
	color: string;
	hint?: string;
	actionLabel?: string;
	onClick?: () => void;
	muted?: boolean;
}) {
	const clickable = typeof onClick === "function";
	return (
		<div
			onClick={clickable ? onClick : undefined}
			role={clickable ? "button" : undefined}
			tabIndex={clickable ? 0 : undefined}
			onKeyDown={(e) => {
				if (!clickable) return;
				if (e.key === "Enter" || e.key === " ") onClick?.();
			}}
			className="cxActionItem"
			style={{ opacity: muted ? 0.55 : 1, cursor: clickable ? "pointer" : "default" }}
		>
			<div style={{ display: "flex", alignItems: "center", gap: 10, minWidth: 0 }}>
				<span
					style={{
						width: 10,
						height: 10,
						borderRadius: 999,
						background: color,
						boxShadow: "0 0 0 4px rgba(255,255,255,0.03)",
					}}
				/>
				<div style={{ minWidth: 0 }}>
					<div style={{ display: "flex", alignItems: "baseline", gap: 8, minWidth: 0 }}>
						<div style={{ color: "#e5e7eb", fontSize: 13, fontWeight: 800, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" }}>{label}</div>
						<div style={{ color, fontSize: 13, fontWeight: 900 }}>{value}</div>
					</div>
					{hint && <div style={{ color: "#9ca3af", fontSize: 12, whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" }}>{hint}</div>}
				</div>
			</div>
			{clickable && (
				<div style={{ color: "#9ca3af", fontSize: 12, display: "flex", alignItems: "center", gap: 6 }}>
					<span style={{ color: "#e5e7eb" }}>{actionLabel || "Open"}</span>
					<span style={{ opacity: 0.7 }}>→</span>
				</div>
			)}
		</div>
	);
}
function Donut({
	items,
	size,
	strokeWidth,
	showLegend,
	centerLabel,
	centerSubLabel,
	onHover,
	onSelect,
}: {
	items: Array<{ label: string; value: number; color: string }>;
	size?: number;
	strokeWidth?: number;
	showLegend?: boolean;
	centerLabel?: string;
	centerSubLabel?: string;
	onHover?: (
		item: { label: string; value: number; color: string } | null,
		index: number | null,
		ev?: { clientX: number; clientY: number },
	) => void;
	onSelect?: (item: { label: string; value: number; color: string }, index: number) => void;
}) {
	const [hoverIndex, setHoverIndex] = useState<number | null>(null);
	const leaveT = useRef<number | null>(null);
	const [animateIn, setAnimateIn] = useState(false);
	useEffect(() => {
		return () => {
			if (leaveT.current) window.clearTimeout(leaveT.current);
		};
	}, []);
	const sum = items.reduce((a, b) => a + (b.value || 0), 0);
	// Avoid NaN / divide-by-zero: keep math stable while still detecting an empty dataset.
	const total = sum || 1;
	// Animate donut draw-in on mount / when the dataset changes.
	useEffect(() => {
		setAnimateIn(false);
		const id = requestAnimationFrame(() => setAnimateIn(true));
		return () => cancelAnimationFrame(id);
		// Only depend on the numeric shape of the data to avoid re-triggering on every render.
	}, [items.length, items.map((x) => x.value || 0).join("|")]);
	let acc = 0;
	const sz = size ?? 140;
	const sw = strokeWidth ?? 16;
	const c = sz / 2;
	const r = c - sw;
	const circ = 2 * Math.PI * r;
	const legend = showLegend ?? true;
	const isEmpty = sum <= 0;
	return (
		<div style={{ display: "flex", gap: 16, alignItems: "center" }}>
			<div style={{ position: "relative", width: sz, height: sz }}>
				<svg width={sz} height={sz}>
					<circle cx={c} cy={c} r={r} fill="none" stroke="#1f2937" strokeWidth={sw} />
					{!isEmpty &&
						items.map((it, idx) => {
							const frac = (it.value || 0) / total;
							const dash = frac * circ;
						const dasharray = `${animateIn ? dash : 0} ${Math.max(0, circ - (animateIn ? dash : 0))}`;
							const offset = -acc * circ;
							acc += frac;
						const isActive = hoverIndex === idx;
						const shouldDim = hoverIndex !== null && hoverIndex !== idx;
							return (
								<circle
									key={idx}
									cx={c}
									cy={c}
									r={r}
									fill="none"
									stroke={it.color}
								strokeWidth={isActive ? sw + 4 : sw}
									strokeDasharray={dasharray}
									strokeDashoffset={offset}
									transform={`rotate(-90 ${c} ${c})`}
									pointerEvents={onHover || onSelect ? "stroke" : undefined}
								style={
									(onHover || onSelect)
										? {
											cursor: "pointer",
											opacity: shouldDim ? 0.28 : 1,
											filter: isActive ? "drop-shadow(0 10px 16px rgba(0,0,0,0.55))" : undefined,
											transition:
												"stroke-dasharray 650ms ease, opacity 140ms ease, stroke-width 140ms ease, filter 140ms ease",
											transitionDelay: animateIn ? `${idx * 70}ms` : "0ms",
										}
										: {
											transition: "stroke-dasharray 650ms ease",
											transitionDelay: animateIn ? `${idx * 70}ms` : "0ms",
										}
								}
								onMouseEnter={(e) => {
								// NOTE: React SyntheticEvent pooling can zero-out event fields after the handler.
								// Capture the coordinates immediately to keep the popover stable.
								const { clientX, clientY } = e;
								if (leaveT.current) window.clearTimeout(leaveT.current);
								setHoverIndex(idx);
								onHover?.(it, idx, { clientX, clientY });
							}}
								onMouseMove={() => {
										if (leaveT.current) window.clearTimeout(leaveT.current);
										setHoverIndex(idx);
									}}
							onMouseLeave={() => {
								if (leaveT.current) window.clearTimeout(leaveT.current);
								leaveT.current = window.setTimeout(() => {
									setHoverIndex(null);
									onHover?.(null, null);
								}, 120);
							}}
							onClick={() => onSelect?.(it, idx)}
								>
									<title>{`${it.label}: ${it.value}`}</title>
								</circle>
							);
						})}
				</svg>
				{(centerLabel || centerSubLabel || isEmpty) && (
					<div
						style={{
							position: "absolute",
							inset: 0,
							display: "flex",
							flexDirection: "column",
							alignItems: "center",
							justifyContent: "center",
							pointerEvents: "none",
						}}
					>
						<div style={{ color: "#e5e7eb", fontWeight: 900, fontSize: 18 }}>{centerLabel ?? (isEmpty ? "0" : "")}</div>
						{centerSubLabel || isEmpty ? (
							<div style={{ color: "#9ca3af", fontSize: 12, marginTop: 2 }}>{centerSubLabel ?? "No data"}</div>
						) : null}
					</div>
				)}
			</div>
			{legend && (
				<div style={{ display: "grid", gap: 6, fontSize: 12 }}>
					{isEmpty ? (
						<div style={{ color: "#94a3b8" }}>No data reported.</div>
					) : (
						items.map((it) => (
							<div key={it.label} style={{ display: "flex", alignItems: "center", gap: 8 }}>
								<span
									style={{
										display: "inline-block",
										width: 10,
										height: 10,
										borderRadius: 999,
										background: it.color,
									}}
								/>
								<span style={{ width: 92 }}>{it.label}</span>
								<span style={{ color: "#e5e7eb" }}>{it.value}</span>
								<span style={{ color: "#9ca3af" }}>{Math.round(((it.value || 0) / total) * 100)}%</span>
							</div>
						))
					)}
				</div>
			)}
		</div>
	);
}

function statusInsight(items: DonutItem[]): { text: string; tone: "good" | "warn" | "muted" } {
	const online = items.find((x) => x.key === "online")?.value || 0;
	const offline = items.find((x) => x.key === "offline")?.value || 0;
	const unstable = items.find((x) => x.key === "unstable")?.value || 0;
	const unknown = items.find((x) => x.key === "unknown")?.value || 0;
	const total = online + offline + unstable + unknown;
	if (total <= 0) return { text: "No devices reported yet.", tone: "muted" };
	if (offline > 0) return { text: `${offline} offline device(s) detected.`, tone: "warn" };
	if (unstable > 0) return { text: `${unstable} unstable device(s) detected.`, tone: "warn" };
	return { text: `${Math.round((online / total) * 100)}% healthy (online).`, tone: "good" };
}





const CORE_ROLE_IDS = new Set<string>([
  "st_main",
  "st_secondary",
  "ap_main",
  "ap_secondary",
  "server",
]);

function calcCoreOnlineOfflineFromTrustedAndPingHealth(
  trusted: UiDevice[] | null,
  health: PingHealthSummaryRow[] | null,
): { total: number; online: number; offline: number; unknown: number; stale: number } {
  const trustedList = Array.isArray(trusted) ? trusted : [];
  const healthList = Array.isArray(health) ? health : [];

  const trustedMac = new Set<string>();
  for (const d of trustedList) {
    const mac = String((d as any)?.mac || "").trim().toLowerCase();
    if (mac) trustedMac.add(mac);
  }

  let online = 0;
  let offline = 0;
  let unknown = 0;
  let stale = 0;
  const now = Date.now();
  const staleAfterMs = 5 * 60 * 1000;

  for (const row of healthList) {
    const mac = String(row.deviceId || "").trim().toLowerCase();
    if (!mac || !trustedMac.has(mac)) continue;

    const role = String(row.role || "").trim();
    if (!CORE_ROLE_IDS.has(role)) continue;

    const rawTime = String(row.lastSampleAt || row.updatedAt || "").trim();
    const sampleMs = rawTime ? Date.parse(rawTime) : NaN;
    if (!Number.isFinite(sampleMs)) {
      unknown += 1;
      continue;
    }
    if (now - sampleMs > staleAfterMs) {
      stale += 1;
      continue;
    }

    const st = String(row.state || "").trim().toLowerCase();
    if (st === "online") online += 1;
    else if (st === "offline" || st === "likely_offline") offline += 1;
    else unknown += 1;
  }

  const total = online + offline + unknown + stale;
  return { total, online, offline, unknown, stale };
}

function calcCoreHealthScorePercentFromCounts(counts: { total: number; online: number }): number {
  if (!counts.total || counts.total <= 0) return 0;
  return Math.max(0, Math.min(100, Math.round((counts.online / counts.total) * 100)));
}



function calcOverviewHealthScorePercentFromCoreCounts(core: { total: number; online: number }): number {
  return calcCoreHealthScorePercentFromCounts(core);
}


function statusItemsForCounts(
	counts?: { total?: number; online?: number; offline?: number; unstable?: number; unknown?: number },
	onlineColor?: string,
): Array<{ key: string; label: string; value: number; color: string }> {
	const c = counts || {};
	return [
		{ key: "online", label: "Online", value: c.online || 0, color: onlineColor || "#22c55e" },
		{ key: "unstable", label: "Unstable", value: c.unstable || 0, color: "#f59e0b" },
		{ key: "offline", label: "Offline", value: c.offline || 0, color: "#ef4444" },
		{ key: "unknown", label: "Unknown", value: c.unknown || 0, color: "#64748b" },
	];
}

function StatusLegend({ onlineColor }: { onlineColor?: string }) {
	const items = statusItemsForCounts({ online: 1, unstable: 1, offline: 1, unknown: 1 }, onlineColor);
	return (
		<div style={{ display: "flex", gap: 12, alignItems: "center", flexWrap: "wrap", opacity: 0.9 }}>
			{items.map((it) => (
				<div key={it.key} style={{ display: "flex", alignItems: "center", gap: 6, fontSize: 12, color: "#cbd5e1" }}>
					<span style={{ width: 10, height: 10, borderRadius: 999, background: it.color, display: "inline-block" }} />
					<span>{it.label}</span>
				</div>
			))}
		</div>
	);
}



function DonutPopover({
	title,
	subtitle,
	items,
	pos,
	popRef,
}: {
	title: string;
	subtitle?: string;
	items: DonutItem[];
	pos?: { x: number; y: number };
	popRef?: RefObject<HTMLDivElement | null>;
}) {
	const total = items.reduce((a, b) => a + (b.value || 0), 0);
	const hasStatusKeys = ["online", "offline", "unstable", "unknown"].every((k) => items.some((it) => it.key === k));
	const insight = hasStatusKeys ? statusInsight(items) : null;
	const w = 340;
	const pad = 14;

	const body = (
		<>
			<div style={{ display: "grid", gap: 4, marginBottom: 12 }}>
				<div style={{ fontSize: 14, fontWeight: 900, letterSpacing: 0.2 }}>{title}</div>
				{subtitle ? <div style={{ fontSize: 12, color: "#94a3b8" }}>{subtitle}</div> : null}
				{insight ? (
					<div
						style={{
							marginTop: 6,
							fontSize: 12,
							color: insight.tone === "good" ? "#86efac" : insight.tone === "warn" ? "#fdba74" : "#94a3b8",
							fontWeight: 800,
						}}
					>
						{insight.text}
					</div>
				) : null}
			</div>
			{total <= 0 ? (
				<div style={{ fontSize: 12, color: "#94a3b8" }}>No data reported.</div>
			) : (
				<div style={{ display: "grid", gap: 10 }}>
					{items
						.filter((x) => (x.value || 0) > 0)
						.map((x) => (
							<div
								key={x.key || x.label}
								style={{
									display: "grid",
									gridTemplateColumns: "16px 1fr auto",
									alignItems: "center",
									gap: 10,
								}}
							>
								<span
									style={{
										width: 12,
										height: 12,
										borderRadius: 999,
										background: x.color,
										boxShadow: "0 0 0 3px rgba(255,255,255,0.06)",
									}}
								/>
								<div style={{ minWidth: 0 }}>
									<div
										style={{
											fontSize: 12,
											color: "#cbd5e1",
											whiteSpace: "nowrap",
											overflow: "hidden",
											textOverflow: "ellipsis",
										}}
									>
										{x.label}
									</div>
									<div style={{ height: 6, background: "rgba(148,163,184,0.18)", borderRadius: 999, marginTop: 6, overflow: "hidden" }}>
										<div
											style={{
												height: "100%",
												width: `${total > 0 ? Math.round(((x.value || 0) / total) * 100) : 0}%`,
												background: x.color,
												opacity: 0.85,
												borderRadius: 999,
											}}
										/>
									</div>
								</div>
								<div style={{ display: "flex", alignItems: "baseline", gap: 10, flexShrink: 0 }}>
									<span style={{ fontSize: 14, fontWeight: 900 }}>{x.value}</span>
									<span style={{ fontSize: 12, color: "#94a3b8" }}>{total > 0 ? Math.round(((x.value || 0) / total) * 100) : 0}%</span>
								</div>
							</div>
						))}
				</div>
			)}
			{total > 0 ? (
				<div style={{ marginTop: 12, fontSize: 11, color: "#64748b" }}>
					Total: <span style={{ color: "#e5e7eb", fontWeight: 800 }}>{total}</span>
				</div>
			) : null}
		</>
	);

	const baseStyle = {
		width: w,
		padding: pad,
		borderRadius: 16,
		border: "1px solid rgba(255,255,255,0.12)",
		background: "rgba(2,6,23,0.94)",
		backdropFilter: "blur(12px)",
		boxShadow: "0 18px 44px rgba(0,0,0,0.55)",
		color: "#e5e7eb",
		pointerEvents: "none",
		zIndex: 9999,
	} as const;

	// Ref-driven (stable) floating popover: render once and move imperatively.
	if (popRef) {
		const node = (
			<div ref={popRef} style={{ position: "fixed", left: 0, top: 0, transform: "translate3d(-9999px,-9999px,0)", ...baseStyle }}>
				{body}
			</div>
		);
		if (typeof document !== "undefined" && document.body) return createPortal(node, document.body);
		return node;
	}

	// If we have a cursor position, render as a fixed overlay so it never anchors to the wrong container.
	if (pos && Number.isFinite(pos.x) && Number.isFinite(pos.y) && typeof window !== "undefined") {
		const vw = window.innerWidth || 0;
		const vh = window.innerHeight || 0;
		const left = Math.min(Math.max(12, pos.x + 14), Math.max(12, vw - w - 12));
		const top = Math.min(Math.max(12, pos.y + 14), Math.max(12, vh - 280));
		const node = (
			<div style={{ position: "fixed", left, top, ...baseStyle }}>
				{body}
			</div>
		);
		if (typeof document !== "undefined" && document.body) return createPortal(node, document.body);
		return node;
	}

	// Fallback: anchored inside a relative container.
	const node = (
		<div
			style={{
				position: "absolute",
				right: 12,
				top: 12,
				...baseStyle,
			}}
		>
			{body}
		</div>
	);
	if (typeof document !== "undefined" && document.body) return createPortal(node, document.body);
	return node;
}


function GroupDonutUnit({
	title,
	subtitle,
	color,
	counts,
	onClick,
	onFocus,
}: {
	title: string;
	subtitle?: string;
	color?: string;
	counts: { total: number; online: number; offline: number; unstable: number; unknown: number; problem?: number };
	onClick?: () => void;
	onFocus?: (item?: { label: string; value: number; color: string }, index?: number) => void;
}) {
	const [hover, setHover] = useState<{ label: string; value: number; color: string } | null>(null);
	const items = statusItemsForCounts(counts, color);
	const hasProblem = (counts.problem || 0) > 0;
	const popRef = useRef<HTMLDivElement>(null);
	const movePopover = (x: number, y: number) => {
		if (!popRef.current) return;
		moveFixedPopover(popRef.current, x, y);
	};
	const hidePopover = () => {
		hideFixedPopover(popRef.current);
	};
	useEffect(() => {
		hidePopover();
		return () => hidePopover();
	}, []);

	return (
		<div
			onClick={onClick}
			style={{
				border: "1px solid #1f2937",
				background: "#0b1220",
				borderRadius: 16,
				padding: 12,
				display: "grid",
				gap: 10,
				position: "relative",
				cursor: onClick ? "pointer" : "default",
			}}
			title={onClick ? "Open" : undefined}
		>
			<div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 10 }}>
				<div style={{ minWidth: 0 }}>
					<div
						style={{
							color: "#e5e7eb",
							fontWeight: 900,
							fontSize: 13,
							whiteSpace: "nowrap",
							overflow: "hidden",
							textOverflow: "ellipsis",
						}}
					>
						{title}
					</div>
					{subtitle && <div style={{ color: "#9ca3af", fontSize: 11 }}>{subtitle}</div>}
				</div>
				<div style={{ display: "flex", alignItems: "center", gap: 8, flexShrink: 0 }}>
					<span style={{ width: 10, height: 10, borderRadius: 999, background: color || "#334155" }} title="group.color" />
					{hasProblem && <span style={{ color: "#f87171", fontWeight: 900, fontSize: 12 }}>!</span>}
				</div>
			</div>

			<div style={{ display: "grid", justifyItems: "center" }}>
				<Donut
					items={items}
					size={150}
					strokeWidth={18}
					showLegend={false}
					centerLabel={String(counts.total ?? 0)}
					centerSubLabel="devices"
					onSelect={(it, idx) => onFocus?.(it, idx)}
					onHover={(it, _idx, ev) => {
						if (!it) {
							setHover(null);
							hidePopover();
							return;
						}
		const x = ev?.clientX;
		const y = ev?.clientY;
		if (!Number.isFinite(x) || !Number.isFinite(y)) return;
		setHover({ label: it.label, value: it.value, color: it.color });
		movePopover(x as number, y as number);
					}}
				/>
			</div>

			<div style={{ display: "grid", justifyItems: "center", marginTop: 6, minHeight: 16 }}>
				<DonutPopover title={title} subtitle={hover ? `${hover.label}: ${hover.value}` : "Hover a slice"} items={items} popRef={popRef} />
				{hover ? null : <div style={{ fontSize: 12, color: "#64748b" }}>Hover a slice to see details</div>}
			</div>

			<div style={{ display: "grid", justifyItems: "center", marginTop: 2 }}>
				<StatusLegend onlineColor={color} />
			</div>

			<div style={{ display: "flex", justifyContent: "space-between", fontSize: 12, color: "#9ca3af" }}>
				<span style={{ color: "#22c55e" }}>{counts.online || 0} on</span>
				<span style={{ color: "#ef4444" }}>{counts.offline || 0} off</span>
				<span style={{ color: "#f59e0b" }}>{counts.unstable || 0} unst</span>
			</div>
		</div>
	);
}


function statusColor(status: string): string {
	const s = (status || "").toLowerCase();
	if (s === "offline") return "#ef4444";
	if (s === "degraded") return "#f59e0b";
	if (s === "unstable") return "#f59e0b";
	if (s === "online") return "#22c55e";
	return "#9ca3af";
}

function TopDevicesList({ items, onOpenTrusted }: { items: DashboardDeviceStatusRow[]; onOpenTrusted: () => void }) {
	if (!items || items.length === 0) {
		return <div style={{ color: "#9ca3af" }}>No affected devices</div>;
	}
	return (
		<div>
			{items.map((d) => (
				<div key={d.mac} style={{ display: "grid", gridTemplateColumns: "120px 1fr", gap: 8, fontSize: 12, padding: "6px 0", borderBottom: "1px solid #1f2937" }}>
					<div style={{ color: statusColor(d.status), fontWeight: 700 }}>{d.status.toUpperCase()}</div>
					<div style={{ display: "grid", gap: 2 }}>
						<div style={{ color: "#e5e7eb", fontWeight: 700 }}>{d.name || d.mac}</div>
						<div style={{ color: "#9ca3af" }}>
							{d.ipv4 || "-"} • {d.mac}
						</div>
						<div style={{ display: "flex", gap: 10, flexWrap: "wrap", color: "#9ca3af" }}>
							{d.location_name ? (
								<span style={{ display: "inline-flex", gap: 6, alignItems: "center" }}>
									<span style={{ width: 8, height: 8, borderRadius: 999, background: d.location_color || "#334155" }} />
									{d.location_name}
								</span>
							) : null}
							{d.role_name ? (
								<span style={{ display: "inline-flex", gap: 6, alignItems: "center" }}>
									<span style={{ width: 8, height: 8, borderRadius: 999, background: d.role_color || "#334155" }} />
									{d.role_name}
								</span>
							) : null}
						</div>
					</div>
				</div>
			))}
			<button
				onClick={onOpenTrusted}
				style={{ marginTop: 10, padding: "8px 12px", borderRadius: 10, border: "1px solid #1f2937", background: "#111827", color: "#e5e7eb", cursor: "pointer" }}
			>
				Open Trusted
			</button>
		</div>
	);
}


function Tabs({ tab, setTab, t }: { tab: TabKey; setTab: (t: TabKey) => void; t: (key: string) => string }) {
	const btn = (k: TabKey, label: string) => (
		<button
			key={k}
			onClick={() => setTab(k)}
			style={{
				padding: "10px 14px",
				borderRadius: 10,
				border: "1px solid #1f2937",
				background: tab === k ? "#111827" : "#0b1220",
				color: tab === k ? "#e5e7eb" : "#9ca3af",
				fontSize: 13,
				fontWeight: tab === k ? 800 : 700,
				letterSpacing: 0.2,
				cursor: "pointer",
			}}
		>
			{label}
		</button>
	);
	return (
		<div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
			{btn("overview", t("dashboard.overview"))}
			{btn("analytics", "Graphics / Analytics")}
			{btn("technology", "Network Map")}
		</div>
	);
}

export function DashboardPage() {
	const nav = useNavigate();
	const role = useAppRole();

	const { t, i18n } = useTranslation();
	const tMsg = useMemo(() => {
		const msgLang = getMessageLang(i18n.language);
		return i18n.getFixedT(msgLang);
	}, [i18n, i18n.language]);

	const overviewHealthLabel = useMemo<Record<OverviewHealthStatus, string>>(
		() => ({
			NO_DATA: tMsg("dashboard.health.label.no_data"),
			EXCELLENT: tMsg("dashboard.health.label.excellent"),
			GOOD: tMsg("dashboard.health.label.good"),
			NEEDS_ATTENTION: tMsg("dashboard.health.label.needs_attention"),
			DEGRADED: tMsg("dashboard.health.label.degraded"),
			CRITICAL: tMsg("dashboard.health.label.critical"),
		}),
		[tMsg]
	);
	const [searchParams] = useSearchParams();
	const requestedTab = searchParams.get("tab");
	const [tab, setTab] = useState<TabKey>(requestedTab === "technology" ? "technology" : "overview");
	const focusMAC = searchParams.get("mac") || "";
	const focusLocation = searchParams.get("loc") || "";
    const [model, setModel] = useState<DashboardSummary | null>(null);
  const [coreHealthCounts, setCoreHealthCounts] = useState<{ total: number; online: number; offline: number; unknown: number; stale: number }>({ total: 0, online: 0, offline: 0, unknown: 0, stale: 0 });
	const lastHealthScoreRef = useRef<number | null>(null);
	const refreshSeqRef = useRef(0);
	const [healthScore, setHealthScore] = useState<number>(100);
	const [healthScoreDelta, setHealthScoreDelta] = useState<number | null>(null);

	const [operations, setOperations] = useState<DashboardOperations | null>(null);
	const [operationsState, setOperationsState] = useState<"loading" | "ready" | "error">("loading");
	const [coreSourcesState, setCoreSourcesState] = useState<"loading" | "ready" | "error">("loading");
	const [onlineSeries, setOnlineSeries] = useState<DashboardOnlineSeries | null>(null);
	const [onlineSeriesErr, setOnlineSeriesErr] = useState("");
	const [err, setErr] = useState("");
	const [auto, setAuto] = useState(false);
	const [loading, setLoading] = useState(false);
	const [techGraph, setTechGraph] = useState<DashboardTechnology | null>(null);
	const [techGraphErr, setTechGraphErr] = useState("");
	const [techShowDeviceMap, setTechShowDeviceMap] = useState(true);
	const [techIncludeDisabled, setTechIncludeDisabled] = useState(false);
	const [techIncludeIsolated, setTechIncludeIsolated] = useState(true);
	const [fwHover, setFwHover] = useState<{ row: DashboardGroupRow } | null>(null);
	const [totalsHover, setTotalsHover] = useState<{ label: string; value: number; color: string } | null>(null);
	const totalsPopRef = useRef<HTMLDivElement>(null);
	const fwPopRef = useRef<HTMLDivElement>(null);
	const moveTotalsPopover = (x: number, y: number) => {
		if (!totalsPopRef.current) return;
		moveFixedPopover(totalsPopRef.current, x, y);
	};
	const moveFwPopover = (x: number, y: number) => {
		if (!fwPopRef.current) return;
		moveFixedPopover(fwPopRef.current, x, y);
	};
	const hideTotalsPopover = () => hideFixedPopover(totalsPopRef.current);
	const hideFwPopover = () => hideFixedPopover(fwPopRef.current);
	const [analyticsEntered, setAnalyticsEntered] = useState(false);
	const [focus, setFocus] = useState<null | { title: string; subtitle?: string; items: Array<{ label: string; value: number; color: string }>; centerLabel?: string; centerSubLabel?: string }>(null);
	const [rolesExpanded, setRolesExpanded] = useState(false);
	const [locationsExpanded, setLocationsExpanded] = useState(false);

	useEffect(() => {
		if (!focus) return;
		const onKey = (e: KeyboardEvent) => {
			if (e.key === "Escape") setFocus(null);
		};
		window.addEventListener("keydown", onKey);
		return () => window.removeEventListener("keydown", onKey);
	}, [focus]);

	useEffect(() => {
		if (tab !== "analytics") return;
		setAnalyticsEntered(false);
		const id = requestAnimationFrame(() => setAnalyticsEntered(true));
		return () => cancelAnimationFrame(id);
	}, [tab]);

	const refresh = async () => {
		const refreshSeq = ++refreshSeqRef.current;
		setLoading(true);
		setErr("");
		setOnlineSeriesErr("");
		try {
			setOperationsState("loading");
			setCoreSourcesState("loading");
			const [m, s, trustedResult, healthResult, opsResult] = await Promise.all([
				fetchDashboardSummaryZ4(),
				fetchDashboardOnlineSeriesZ4({ hours: 24, step_min: 5 }).catch((e: any) => {
					setOnlineSeriesErr(String(e?.message || e));
					return null;
				}),
				fetchTrustedReadZ4().then((value) => ({ ok: true as const, value })).catch((error) => ({ ok: false as const, error })),
				fetchPingHealthSummary().then((value) => ({ ok: true as const, value })).catch((error) => ({ ok: false as const, error })),
				fetchDashboardOperationsZ4().then((value) => ({ ok: true as const, value })).catch((error) => ({ ok: false as const, error })),
			]);
			if (refreshSeq !== refreshSeqRef.current) return;
			if (opsResult.ok) {
				setOperations(opsResult.value);
				setOperationsState("ready");
			} else {
				setOperationsState("error");
			}
			if (trustedResult.ok && healthResult.ok) {
				const coreCounts = calcCoreOnlineOfflineFromTrustedAndPingHealth(trustedResult.value as UiDevice[], healthResult.value as PingHealthSummaryRow[]);
				setCoreHealthCounts(coreCounts);
				const nextScore = calcOverviewHealthScorePercentFromCoreCounts(coreCounts);
				const prevScore = lastHealthScoreRef.current;
				setHealthScore(nextScore);
				setHealthScoreDelta(prevScore === null ? null : nextScore - prevScore);
				lastHealthScoreRef.current = nextScore;
				setCoreSourcesState("ready");
			} else {
				setCoreSourcesState("error");
			}
			setModel(m);
			if (s && (s as any).ok) setOnlineSeries(s as DashboardOnlineSeries);
		} catch (e: any) {
			if (refreshSeq === refreshSeqRef.current) setErr(String(e?.message || e));
		} finally {
			if (refreshSeq === refreshSeqRef.current) setLoading(false);
		}
	};

	const refreshTech = async () => {
		setTechGraphErr("");
		try {
			const t = await fetchDashboardTechnologyZ4({
				includeDisabled: techIncludeDisabled,
				includeIsolated: techIncludeIsolated,
			});
			setTechGraph(t);
		} catch (e: any) {
			setTechGraphErr(String(e?.message || e));
			setTechGraph(null);
		}
	};

	const dashboardSourceWarning = coreSourcesState === "error" ? "Trusted/Ping source error — last known health values retained." : "";
	const operationsReady = operationsState === "ready";


	useEffect(() => {
		refresh();
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, []);


	useEffect(() => {
		// Load Technology device graph on-demand (optional endpoint).
		// We try when opening the Technology tab and Device Map is enabled.
		if (tab !== "technology") return;
		if (!techShowDeviceMap) return;
		refreshTech();
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [tab, techShowDeviceMap, techIncludeDisabled, techIncludeIsolated]);

	useEffect(() => {
		if (!auto) return;
		const id = window.setInterval(() => {
			refresh();
		}, 15_000);
		return () => window.clearInterval(id);
	}, [auto]);

	useEffect(() => {
		if (!auto || tab !== "technology" || !techShowDeviceMap) return;
		const id = window.setInterval(() => {
			refreshTech();
		}, 15_000);
		return () => window.clearInterval(id);
		// refreshTech intentionally uses the current include flags captured by this effect.
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [auto, tab, techShowDeviceMap, techIncludeDisabled, techIncludeIsolated]);

	const header = (
		<div className="cxDashHeader cxDashHero">
			<div className="cxDashHeroCopy">
				<div className="dashTitle3d cxDashTitle">{t("dashboard.title")}</div>
				<div className="cxDashSubtitle">{t("dashboard.subtitle")}</div>
			</div>
			<div style={{ display: "flex", flexDirection: "column", gap: 6, alignItems: "flex-end" }}>
				<div style={{ display: "flex", gap: 10, alignItems: "center", justifyContent: "flex-end" }}>
					<label style={{ display: "flex", gap: 8, alignItems: "center", color: "#9ca3af", fontSize: 12 }}>
						<input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
						{t("dashboard.auto_refresh")} (15s)
					</label>
					<button
						onClick={refresh}
						disabled={loading}
						className="cxButton cxButtonPrimary"
					>
						{loading ? "Refreshing…" : t("dashboard.refresh")}
					</button>
				</div>
				<div style={{ color: "#9ca3af", fontSize: 12, textAlign: "end" }}>
					{t("dashboard.last_update")}: {model ? safeDate(model.last_updated) : "-"} • {t("dashboard.uptime")}: {model ? fmtUptime(model.uptime_sec) : "-"}
				</div>
			</div>
		</div>
	);

	const totals = model?.totals || { total: 0, online: 0, offline: 0, unstable: 0, unknown: 0, problem: 0 };

const coreCounts = coreHealthCounts;
const coreTotal = coreCounts.total;
const coreOnline = coreCounts.online;
const coreOffline = coreCounts.offline;
const coreUnknown = coreCounts.unknown;
const coreStale = coreCounts.stale;

	const roleGroups = (model?.by_role || []) as Array<DashboardGroupRow>;
	const locationGroups = (model?.by_location || []) as Array<DashboardGroupRow>;
	const DEFAULT_GROUPS_VISIBLE = 6;
	const visibleRoleGroups = rolesExpanded ? roleGroups : roleGroups.slice(0, DEFAULT_GROUPS_VISIBLE);
	const visibleLocationGroups = locationsExpanded ? locationGroups : locationGroups.slice(0, DEFAULT_GROUPS_VISIBLE);
	const overallTotal = totals.total || 0;
	const overallOnline = totals.online || 0;
	const overallHealthyPct = overallTotal > 0 ? Math.round((overallOnline / overallTotal) * 100) : 0;


// Overview health classification (frontend-only, derived from existing summary fields).
const overviewOffline = coreOffline || 0;
const overviewUnstable = totals.unstable || 0;
const overviewUnknown = totals.unknown || 0;
const overviewUntrusted = model?.detected_not_added ?? 0;
const overviewActiveIncidents = model?.incidents?.active_count ?? 0;
const loopAlerts = Array.isArray(model?.loop_alerts) ? model.loop_alerts : [];
const overviewLoopCount = model?.loop_count ?? loopAlerts.length;
const overviewManagedLoops = model?.loop_managed_count ?? loopAlerts.filter((x) => x.managed).length;
const overviewUnmanagedLoops = model?.loop_unmanaged_count ?? loopAlerts.filter((x) => !x.managed).length;
const monitoringSourceState =
	coreSourcesState === "error" ? "ERROR" :
	coreSourcesState === "loading" ? "UNKNOWN" :
	coreStale > 0 ? "STALE" :
	coreUnknown > 0 || coreTotal <= 0 ? "UNKNOWN" : "HEALTHY";
const monitoringTone = monitoringSourceState === "ERROR" ? "error" : monitoringSourceState === "STALE" ? "stale" : monitoringSourceState === "UNKNOWN" ? "unknown" : "ok";

// 5-level status model (UI-only). This is intentionally derived ONLY from existing summary fields,
// without changing any data fetching, animations, or backend logic.
type OverviewHealthStatus = "NO_DATA" | "EXCELLENT" | "GOOD" | "NEEDS_ATTENTION" | "DEGRADED" | "CRITICAL";
// Health labels are translated inside the component (see overviewHealthLabel useMemo below).
// Thresholds for the 5-level status model (UI-only).
// NOTE: These constants intentionally avoid any backend changes. Adjust here if product rules evolve.

const overviewHealthStatus: OverviewHealthStatus =
	overviewLoopCount > 0 ? "CRITICAL" :
	coreTotal <= 0 ? "NO_DATA" :
	(healthScore >= 95 ? "EXCELLENT" : healthScore >= 85 ? "GOOD" : healthScore >= 70 ? "NEEDS_ATTENTION" : healthScore >= 50 ? "DEGRADED" : "CRITICAL");

const overviewHealthColor =
		overviewHealthStatus === "NO_DATA"
		? "#64748b"
		: overviewHealthStatus === "CRITICAL"
		? "#ef4444"
		: overviewHealthStatus === "DEGRADED"
			? "#f59e0b"
			: overviewHealthStatus === "NEEDS_ATTENTION"
				? "#eab308"
				: overviewHealthStatus === "GOOD"
					? "#38bdf8"
					: "#22c55e";

const overviewHealthHint =
		overviewHealthStatus === "NO_DATA"
		? tMsg("dashboard.health.hint.core_missing")
		: overviewHealthStatus === "CRITICAL"
		? tMsg("dashboard.health.hint.critical")
		: overviewHealthStatus === "DEGRADED"
			? tMsg("dashboard.health.hint.degraded")
			: overviewHealthStatus === "NEEDS_ATTENTION"
				? tMsg("dashboard.health.hint.needs_attention")
				: overviewHealthStatus === "GOOD"
					? tMsg("dashboard.health.hint.good")
					: tMsg("dashboard.health.hint.excellent");


	const firmwareDonut = useMemo(() => {
		if (!model) return { items: [] as Array<{ label: string; value: number; color: string }>, rows: [] as DashboardGroupRow[], total: 0 };

		const norm = (s?: string) => (s || "").trim();
		const fwColor = (name: string, rowColor?: string) => {
			const c = norm(rowColor);
			if (c) return c;
			const n = norm(name).toLowerCase();
			if (n.includes("openwrt")) return "#38bdf8";
			if (n.includes("dd-wrt") || n.includes("ddwrt")) return "#a78bfa";
			if (n.includes("mikrotik") || n.includes("routeros")) return "#f59e0b";
			if (!n || n === "unknown") return "#64748b";
			return "#94a3b8";
		};

		const rows = (model.by_firmware || [])
			.map((r) => ({ ...r, name: r.name || "Unknown" }))
			.sort((a, b) => (b.counts?.total || 0) - (a.counts?.total || 0));

		const items = rows.map((r) => ({ label: r.name || "Unknown", value: r.counts?.total || 0, color: fwColor(r.name || "Unknown", r.color) }));
		const total = items.reduce((a, b) => a + (b.value || 0), 0);
		return { items, rows, total };
	}, [model]);

	if (err) {
		return (
			<div style={{ display: "grid", gap: 12 }}>
				{header}
			<div className="cxStateRail" aria-label="Monitoring data quality">
				<span className="cxStateRailLabel">{t("monitoringUx.label")}</span>
				<StatusPill tone={monitoringTone}>{monitoringSourceState}</StatusPill>
				<StatusPill tone={coreStale > 0 ? "stale" : "muted"}>{t("status.stale")} {coreStale}</StatusPill>
				<StatusPill tone={coreUnknown > 0 ? "unknown" : "muted"}>{t("status.unknown")} {coreUnknown}</StatusPill>
				{coreSourcesState === "error" ? <StatusPill tone="error">{t("status.source_error")}</StatusPill> : null}
			</div>
				<div style={{ color: "#ef4444" }}>Error: {err}</div>
			</div>
		);
	}

	if (!model) return <div>Loading dashboard…</div>;

	return (
		<div className="cxDashboard">
			{header}
			<MaintenanceAlert />
			<div className="cxStateRail" aria-label="Monitoring data quality">
				<span className="cxStateRailLabel">{t("monitoringUx.label")}</span>
				<StatusPill tone={monitoringTone}>{monitoringSourceState}</StatusPill>
				<StatusPill tone={coreStale > 0 ? "stale" : "muted"}>{t("status.stale")} {coreStale}</StatusPill>
				<StatusPill tone={coreUnknown > 0 ? "unknown" : "muted"}>{t("status.unknown")} {coreUnknown}</StatusPill>
				{coreSourcesState === "error" ? <StatusPill tone="error">{t("status.source_error")}</StatusPill> : null}
			</div>
			<Tabs tab={tab} setTab={setTab} t={t} />
			{dashboardSourceWarning && (
				<div className="trustedModalWarning" role="status">{dashboardSourceWarning}</div>
			)}

			{tab === "overview" && (
				<div style={{ display: "grid", gap: 16 }}>
					<div className="cxOpsCenter">
						<div className="cxOpsCenterHead">
							<div>
								<div className="cxOpsEyebrow">{t("dashboard.operations.eyebrow")}</div>
								<div className="cxOpsTitle">{t("dashboard.operations.title")}</div>
							</div>
							<div className={`cxOpsState ${operationsState === "error" ? "attention" : operationsState === "loading" ? "running" : (operations?.attention_batches || operations?.interrupted_batches || operations?.recent_action_errors) ? "attention" : (operations?.active_batches ? "running" : "ready")}`}>
								{operationsState === "loading" ? "LOADING" : operationsState === "error" ? "SOURCE ERROR" : (operations?.attention_batches || operations?.interrupted_batches || operations?.recent_action_errors) ? t("dashboard.operations.attention") : (operations?.active_batches ? t("dashboard.operations.running") : t("dashboard.operations.ready"))}
							</div>
						</div>
						<div className="cxOpsMetrics">
							<button onClick={() => nav("/trusted")}><span>{t("dashboard.operations.control_ready")}</span><b>{operationsReady ? (operations?.control_capable_devices ?? 0) : "—"}<em>/{operationsReady ? (operations?.managed_devices ?? 0) : "—"}</em></b><small>{t("dashboard.operations.control_profiles")}</small></button>
							<button onClick={() => nav("/trusted")}><span>{t("dashboard.operations.reserved")}</span><b>{operationsReady ? (operations?.reserved_devices ?? 0) : "—"}</b><small>{t("dashboard.operations.controlled_now")}</small></button>
							<button disabled={!canAdmin(role)} onClick={() => nav(ROUTES.automation)}><span>{t("dashboard.operations.active_batches")}</span><b>{operationsReady ? (operations?.active_batches ?? 0) : "—"}</b><small>{operationsReady ? (operations?.auto_reboot_enabled ? t("dashboard.operations.auto_on") : t("dashboard.operations.auto_off")) : "Status unavailable"}</small></button>
							<button onClick={() => nav("/trusted")}><span>{t("dashboard.operations.reconcile")}</span><b>{operationsReady ? (operations?.pending_reconciliation ?? 0) : "—"}</b><small>{t("dashboard.operations.background_sync")}</small></button>
							<button disabled={!canAdmin(role)} onClick={() => nav(ROUTES.audit)}><span>{t("dashboard.operations.attention_items")}</span><b>{operationsReady ? (operations?.attention_batches ?? 0) + (operations?.interrupted_batches ?? 0) + (operations?.recent_action_errors ?? 0) : "—"}</b><small>{t("dashboard.operations.last24h")}</small></button>
						</div>
						<div className="cxOpsQuick">
							<button onClick={() => nav("/trusted")}>{t("dashboard.operations.managed")}</button>
							<button onClick={() => nav("/topology")}>{t("dashboard.operations.topology")}</button>
							<button onClick={() => nav("/incidents")}>{t("dashboard.operations.incidents")}</button>
							{canAdmin(role) && <button onClick={() => nav(ROUTES.automation)}>{t("dashboard.operations.automation")}</button>}
						</div>
					</div>
{overviewLoopCount > 0 && (
	<div className="cxLoopAlert">
		<div style={{ display: "flex", alignItems: "flex-start", justifyContent: "space-between", gap: 16, flexWrap: "wrap" }}>
			<div>
				<div style={{ color: "#fecaca", fontWeight: 1000, fontSize: 23, letterSpacing: 0.4 }}>
					⚠ NETWORK LOOP DETECTED
				</div>
				<div style={{ color: "#fee2e2", marginTop: 4, fontSize: 13 }}>
					Live device-reported loop state from announcement discovery. Managed: {overviewManagedLoops} • Not managed: {overviewUnmanagedLoops}
				</div>
			</div>
			<div
				style={{
					minWidth: 54,
					height: 54,
					borderRadius: 16,
					background: "#ef4444",
					color: "#fff",
					display: "grid",
					placeItems: "center",
					fontSize: 28,
					fontWeight: 1000,
					boxShadow: "0 0 24px rgba(239,68,68,0.48)",
				}}
			>
				{overviewLoopCount}
			</div>
		</div>

		<div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(280px, 1fr))", gap: 10 }}>
			{loopAlerts.map((loop) => (
				<div
					key={`${loop.mac || loop.ipv4}:${loop.name}`}
					style={{
						border: "1px solid rgba(254,202,202,0.24)",
						background: "rgba(15,23,42,0.56)",
						borderRadius: 14,
						padding: 12,
						display: "grid",
						gap: 7,
					}}
				>
					<div style={{ display: "flex", justifyContent: "space-between", gap: 10, alignItems: "center" }}>
						<div style={{ fontSize: 17, fontWeight: 950, color: "#fff" }}>{loop.name || loop.model || loop.mac || "Loop device"}</div>
						<span
							style={{
								padding: "3px 8px",
								borderRadius: 999,
								fontSize: 11,
								fontWeight: 900,
								background: loop.managed ? "rgba(34,197,94,0.18)" : "rgba(245,158,11,0.22)",
								color: loop.managed ? "#86efac" : "#fde68a",
								border: `1px solid ${loop.managed ? "rgba(34,197,94,0.45)" : "rgba(245,158,11,0.5)"}`,
							}}
						>
							{loop.managed ? "MANAGED" : "NOT MANAGED"}
						</span>
					</div>
					<div style={{ color: "#fecaca", fontWeight: 900 }}>LOOP{loop.loop_detail ? ` • ${loop.loop_detail}` : " • PORT NOT REPORTED"}</div>
					<div style={{ color: "#cbd5e1", fontSize: 12 }}>
						{loop.model || loop.platform ? `Model: ${loop.model || loop.platform} • ` : ""}
						IP: {loop.ipv4 || "—"} • MAC: {loop.mac || "—"}
					</div>
					<div style={{ color: "#94a3b8", fontSize: 11 }}>
						Source: {(loop.sources || []).join(" + ") || "UBNT"}{loop.last_seen ? ` • Last seen ${loop.last_seen}` : ""}
					</div>
					<div>
						<button
							onClick={() => nav(loop.managed ? "/trusted" : "/detected")}
							style={{
								padding: "7px 10px",
								borderRadius: 9,
								border: "1px solid rgba(254,202,202,0.35)",
								background: "rgba(127,29,29,0.5)",
								color: "#fff",
								fontWeight: 800,
								cursor: "pointer",
							}}
						>
							{loop.managed ? "Open Managed Devices" : "Open Detected Devices"}
						</button>
					</div>
				</div>
			))}
		</div>
	</div>
)}

<div className="cxPulseGrid" aria-label="Network pulse">
	<div className="cxPulseCard isOnline"><span>{t("dashboard.online")}</span><strong>{coreOnline}</strong><small>{t("dashboard.core_devices", { total: coreTotal })}</small></div>
	<div className={`cxPulseCard ${overviewOffline > 0 ? "isCritical" : ""}`}><span>{t("dashboard.offline")}</span><strong>{overviewOffline}</strong><small>{t("dashboard.connectivity_review")}</small></div>
	<div className={`cxPulseCard ${overviewLoopCount > 0 ? "isLoop" : ""}`}><span>{t("dashboard.loops")}</span><strong>{overviewLoopCount}</strong><small>{t("dashboard.not_managed_count", { count: overviewUnmanagedLoops })}</small></div>
	<div className={`cxPulseCard ${overviewActiveIncidents > 0 ? "isWarning" : ""}`}><span>{t("dashboard.incidents")}</span><strong>{overviewActiveIncidents}</strong><small>{t("dashboard.active_operational_incidents")}</small></div>
	<div className={`cxPulseCard ${overviewUntrusted > 0 ? "isInfo" : ""}`}><span>{t("dashboard.detected")}</span><strong>{overviewUntrusted}</strong><small>{t("dashboard.awaiting_management")}</small></div>
	<div className={`cxPulseCard ${monitoringSourceState === "ERROR" ? "isCritical" : monitoringSourceState === "STALE" ? "isWarning" : ""}`}><span>Monitoring</span><strong style={{fontSize:18}}>{monitoringSourceState}</strong><small>{coreStale} stale · {coreUnknown} unknown</small></div>
    <RebootOperationsCard />
</div>

<Card title={t("dashboard.system_health")}>
	<div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 16, flexWrap: "wrap" }}>
		<div style={{ display: "grid", gap: 6 }}>
			<div
				style={{
					display: "inline-flex",
					alignItems: "center",
					gap: 10,
					padding: "10px 12px",
					borderRadius: 16,
					border: "1px solid var(--cx-border)",
					background: "var(--cx-surface-soft)",
				}}
			>
				<span
					style={{
						width: 10,
						height: 10,
						borderRadius: 999,
						background: overviewHealthColor,
						boxShadow: "0 0 0 4px rgba(255,255,255,0.03)",
					}}
				/>
				<div style={{ display: "grid", lineHeight: 1.1 }}>
					<div style={{ fontSize: 12, color: "#9ca3af", letterSpacing: 0.6 }}>{t("dashboard.system_status")}</div>
					<div style={{ fontSize: 22, fontWeight: 900, color: overviewHealthColor, letterSpacing: 0.8 }}>
				{overviewHealthLabel[overviewHealthStatus]}
					</div>
					<div style={{ fontSize: 12, color: "#9ca3af", marginTop: 2 }}>
						<span>{healthScore}%</span>
						{healthScoreDelta === null ? null : (
							<span style={{ marginLeft: 6 }}>
								({healthScoreDelta > 0 ? "+" : ""}{healthScoreDelta}%)
							</span>
						)}
					</div>
				</div>
			</div>
			<div style={{ color: "#9ca3af", fontSize: 12 }}>
				{overviewHealthHint} • {coreOnline}/{coreTotal} online • {overviewOffline} offline
			</div>
		</div>

		<div style={{ display: "flex", gap: 18, flexWrap: "wrap", justifyContent: "flex-end" }}>
			<div style={{ minWidth: 160 }}>
				<div style={{ color: "#9ca3af", fontSize: 12 }}>Online / Total</div>
				<div style={{ fontSize: 28, fontWeight: 900, color: "#e5e7eb" }}>
					{coreOnline} / {coreTotal}
				</div>
			</div>
			<div style={{ minWidth: 160 }}>
				<div style={{ color: "#9ca3af", fontSize: 12 }}>Active incidents</div>
				<div style={{ fontSize: 28, fontWeight: 900, color: overviewActiveIncidents > 0 ? "#ef4444" : "#e5e7eb" }}>
					{overviewActiveIncidents}
				</div>
			</div>
		</div>
	</div>

	<div style={{ display: "flex", gap: 12, flexWrap: "wrap", marginTop: 12 }}>
		<KPIChip label="Offline" value={overviewOffline} color="#ef4444" muted={overviewOffline === 0} />
		<KPIChip label="Unstable" value={overviewUnstable} color="#f59e0b" muted={overviewUnstable === 0} />
		<KPIChip label="Unknown" value={overviewUnknown} color="#94a3b8" muted={overviewUnknown === 0} />
		<KPIChip label="Stale monitoring" value={coreStale} color="#a78bfa" muted={coreStale === 0} />
		<KPIChip label="Upgrade pending" value={totals?.problem ?? 0} color="#f97316" muted={(totals?.problem ?? 0) === 0} />
		<KPIChip label="Untrusted" value={overviewUntrusted} color="#38bdf8" muted={overviewUntrusted === 0} />
	</div>
</Card>

<Card title="Action required">
	<div style={{ display: "grid", gap: 10 }}>
		<ActionItem
			label="Network loops"
			value={overviewLoopCount}
			color={overviewLoopCount > 0 ? "#ef4444" : "#94a3b8"}
			hint={overviewLoopCount > 0 ? `${overviewManagedLoops} managed • ${overviewUnmanagedLoops} not managed` : "No live AP-reported loops"}
			muted={overviewLoopCount === 0}
			onClick={() => nav(overviewUnmanagedLoops > 0 ? "/detected" : "/trusted")}
			actionLabel={overviewLoopCount > 0 ? "Inspect" : "Open"}
		/>
		<ActionItem
			label={t("dashboard.offline_devices")}
			value={overviewOffline}
			color="#ef4444"
			hint={t("dashboard.scroll_to_top_affected")}
			muted={overviewOffline === 0}
			onClick={() => document.getElementById("top-affected")?.scrollIntoView({ behavior: "smooth", block: "start" })}
			actionLabel="Scroll"
		/>
		<ActionItem
			label={t("dashboard.active_incidents")}
			value={overviewActiveIncidents}
			color={overviewActiveIncidents > 0 ? "#ef4444" : "#94a3b8"}
			hint="Operational incidents needing attention"
			muted={overviewActiveIncidents === 0}
			onClick={() => nav("/incidents")}
		/>
		{canAdmin(role) && <ActionItem
			label={t("dashboard.unread_notifications")}
			value={model?.notifications?.unread_count ?? 0}
			color={(model?.notifications?.unread_count ?? 0) > 0 ? "#38bdf8" : "#94a3b8"}
			hint="New alerts and messages"
			muted={(model?.notifications?.unread_count ?? 0) === 0}
			onClick={() => nav(ROUTES.notifications)}
		/>}
		<ActionItem
			label="Untrusted detected"
			value={overviewUntrusted}
			color={overviewUntrusted > 0 ? "#38bdf8" : "#94a3b8"}
			hint="Detected but not added devices"
			muted={overviewUntrusted === 0}
			onClick={() => nav("/detected")}
		/>
		{canAdmin(role) && !model?.telegram?.configured && (
			<ActionItem
				label="Telegram not configured"
				value={1}
				color="#f59e0b"
				hint="Enable notifications routing"
				onClick={() => nav("/settings/notifications")}
				actionLabel="Configure"
			/>
		)}
	</div>
</Card>

<div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))", gap: 12 }}>
						<Card title="Incidents">
							<div style={{ display: "flex", gap: 18, flexWrap: "wrap" }}>
								<KPI label="Active" value={model.incidents.active_count} color="#e5e7eb" />
								<KPI label="Open" value={model.incidents.open_count} color="#e5e7eb" />
								<KPI label="Ack" value={model.incidents.ack_count} color="#e5e7eb" />
							</div>
							<div style={{ color: "#9ca3af", fontSize: 12, marginTop: 8 }}>
								Top severity: {model.incidents.top_severity_recent || "-"} ({model.incidents.top_severity_note})
							</div>
							<button
								onClick={() => nav("/incidents")}
								style={{
									marginTop: 10,
									padding: "8px 12px",
									borderRadius: 10,
									border: "1px solid #1f2937",
									background: "#111827",
									color: "#e5e7eb",
									cursor: "pointer",
								}}
							>
								Open Incidents
							</button>
						</Card>

						<Card title="Notifications / Telegram">
							<div style={{ display: "flex", gap: 18, flexWrap: "wrap" }}>
								<KPI label="Unread" value={model.notifications.unread_count} color="#e5e7eb" />
								<KPI label="Muted" value={model.muted_count} color="#e5e7eb" />
							</div>
							<div style={{ color: "#9ca3af", fontSize: 12, marginTop: 8 }}>
								Telegram: {model.telegram.enabled ? "enabled" : "disabled"} • configured: {model.telegram.configured ? "yes" : "no"} • chats: {model.telegram.chat_count}
							</div>
							<div style={{ color: "#9ca3af", fontSize: 12 }}>
								Bot: {model.telegram.bot_token_masked || "-"}
							</div>
							{canAdmin(role) && <button
								onClick={() => nav(ROUTES.notifications)}
								style={{
									marginTop: 10,
									padding: "8px 12px",
									borderRadius: 10,
									border: "1px solid #1f2937",
									background: "#111827",
									color: "#e5e7eb",
									cursor: "pointer",
								}}
							>
								Open Notifications Settings
							</button>}
						</Card>
					</div>

					<div id="top-affected">
					<Card title="Top affected devices (problems + unstable)">
						<TopDevicesList items={model?.top_devices || []} onOpenTrusted={() => nav("/trusted")} />
					</Card>
					</div>

					<Card title="Top 5 Locations (problems)">
						{(model.hotspots_locations || []).length === 0 && <div style={{ color: "#9ca3af" }}>No data</div>}
						{(model.hotspots_locations || []).map((h) => (
							<div key={h.group_id} style={{ display: "flex", justifyContent: "space-between", fontSize: 12, marginBottom: 8 }}>
								<span style={{ display: "flex", alignItems: "center", gap: 8 }}>
									<span style={{ width: 10, height: 10, borderRadius: 999, background: h.color || "#334155" }} />
									{h.name}
								</span>
								<span style={{ color: h.problem > 0 ? "#ef4444" : "#9ca3af" }}>
									{h.problem}/{h.total}
								</span>
							</div>
						))}
					</Card>

					<Card title="Top 5 Roles (problems)">
						{(model.hotspots_roles || []).length === 0 && <div style={{ color: "#9ca3af" }}>No data</div>}
						{(model.hotspots_roles || []).map((h) => (
							<div key={h.group_id} style={{ display: "flex", justifyContent: "space-between", fontSize: 12, marginBottom: 8 }}>
								<span style={{ display: "flex", alignItems: "center", gap: 8 }}>
									<span style={{ width: 10, height: 10, borderRadius: 999, background: h.color || "#334155" }} />
									{h.name}
								</span>
								<span style={{ color: h.problem > 0 ? "#ef4444" : "#9ca3af" }}>
									{h.problem}/{h.total}
								</span>
							</div>
						))}
					</Card>

					<Card title="Discovery">
						<div style={{ color: "#e5e7eb" }}>Last scan: {model.discovery_last_run_at ? safeDate(model.discovery_last_run_at) : "-"}</div>
						<div style={{ color: "#9ca3af", fontSize: 12, marginTop: 6 }}>
							This timestamp is written on successful <code>/api/discovery/scan</code> calls.
						</div>
						<button
							onClick={() => nav("/discovery")}
							style={{
								marginTop: 10,
								padding: "8px 12px",
								borderRadius: 10,
								border: "1px solid var(--cx-border)",
								background: "var(--cx-surface-raised)",
								color: "var(--cx-text)",
								cursor: "pointer",
							}}
						>
							Open Discovery
						</button>
					</Card>
				</div>
			)}

			{tab === "analytics" && (
				<div
					style={{
						display: "grid",
						gap: 16,
						opacity: analyticsEntered ? 1 : 0,
						transform: analyticsEntered ? "translateY(0)" : "translateY(8px)",
						transition: "opacity 260ms ease, transform 260ms ease",
					}}
				>
					<div
						style={{
							display: "grid",
							gridTemplateColumns: "repeat(auto-fit, minmax(340px, 1fr))",
							gap: 12,
							alignItems: "start",
						}}
					>
						{/* Overall */}
						<Card title="Overall Status">
							<div style={{ display: "grid", gridTemplateColumns: "260px 1fr", gap: 16, alignItems: "center" }}>
								<div style={{ position: "relative", display: "grid", justifyItems: "center", gap: 10 }}>
									<Donut
																items={statusItemsForCounts(
																		{
																			total: totals.total,
																			online: totals.online,
																			offline: totals.offline,
																			unstable: totals.unstable,
																			unknown: totals.unknown,
																		},
																		"#22c55e",
																)}
															size={240}
															strokeWidth={22}
															showLegend={false}
															centerLabel={overallTotal > 0 ? `${overallHealthyPct}%` : undefined}
															centerSubLabel={overallTotal > 0 ? "Healthy" : undefined}
															onSelect={(it) =>
																setFocus({
																title: "Overall Status",
																subtitle: `${it.label} devices`,
																items: statusItemsForCounts(
																	{ online: totals.online, offline: totals.offline, unstable: totals.unstable, unknown: totals.unknown },
																	"#22c55e",
																),
																centerLabel: overallTotal > 0 ? `${overallHealthyPct}%` : undefined,
																centerSubLabel: overallTotal > 0 ? "Healthy" : undefined,
															})
															}
															onHover={(it, _idx, ev) => {
																if (!it) {
																	setTotalsHover(null);
																	hideTotalsPopover();
																	return;
																}
																setTotalsHover({ label: it.label, value: it.value, color: it.color });
																const x = ev?.clientX;
																const y = ev?.clientY;
																if (Number.isFinite(x) && Number.isFinite(y)) moveTotalsPopover(x as number, y as number);
														}}
													/>
									<StatusLegend />
								</div>
								<div style={{ minHeight: 220, position: "relative", display: "grid", gap: 14, alignContent: "start" }}>
									<DonutPopover
										title="Overall Status"
										subtitle={totalsHover ? `${totalsHover.label}: ${totalsHover.value}` : "Hover any slice."}
										items={statusItemsForCounts(
											{ online: totals.online, offline: totals.offline, unstable: totals.unstable, unknown: totals.unknown },
											"#22c55e",
										)}
										popRef={totalsPopRef}
									/>
									{totalsHover ? null : <div style={{ fontSize: 12, color: "#94a3b8", padding: "6px 10px" }}>Hover any slice.</div>}
									<div style={{ padding: "0 6px" }}>
										{onlineSeriesErr ? <div style={{ color: "#fca5a5", fontSize: 12 }}>Online series error: {onlineSeriesErr}</div> : null}
										<OnlineTrendPanel series={onlineSeries} />
									</div>
								</div>
							</div>
						</Card>
					</div>

					{/* Roles */}
					<Card title="By Roles (group.color)">
						{roleGroups.length === 0 && <div style={{ color: "#9ca3af" }}>No role groups</div>}
						{roleGroups.length > 0 && (
							<>
								{roleGroups.length > DEFAULT_GROUPS_VISIBLE && (
									<div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 10 }}>
									<div style={{ color: "#9ca3af", fontSize: 12 }}>
										Showing {rolesExpanded ? roleGroups.length : Math.min(DEFAULT_GROUPS_VISIBLE, roleGroups.length)} of {roleGroups.length}
									</div>
										<button
											onClick={() => setRolesExpanded((v) => !v)}
											style={{
												fontSize: 12,
												padding: "6px 10px",
												borderRadius: 10,
												border: "1px solid rgba(255,255,255,0.12)",
												background: "rgba(255,255,255,0.04)",
												color: "#e5e7eb",
												cursor: "pointer",
											}}
										>
											{rolesExpanded ? "Show less" : `Show more (+${Math.max(0, roleGroups.length - DEFAULT_GROUPS_VISIBLE)})`}
										</button>
									</div>
								)}
								<div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))", gap: 12 }}>
									{visibleRoleGroups.map((r) => (
										<GroupDonutUnit
											key={r.group_id}
											title={r.name}
											subtitle={`${r.counts.problem || 0} problems`}
											color={r.color}
											counts={r.counts}
											onFocus={(it) =>
											setFocus({
												title: r.name,
												subtitle: it?.label ? `Role • ${it.label}` : "Role",
													items: statusItemsForCounts(r.counts, r.color),
													centerLabel: String(r.counts.total ?? 0),
													centerSubLabel: "devices",
												})
											}
											onClick={() => nav("/trusted")}
										/>
									))}
								</div>
							</>
						)}
					</Card>

					{/* Locations */}
					<Card title="By Locations (group.color)">
						{locationGroups.length === 0 && <div style={{ color: "#9ca3af" }}>No location groups</div>}
						{locationGroups.length > 0 && (
							<>
								{locationGroups.length > DEFAULT_GROUPS_VISIBLE && (
									<div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 10 }}>
									<div style={{ color: "#9ca3af", fontSize: 12 }}>
										Showing {locationsExpanded ? locationGroups.length : Math.min(DEFAULT_GROUPS_VISIBLE, locationGroups.length)} of {locationGroups.length}
									</div>
										<button
											onClick={() => setLocationsExpanded((v) => !v)}
											style={{
												fontSize: 12,
												padding: "6px 10px",
												borderRadius: 10,
												border: "1px solid rgba(255,255,255,0.12)",
												background: "rgba(255,255,255,0.04)",
												color: "#e5e7eb",
												cursor: "pointer",
											}}
										>
											{locationsExpanded
												? "Show less"
												: `Show more (+${Math.max(0, locationGroups.length - DEFAULT_GROUPS_VISIBLE)})`}
										</button>
									</div>
								)}
								<div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(260px, 1fr))", gap: 12 }}>
									{visibleLocationGroups.map((r) => (
										<GroupDonutUnit
											key={r.group_id}
											title={r.name}
											subtitle={`${r.counts.problem || 0} problems`}
											color={r.color}
											counts={r.counts}
											onFocus={(it) =>
											setFocus({
												title: r.name,
												subtitle: it?.label ? `Location • ${it.label}` : "Location",
													items: statusItemsForCounts(r.counts, r.color),
													centerLabel: String(r.counts.total ?? 0),
													centerSubLabel: "devices",
												})
											}
											onClick={() => nav(`/topology?loc=${encodeURIComponent(r.group_id)}`)}
										/>
									))}
								</div>
							</>
						)}
					</Card>

					{/* Firmware (placed after Roles/Locations per Graphics Tab ordering) */}
					<Card title="Firmware / OS">
						<div style={{ display: "grid", gridTemplateColumns: "220px 1fr", gap: 16, alignItems: "start" }}>
							<div style={{ display: "grid", justifyItems: "center", gap: 12 }}>
								<Donut
							items={firmwareDonut.items}
							size={200}
							strokeWidth={18}
							showLegend={false}
							centerLabel={String(firmwareDonut.total || 0)}
							centerSubLabel="devices"
							onSelect={(it) => {
								const row = (firmwareDonut.rows || []).find((r) => (r.name || "Unknown") === it.label) || null;
								if (!row) {
									setFocus({
										title: "Firmware / OS",
										subtitle: (firmwareDonut.total || 0) > 0 ? `${firmwareDonut.total} devices` : "No data",
										items: firmwareDonut.items,
										centerLabel: String(firmwareDonut.total || 0),
										centerSubLabel: "devices",
									});
									return;
								}
								setFocus({
									title: row.name || "Firmware / OS",
									subtitle: "Firmware / OS",
									items: statusItemsForCounts(row.counts, row.color),
									centerLabel: String(row.counts?.total ?? 0),
									centerSubLabel: "devices",
								});
							}}
								onHover={(it, _idx, ev) => {
									if (!it) {
										setFwHover(null);
										hideFwPopover();
										return;
									}
									const row = (firmwareDonut.rows || []).find((r) => (r.name || "Unknown") === it.label) || null;
									if (!row) {
										setFwHover(null);
										hideFwPopover();
										return;
									}
									setFwHover({ row });
									const x = ev?.clientX;
									const y = ev?.clientY;
									if (Number.isFinite(x) && Number.isFinite(y)) moveFwPopover(x as number, y as number);
								}}
							/>

								<div style={{ width: "100%", paddingTop: 8, borderTop: "1px solid rgba(255,255,255,0.06)" }}>
									{(firmwareDonut.total || 0) <= 0 ? (
										<div style={{ fontSize: 12, color: "#94a3b8" }}>No firmware / OS data reported.</div>
									) : (
										<div style={{ display: "grid", gridTemplateColumns: "16px 1fr auto", gap: 10, rowGap: 8, fontSize: 12 }}>
											{(firmwareDonut.items || []).map((it) => (
												<Fragment key={it.label}>
													<div style={{ width: 10, height: 10, borderRadius: 999, background: it.color, marginTop: 3 }} />
													<div style={{ opacity: 0.95, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{it.label}</div>
													<div style={{ opacity: 0.85, textAlign: "end" }}>
														{it.value} ({Math.round(((it.value || 0) / Math.max(1, firmwareDonut.total || 0)) * 100)}%)
													</div>
												</Fragment>
											))}
										</div>
									)}
								</div>
							</div>
							<div style={{ minHeight: 160, position: "relative" }}>
								<DonutPopover
									title={fwHover?.row.name || "Firmware / OS"}
									subtitle={fwHover ? `${fwHover.row.counts?.total || 0} devices` : "Hover any slice."}
									items={
										fwHover
											? statusItemsForCounts(
												{
													online: fwHover.row.counts?.online,
													offline: fwHover.row.counts?.offline,
													unstable: fwHover.row.counts?.unstable,
													unknown: fwHover.row.counts?.unknown,
												},
												fwHover.row.color || "#22c55e",
											)
											: statusItemsForCounts({ online: 0, offline: 0, unstable: 0, unknown: 0 }, "#22c55e")
									}
									popRef={fwPopRef}
								/>
								{fwHover ? null : <div style={{ fontSize: 12, color: "#94a3b8", padding: "6px 10px" }}>Hover any slice.</div>}
							</div>
						</div>
					</Card>
				</div>
			)}


				{focus ? (
					<div
						onClick={() => setFocus(null)}
						style={{
							position: 'fixed',
							inset: 0,
							background: 'rgba(0,0,0,0.55)',
							backdropFilter: 'blur(6px)',
							zIndex: 9998,
							display: 'grid',
							placeItems: 'center',
							padding: 18,
						}}
					>
						<div
							onClick={(e) => e.stopPropagation()}
							style={{
								width: 'min(860px, 96vw)',
								borderRadius: 18,
								border: '1px solid rgba(255,255,255,0.14)',
								background: 'rgba(2,6,23,0.96)',
								boxShadow: '0 28px 70px rgba(0,0,0,0.65)',
								padding: 18,
							}}
						>
							<div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: 12 }}>
								<div>
									<div style={{ color: '#e5e7eb', fontWeight: 900, fontSize: 16 }}>{focus.title}</div>
									{focus.subtitle ? <div style={{ color: '#94a3b8', fontSize: 12, marginTop: 4 }}>{focus.subtitle}</div> : null}
								</div>
								<button
									onClick={() => setFocus(null)}
									style={{
										border: '1px solid rgba(255,255,255,0.18)',
										background: 'rgba(17,24,39,0.7)',
										color: '#e5e7eb',
										borderRadius: 12,
										padding: '8px 10px',
										cursor: 'pointer',
										fontWeight: 900,
									}}
									title="Close (Esc)"
								>
									×
								</button>
							</div>
							<div style={{ marginTop: 16, display: 'grid', gridTemplateColumns: '360px 1fr', gap: 20, alignItems: 'center' }}>
								<Donut
									items={focus.items}
									size={320}
									strokeWidth={26}
									centerLabel={focus.centerLabel}
									centerSubLabel={focus.centerSubLabel}
									showLegend={true}
								/>
								<div style={{ color: '#94a3b8', fontSize: 12, lineHeight: 1.7 }}>
									<div style={{ color: '#e5e7eb', fontWeight: 900, marginBottom: 8 }}>Tip</div>
									Click outside to close, or press <span style={{ color: '#e5e7eb', fontWeight: 900 }}>Esc</span>.
									<div style={{ marginTop: 10 }}>Hover slices to see detailed popover.</div>
								</div>
							</div>
					</div>
											</div>
				) : null}

						{tab === "technology" && (
				<div style={{ display: "grid", gap: 16 }}>
					<Card title="Network Intelligence Map">
						<div style={{ color: "#9ca3af", fontSize: 12, marginBottom: 10, lineHeight: 1.6 }}>
							One topology, two operational views: <b>Network Canvas</b> for dependency/fault analysis and <b>Geo Map</b> for real-world sites and distance.
							Both views use the same Core-X health and topology state; Geo metadata is presentation-only.
						</div>

						<div style={{ display: "flex", gap: 12, flexWrap: "wrap", alignItems: "center", marginBottom: 12 }}>
							<label style={{ display: "flex", gap: 8, alignItems: "center", color: "#9ca3af", fontSize: 12 }}>
								<input type="checkbox" checked={techShowDeviceMap} onChange={(e) => setTechShowDeviceMap(e.target.checked)} />
								Show network workspace
							</label>
							<label style={{ display: "flex", gap: 8, alignItems: "center", color: "#9ca3af", fontSize: 12 }}>
								<input type="checkbox" checked={techIncludeIsolated} onChange={(e) => setTechIncludeIsolated(e.target.checked)} />
								Include managed devices without a link
							</label>
							<label style={{ display: "flex", gap: 8, alignItems: "center", color: "#9ca3af", fontSize: 12 }}>
								<input type="checkbox" checked={techIncludeDisabled} onChange={(e) => setTechIncludeDisabled(e.target.checked)} />
								Include disabled links
							</label>
							<button
								onClick={refreshTech}
								style={{
									padding: "8px 12px",
									borderRadius: 10,
									border: "1px solid #1f2937",
									background: "#111827",
									color: "#e5e7eb",
									cursor: "pointer",
									fontWeight: 800,
								}}
							>
								Reload map
							</button>
						</div>

						{!techShowDeviceMap && <div style={{ color: "#9ca3af" }}>Network workspace disabled.</div>}
						{techShowDeviceMap && techGraphErr && <div style={{ color: "#f87171", fontSize: 12 }}>{techGraphErr}</div>}
						{techShowDeviceMap && !techGraphErr && !techGraph && <div style={{ color: "#9ca3af" }}>Loading…</div>}
						{techShowDeviceMap && techGraph && <NetworkMapWorkspace graph={techGraph}
							key={searchParams.toString()} initialMAC={focusMAC} initialLocation={focusLocation}
							initialView={searchParams.get("view") === "geo" ? "geo" : undefined} />}
					</Card>
				</div>
			)}
		</div>
	);
}
