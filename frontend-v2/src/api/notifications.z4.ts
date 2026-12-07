export type NotificationSetting = {
	id: string;
	enabled: boolean;
	channel: "inapp" | "telegram";
	event_type: string;
	scope_type: "all" | "location" | "role";
	scope_group_id?: string;
};

export type TelegramConfig = {
	enabled: boolean;
	bot_token: string;
	bot_token_set?: boolean;
	chat_ids: string[];
	message_template_created?: string;
	message_template_resolved?: string;
	created_at?: string;
	updated_at?: string;
};

export type NotificationInboxItem = {
	id: string;
	title: string;
	body: string;
	severity: string;
	created_at: string;
	read_at?: string;
};

export type NotificationInboxPage = {
	items: NotificationInboxItem[];
	total?: number;
	limit?: number;
	offset?: number;
	has_more?: boolean;
};

export async function fetchNotificationSettings(): Promise<NotificationSetting[]> {
	const r = await fetch("/api/notifications/settings");
	if (!r.ok) {
		throw new Error(await r.text());
	}
	const j = await r.json();
	return (j.items || []) as NotificationSetting[];
}

export async function saveNotificationSettings(items: NotificationSetting[]) {
	const r = await fetch("/api/notifications/settings", {
		method: "PUT",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ items }),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

export async function fetchNotificationInbox(unreadOnly: boolean): Promise<NotificationInboxItem[]> {
	const u = unreadOnly ? "?unread=1" : "";
	const r = await fetch(`/api/notifications/inbox${u}`);
	if (!r.ok) {
		throw new Error(await r.text());
	}
	const j = await r.json();
	return (j.items || []) as NotificationInboxItem[];
}

export async function fetchNotificationInboxPage(
	unreadOnly: boolean,
	limit: number,
	offset: number
): Promise<NotificationInboxPage> {
	const qs = new URLSearchParams();
	if (unreadOnly) qs.set("unread", "1");
	qs.set("limit", String(limit));
	qs.set("offset", String(offset));
	const r = await fetch(`/api/notifications/inbox?${qs.toString()}`);
	if (!r.ok) {
		throw new Error(await r.text());
	}
	const j = await r.json();
	return {
		items: (j.items || []) as NotificationInboxItem[],
		total: typeof j.total === "number" ? j.total : Number(j.total || 0),
		limit: typeof j.limit === "number" ? j.limit : Number(j.limit || limit),
		offset: typeof j.offset === "number" ? j.offset : Number(j.offset || offset),
		has_more: !!j.has_more,
	};
}

export async function fetchNotificationUnreadCount(): Promise<number> {
	const r = await fetch(`/api/notifications/inbox/count?unread=1`);
	if (!r.ok) {
		throw new Error(await r.text());
	}
	const j = await r.json();
	return Number(j.count || 0);
}

export async function markNotificationRead(id: string) {
	const r = await fetch("/api/notifications/inbox/read", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ id }),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

export async function markNotificationUnread(id: string) {
	const r = await fetch("/api/notifications/inbox/unread", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify({ id }),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

export async function markAllNotificationsRead(before?: string) {
	const r = await fetch("/api/notifications/inbox/read_all", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(before ? { before } : {}),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

export async function devSendTestNotification(payload?: { title?: string; body?: string; severity?: string }) {
	const r = await fetch("/api/dev/notifications/test", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(payload || {}),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

// ---- Telegram channel (Global) ----

export async function fetchTelegramConfig(): Promise<TelegramConfig> {
	const r = await fetch("/api/notifications/telegram/config");
	if (!r.ok) {
		throw new Error(await r.text());
	}
	return (await r.json()) as TelegramConfig;
}

export async function saveTelegramConfig(cfg: TelegramConfig) {
	const r = await fetch("/api/notifications/telegram/config", {
		method: "PUT",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(cfg),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

export async function sendTelegramTest(text?: string) {
	const r = await fetch("/api/notifications/telegram/test", {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(text ? { text } : {}),
	});
	if (!r.ok) {
		throw new Error(await r.text());
	}
}

export type NotificationDeliveryStatus = {
	pending: number;
	sending: number;
	sent: number;
	retrying: number;
	failed: number;
	oldest_pending_at?: string;
	last_error?: string;
};

export async function fetchNotificationDeliveryStatus(): Promise<NotificationDeliveryStatus> {
	const r = await fetch("/api/notifications/delivery/status");
	if (!r.ok) throw new Error(await r.text());
	return (await r.json()) as NotificationDeliveryStatus;
}

export type NotificationQueueDestination = {
	id: string;
	status: "pending" | "retrying" | "sending" | "sent" | "failed" | "no_receipt";
};

export type NotificationQueueItem = {
	id: string;
	event_type: string;
	channel: "inapp" | "telegram";
	status: "pending" | "retrying" | "sending" | "sent" | "failed";
	attempts: number;
	created_at: string;
	next_attempt_at: string;
	delivered_at: string;
	last_error: string;
	retryable: boolean;
	can_dead_letter: boolean;
	destinations: NotificationQueueDestination[];
};

export type NotificationQueuePage = {
	items: NotificationQueueItem[];
	total: number;
	limit: number;
	offset: number;
	has_more: boolean;
};

export async function fetchNotificationQueue(channel: string, status: string, offset: number): Promise<NotificationQueuePage> {
	const qs = new URLSearchParams({ channel, status, offset: String(offset), limit: "25" });
	const r = await fetch(`/api/notifications/delivery/queue?${qs}`);
	if (!r.ok) throw new Error(await r.text());
	return (await r.json()) as NotificationQueuePage;
}

export async function retryNotificationDelivery(id: string): Promise<void> {
	const r = await fetch("/api/notifications/delivery/retry", {
		method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ id }),
	});
	if (!r.ok) throw new Error(await r.text());
}

export async function deadLetterNotificationDelivery(id: string): Promise<void> {
	const r = await fetch("/api/notifications/delivery/dead-letter", {
		method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ id }),
	});
	if (!r.ok) throw new Error(await r.text());
}
