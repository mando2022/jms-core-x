// Audit config + admin maintenance helpers.

export type AuditConfig = {
	enabled: boolean;
	retention_days: number;
	purge_interval_hours: number;
	purge_on_start: boolean;
	admin_enabled: boolean;
	source: string; // env | db | default
};

export type AuditPurgeResult = {
	dry_run: boolean;
	retention_days: number;
	older_than_count: number;
	deleted: number;
};

export async function fetchAuditConfig(): Promise<AuditConfig> {
	const r = await fetch(`/api/audit/config`);
	if (!r.ok) throw new Error(await r.text());
	const j = await r.json();
	if (!j || j.ok === false) throw new Error(j?.error || "audit config failed");
	const d = j.data || {};
	return {
		enabled: Boolean(d.enabled),
		retention_days: Number(d.retention_days || 0),
		purge_interval_hours: Number(d.purge_interval_hours || 0),
		purge_on_start: Boolean(d.purge_on_start),
		admin_enabled: Boolean(d.admin_enabled),
		source: String(d.source || ""),
	};
}

export async function adminUpdateAuditConfig(cfg: {
	enabled: boolean;
	retention_days: number;
	purge_interval_hours: number;
	purge_on_start: boolean;
}): Promise<AuditConfig> {
	const r = await fetch(`/api/admin/audit/config`, {
		method: "PUT",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(cfg),
	});
	if (!r.ok) throw new Error(await r.text());
	const j = await r.json();
	if (!j || j.ok === false) throw new Error(j?.error || "audit config update failed");
	return (await fetchAuditConfig());
}

export async function adminAuditPurge(retentionDays: number, dryRun: boolean): Promise<AuditPurgeResult> {
	const r = await fetch(`/api/admin/audit/purge`, {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ retention_days: retentionDays, dry_run: dryRun }),
	});
	if (!r.ok) throw new Error(await r.text());
	const j = await r.json();
	if (!j || j.ok === false) throw new Error(j?.error || "audit purge failed");
	const d = j.data || {};
	return {
		dry_run: Boolean(d.dry_run),
		retention_days: Number(d.retention_days || retentionDays),
		older_than_count: Number(d.older_than_count || 0),
		deleted: Number(d.deleted || 0),
	};
}

export async function adminAuditClear(dryRun: boolean): Promise<{ dry_run: boolean; deleted: number }> {
	const r = await fetch(`/api/admin/audit/clear`, {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ dry_run: dryRun }),
	});
	if (!r.ok) throw new Error(await r.text());
	const j = await r.json();
	if (!j || j.ok === false) throw new Error(j?.error || "audit clear failed");
	const d = j.data || {};
	return { dry_run: Boolean(d.dry_run), deleted: Number(d.deleted || 0) };
}
