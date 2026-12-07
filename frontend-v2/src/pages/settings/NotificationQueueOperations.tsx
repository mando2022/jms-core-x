import { useCallback, useEffect, useMemo, useState } from "react";
import { deadLetterNotificationDelivery, fetchNotificationQueue, retryNotificationDelivery } from "../../api/notifications.z4";
import type { NotificationQueueItem, NotificationQueuePage } from "../../api/notifications.z4";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { Badge, Button, useToast } from "../../components/ui";
import type { BadgeTone } from "../../components/ui";

const emptyPage: NotificationQueuePage = { items: [], total: 0, limit: 25, offset: 0, has_more: false };

function statusTone(status: NotificationQueueItem["status"]): BadgeTone {
	switch (status) {
	case "sent": return "success";
	case "failed": return "danger";
	case "retrying": return "warning";
	case "sending": return "info";
	default: return "neutral";
	}
}

function statusLabel(status: NotificationQueueItem["status"]) {
	if (status === "retrying") return "Retry";
	return status.charAt(0).toUpperCase() + status.slice(1);
}

function destinationTone(status: string): BadgeTone {
	if (status === "sent") return "success";
	if (status === "failed") return "danger";
	if (status === "retrying") return "warning";
	if (status === "sending") return "info";
	if (status === "no_receipt") return "neutral";
	return "neutral";
}

function destinationLabel(status: string) {
	if (status === "retrying") return "Retry";
	if (status === "no_receipt") return "No receipt";
	return status.charAt(0).toUpperCase() + status.slice(1);
}

export default function NotificationQueueOperations({ onChange }: { onChange: () => Promise<void> }) {
	const toast = useToast();
	const [channel, setChannel] = useState("");
	const [status, setStatus] = useState("");
	const [offset, setOffset] = useState(0);
	const [page, setPage] = useState<NotificationQueuePage>(emptyPage);
	const [busy, setBusy] = useState("");
	const [error, setError] = useState("");
	const [deadLetterID, setDeadLetterID] = useState("");

	const deadLetterItem = useMemo(() => page.items.find((item) => item.id === deadLetterID), [deadLetterID, page.items]);

	const refresh = useCallback(async () => {
		try {
			const result = await fetchNotificationQueue(channel, status, offset);
			setPage(result);
			setError("");
		} catch (e) {
			setError(e instanceof Error ? e.message : String(e));
		}
	}, [channel, status, offset]);

	useEffect(() => { void refresh(); }, [refresh]);
	useEffect(() => {
		const timer = window.setInterval(() => { if (!document.hidden && !busy) void refresh(); }, 15000);
		return () => window.clearInterval(timer);
	}, [refresh, busy]);

	async function retry(id: string) {
		setBusy(id);
		setError("");
		try {
			await retryNotificationDelivery(id);
			toast.success("Delivery queued for immediate retry.", "Notification queue");
			await refresh();
			await onChange();
		} catch (e) {
			const message = e instanceof Error ? e.message : String(e);
			setError(message);
			toast.error(message, "Retry failed");
		} finally {
			setBusy("");
		}
	}

	async function deadLetter(id: string) {
		setDeadLetterID("");
		setBusy(id);
		setError("");
		try {
			await deadLetterNotificationDelivery(id);
			toast.warning("Delivery moved to Failed / dead-letter. It will not retry until requeued manually.", "Notification queue");
			await refresh();
			await onChange();
		} catch (e) {
			const message = e instanceof Error ? e.message : String(e);
			setError(message);
			toast.error(message, "Dead-letter failed");
		} finally {
			setBusy("");
		}
	}

	return <section className="cxSectionCard" style={{ marginBottom: 18 }} aria-label="Delivery queue">
		<div className="cxSectionHeader">
			<div>
				<div className="cxSectionTitle">Delivery queue</div>
				<div className="cxSectionHint">Durable in-app and Telegram deliveries. Retry accelerates an existing retry; Failed is an operator dead-letter state and never sends by itself.</div>
			</div>
			<Button size="sm" onClick={() => void refresh()} disabled={!!busy}>Refresh queue</Button>
		</div>
		<div style={{ display: "flex", flexWrap: "wrap", gap: 12, margin: "12px 0" }}>
			<label>Channel <select value={channel} onChange={e => { setChannel(e.target.value); setOffset(0); }}>
				<option value="">All</option><option value="inapp">In-app</option><option value="telegram">Telegram</option>
			</select></label>
			<label>Status <select value={status} onChange={e => { setStatus(e.target.value); setOffset(0); }}>
				<option value="">All</option><option value="pending">Pending</option><option value="retrying">Retry</option>
				<option value="sending">Sending</option><option value="sent">Sent</option><option value="failed">Failed</option>
			</select></label>
			<span aria-live="polite">{page.total} deliveries</span>
		</div>
		{error && <div role="alert" style={{ color: "#fca5a5", marginBottom: 10 }}>{error}</div>}
		<div style={{ overflowX: "auto" }}><table style={{ width: "100%", textAlign: "left", borderSpacing: "0 8px" }}>
			<thead><tr><th>Created</th><th>Event</th><th>Channel</th><th>Status</th><th>Attempts</th><th>Last error</th><th>Next retry / delivered</th><th>Telegram destinations</th><th>Actions</th></tr></thead>
			<tbody>{page.items.map(item => <tr key={item.id}>
				<td>{item.created_at}</td>
				<td>{item.event_type}</td>
				<td>{item.channel}</td>
				<td><Badge tone={statusTone(item.status)} dot>{statusLabel(item.status)}</Badge></td>
				<td>{item.attempts}</td>
				<td style={{ minWidth: 180, maxWidth: 320, whiteSpace: "normal", overflowWrap: "anywhere" }}>{item.last_error || "—"}</td>
				<td>{item.status === "sent" ? (item.delivered_at || "—") : item.status === "failed" ? "Stopped" : (item.next_attempt_at || "—")}</td>
				<td style={{ minWidth: 180 }}>
					{item.channel !== "telegram" ? "—" : item.destinations.length === 0 ? "No configured/recorded chats" :
						<div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>{item.destinations.map(destination =>
							<Badge key={`${item.id}:${destination.id}`} tone={destinationTone(destination.status)} title={destination.status}>{destination.id}: {destinationLabel(destination.status)}</Badge>
						)}</div>}
				</td>
				<td><div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
					{item.retryable && <Button size="sm" loading={busy === item.id} disabled={!!busy && busy !== item.id} onClick={() => void retry(item.id)}>Retry now</Button>}
					{item.can_dead_letter && <Button size="sm" variant="danger" disabled={!!busy} onClick={() => setDeadLetterID(item.id)}>Dead-letter</Button>}
					{!item.retryable && !item.can_dead_letter && "—"}
				</div></td>
			</tr>)}</tbody>
		</table></div>
		{page.items.length === 0 && !error && <div>No deliveries in this view.</div>}
		<div style={{ display: "flex", gap: 10, alignItems: "center", marginTop: 10 }}>
			<Button size="sm" disabled={offset === 0 || !!busy} onClick={() => setOffset(Math.max(0, offset - 25))}>Prev</Button>
			<Button size="sm" disabled={!page.has_more || !!busy} onClick={() => setOffset(offset + 25)}>Next</Button>
			<span>{page.total ? `${offset + 1}–${Math.min(offset + page.items.length, page.total)} of ${page.total}` : "0 of 0"}</span>
		</div>
		<ConfirmDialog
			open={!!deadLetterID}
			title="Move delivery to Failed?"
			message="This stops automatic retries for this delivery. Successful Telegram destinations stay recorded and will not be resent if you retry later."
			details={deadLetterItem ? [
				{ label: "Event", value: deadLetterItem.event_type },
				{ label: "Attempts", value: String(deadLetterItem.attempts) },
			] : []}
			confirmText="Dead-letter"
			danger
			onCancel={() => setDeadLetterID("")}
			onConfirm={() => { if (deadLetterID) void deadLetter(deadLetterID); }}
		/>
	</section>;
}
