export type DashboardCount = {
	total: number;
	online: number;
	offline: number;
	unstable: number;
	unknown: number;
	problem: number;
};

export type DashboardGroupRow = {
	group_id: string;
	name: string;
	color: string;
	kind: string;
	counts: DashboardCount;
};

export type DashboardHotspotRow = {
	group_id: string;
	name: string;
	color: string;
	problem: number;
	total: number;
};

export type DashboardIncidentsSummary = {
	active_count: number;
	open_count: number;
	ack_count: number;
	top_severity_recent: string;
	top_severity_note: string;
};

export type DashboardNotificationsSummary = {
	unread_count: number;
};

export type DashboardTelegramSummary = {
	enabled: boolean;
	configured: boolean;
	bot_token_masked: string;
	chat_count: number;
};

export type DashboardTechnologyLink = {
	from_location_id: string;
	to_location_id: string;
	upstream_device_mac: string;
	downstream_device_mac: string;
	enabled: boolean;
	priority: number;
};

export type DashboardDeviceStatusRow = {
	mac: string;
	ipv4: string;
	name: string;
	status: string; // online|offline|unstable|degraded|unknown
	state: string; // raw ping v2 state
	role_name: string;
	role_color: string;
	location_name: string;
	location_color: string;
};

export type DashboardLoopAlert = {
	mac: string;
	ipv4: string;
	name: string;
	model: string;
	platform: string;
	loop_detail: string;
	managed: boolean;
	sources: string[];
	last_seen: string;
};

export type DashboardSummary = {
	ok: boolean;
	last_updated: string;
	uptime_sec: number;
	discovery_last_run_at: string;
	totals: DashboardCount;
	detected_not_added: number;
	loop_count: number;
	loop_managed_count: number;
	loop_unmanaged_count: number;
	loop_alerts: DashboardLoopAlert[];
	muted_count: number;
	by_role: DashboardGroupRow[];
	by_location: DashboardGroupRow[];
	by_firmware: DashboardGroupRow[];
	hotspots_locations: DashboardHotspotRow[];
	hotspots_roles: DashboardHotspotRow[];
	top_devices: DashboardDeviceStatusRow[];
	incidents: DashboardIncidentsSummary;
	notifications: DashboardNotificationsSummary;
	telegram: DashboardTelegramSummary;
	technology_links: DashboardTechnologyLink[];
};

export async function fetchDashboardSummaryZ4(): Promise<DashboardSummary> {
	const res = await fetch("/api/dashboard/summary");
	if (!res.ok) {
		// Keep error text for NOC.
		const txt = await res.text().catch(() => "");
		throw new Error(`dashboard summary failed: ${res.status} ${txt}`);
	}
	return res.json();
}
