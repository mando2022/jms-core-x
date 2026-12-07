// Audit / Change History (Foundation)
// UI client (Additive, optional).

export type AuditRow = {
	id: string;
	entity_type: string;
	entity_id: string;
	action: string;
	before_json: string;
	after_json: string;
	meta_json: string;
	created_at: string;
};

export type AuditPage = {
	items: AuditRow[];
	total: number;
	limit: number;
	offset: number;
	has_more: boolean;
};

export async function fetchAuditPage(
	entityType: string,
	entityID: string,
	limit: number,
	offset: number
): Promise<AuditPage> {
	const qs = new URLSearchParams();
	if (entityType) qs.set("entity_type", entityType);
	if (entityID) qs.set("entity_id", entityID);
	qs.set("limit", String(limit));
	qs.set("offset", String(offset));

	const r = await fetch(`/api/audit?${qs.toString()}`);
	if (!r.ok) {
		throw new Error(await r.text());
	}
	const j = await r.json();
	if (!j || j.ok === false) {
		throw new Error(j?.error || "audit query failed");
	}
	const d = j.data || {};
	return {
		items: (d.items || []) as AuditRow[],
		total: Number(d.total || 0),
		limit: Number(d.limit || limit),
		offset: Number(d.offset || offset),
		has_more: Boolean(d.has_more),
	};
}
