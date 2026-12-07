export type DashboardOperations = {
  ok: boolean;
  active_batches: number;
  attention_batches: number;
  interrupted_batches: number;
  pending_reconciliation: number;
  reserved_devices: number;
  managed_devices: number;
  control_capable_devices: number;
  recent_action_errors: number;
  auto_reboot_enabled: boolean;
  auto_reboot_last_result?: string;
  auto_reboot_last_batch_id?: string;
  updated_at: string;
};

export async function fetchDashboardOperationsZ4(): Promise<DashboardOperations> {
  const r = await fetch('/api/dashboard/operations');
  if (!r.ok) throw new Error((await r.text()) || r.statusText);
  return r.json();
}
