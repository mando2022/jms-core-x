export type CredentialMode = 'inherit' | 'custom' | 'none';
export type ActionMethodType = 'ssh' | 'adapter';
export type RebootOrderMode = 'upstream_downstream' | 'downstream_upstream' | 'manual';

export type CredentialSummary = {
  configured: boolean;
  username?: string;
  username_available?: boolean;
  password_available?: boolean;
  password_empty?: boolean;
  transport?: string;
  username_source?: string;
  password_source?: string;
  transport_source?: string;
  username_mode?: CredentialMode;
  password_mode?: CredentialMode;
  transport_mode?: CredentialMode;
  updated_at?: string;
};

export type ActionMethod = {
  id: string;
  type: ActionMethodType;
  enabled: boolean;
  adapter?: string;
  transport?: string;
  ssh_port?: number;
  command?: string;
  uptime_command?: string;
  auth?: 'required' | 'optional' | 'none';
  disconnect_means_accepted?: boolean;
  description?: string;
};

export type GroupActionCapability = {
  group_id: string;
  group_name?: string;
  action: 'reboot' | string;
  enabled: boolean;
  methods: ActionMethod[];
  verification: string[];
  updated_at?: string;
};

export type RebootCapability = {
  supported: boolean;
  credentials_ready?: boolean;
  management_transport?: string;
  reason?: string;
  mac: string;
  ip: string;
  name?: string;
  firmware_group_id?: string;
  firmware_group_name?: string;
  capability?: GroupActionCapability;
  credential: CredentialSummary;
  active_job?: RebootJob;
};

export type RebootJob = {
  id: string;
  mac: string;
  ip: string;
  profile?: string;
  adapter?: string;
  method_id?: string;
  method_type?: ActionMethodType;
  scheme?: string;
  state: string;
  message?: string;
  requested_by?: string;
  started_at: string;
  updated_at: string;
  verification?: string;
  pre_uptime_sec?: number;
  post_uptime_sec?: number;
  batch_id?: string;
};

export type RebootHistory = {
  id: string; mac: string; profile: string; method_id?: string; method_type?: ActionMethodType; transport?: string; requested_by: string; requested_at: string;
  completed_at?: string; status: string; verification?: string; pre_uptime_sec?: number;
  post_uptime_sec?: number; detail?: string; batch_id?: string;
};

export type RebootPreflightItem = {
  mac: string; ip?: string; name?: string; ready: boolean; reason?: string;
  firmware_group_id?: string; firmware_group_name?: string;
  method_id?: string; method_type?: ActionMethodType; credential: CredentialSummary;
  depth: number; position: number; parent_mac?: string; ancestors?: string[];
  capability_updated_at?: string; snapshot_hash?: string;
};
export type RebootPreflight = { order_mode: RebootOrderMode; ready: number; not_ready: number; items: RebootPreflightItem[] };

export type BatchItem = {
  id: string; batch_id: string; position: number; mac: string; state: string; ready: boolean;
  preflight?: RebootPreflightItem; job_id?: string; started_at?: string; completed_at?: string; detail?: string;
};
export type RebootBatchSummary = {
  id: string; action: string; source: string; requested_by: string; requested_at: string;
  started_at?: string; finished_at?: string; state: string; order_mode: RebootOrderMode;
  total_items: number; current_index: number; detail?: string;
  cancel_requested?: boolean; success_count?: number; error_count?: number; blocked_count?: number; plan_hash?: string;
};
export type BulkRebootState = RebootBatchSummary & { items: BatchItem[] };

export type RebootTargetSelector = {
  location_group_ids?: string[];
  role_group_ids?: string[];
  firmware_group_ids?: string[];
  tag_group_ids?: string[];
};

export type AutoRebootSchedule = {
  scope_mode?: "all" | "groups";
  id: string;
  name: string;
  enabled: boolean;
  cadence: 'daily' | 'weekly';
  time: string;
  weekday: number;
  order_mode: RebootOrderMode;
  manual_order?: string[];
  target?: RebootTargetSelector;
  timezone?: string;
  last_run?: string;
  last_attempt?: string;
  last_result?: string;
  last_failure_reason?: string;
  last_batch_id?: string;
};

export type AutoRebootConfig = {
  version?: number;
  schedules: AutoRebootSchedule[];
  // R6 backend also projects the first schedule through these legacy fields so
  // older clients can continue reading the endpoint.
  enabled?: boolean;
  cadence?: 'daily' | 'weekly';
  time?: string;
  weekday?: number;
  order_mode?: RebootOrderMode;
  manual_order?: string[];
  timezone?: string;
  last_run?: string;
  last_attempt?: string;
  last_result?: string;
  last_failure_reason?: string;
  last_batch_id?: string;
};

async function readError(r: Response): Promise<string> {
  try { const j = await r.json(); return String(j?.error || j?.message || r.statusText); }
  catch { return (await r.text()) || r.statusText; }
}

export async function fetchRebootProfiles(): Promise<Record<string, string>> {
  const r = await fetch('/api/device-actions/reboot/profiles');
  if (!r.ok) throw new Error(await readError(r));
  return r.json();
}
export async function fetchRebootPreset(name: string, groupId: string): Promise<GroupActionCapability> {
  const r = await fetch(`/api/device-actions/reboot/preset?name=${encodeURIComponent(name)}&group_id=${encodeURIComponent(groupId)}`);
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function fetchGroupActionCapability(groupId: string): Promise<GroupActionCapability | null> {
  const r = await fetch(`/api/device-actions/group-capability?group_id=${encodeURIComponent(groupId)}&action=reboot`);
  if (r.status === 404) return null;
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function saveGroupActionCapability(c: GroupActionCapability): Promise<GroupActionCapability> {
  const r = await fetch('/api/device-actions/group-capability', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(c)});
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function saveGroupActionConfigAtomic(input: {
  capability: GroupActionCapability;
  credentials: {group_id:string;action?:string;username_mode:'custom'|'none';username?:string;password_mode:'custom'|'none';password?:string;transport?:string};
}): Promise<{capability: GroupActionCapability; credentials: CredentialSummary}> {
  const r = await fetch('/api/device-actions/group-config', {
    method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(input),
  });
  if (!r.ok) throw new Error(await readError(r));
  return r.json();
}

export async function fetchGroupActionCredentials(groupId: string): Promise<CredentialSummary> {
  const r = await fetch(`/api/device-actions/group-credentials?group_id=${encodeURIComponent(groupId)}&action=reboot`);
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function saveGroupActionCredentials(input: {group_id:string;action?:string;username_mode:'custom'|'none';username?:string;password_mode:'custom'|'none';password?:string;transport?:string}): Promise<CredentialSummary> {
  const r = await fetch('/api/device-actions/group-credentials',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(input)});
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}

export async function fetchRebootCapability(mac: string): Promise<RebootCapability> {
  const r = await fetch(`/api/device-actions/reboot/capability?mac=${encodeURIComponent(mac)}`);
  if (!r.ok) throw new Error(await readError(r));
  return r.json();
}

export async function fetchDeviceActionCredential(mac: string): Promise<CredentialSummary> {
  const r = await fetch(`/api/device-actions/credentials?mac=${encodeURIComponent(mac)}`);
  if (!r.ok) throw new Error(await readError(r));
  return r.json();
}

export async function resetDeviceActionCredential(mac: string): Promise<void> {
  const r = await fetch(`/api/device-actions/credentials?mac=${encodeURIComponent(mac)}`, {method:'DELETE'});
  if (!r.ok) throw new Error(await readError(r));
}

export async function saveDeviceActionCredential(input: {
  mac:string; action?:string; username_mode?:CredentialMode; username?:string;
  password_mode?:CredentialMode; password?:string; transport_mode?:CredentialMode; transport?:string;
}) {
  const body = {
    action:'reboot', username_mode:'inherit', password_mode:'inherit', transport_mode:'inherit', ...input,
  };
  const r = await fetch('/api/device-actions/credentials', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
  if (!r.ok) throw new Error(await readError(r));
  return r.json();
}

export async function startReboot(input: {mac:string;username?:string;password?:string;transport?:string;save_credential?:boolean}): Promise<RebootJob> {
  const r = await fetch('/api/device-actions/reboot/start', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(input)});
  if (!r.ok) throw new Error(await readError(r));
  return r.json();
}
export async function fetchRebootStatus(id: string): Promise<RebootJob> {
  const r = await fetch(`/api/device-actions/reboot/status?id=${encodeURIComponent(id)}`);
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function fetchRebootHistory(mac: string, limit=20): Promise<RebootHistory[]> {
  const r = await fetch(`/api/device-actions/reboot/history?mac=${encodeURIComponent(mac)}&limit=${limit}`);
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function preflightReboot(input: {macs?:string[];all?:boolean;target?:RebootTargetSelector;order_mode?:RebootOrderMode;manual_order?:string[]}): Promise<RebootPreflight> {
  if (input.macs !== undefined && !input.macs.some(mac => mac.trim())) throw new Error("Selected reboot scope is empty; choose devices or explicit Reboot All");
  const r = await fetch('/api/device-actions/reboot/preflight',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(input)});
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function startBulkReboot(macs?: string[], opts?: {target?:RebootTargetSelector;order_mode?:RebootOrderMode;manual_order?:string[];start_ready_only?:boolean}): Promise<BulkRebootState> {
  if (macs !== undefined && !macs.some(mac => mac.trim())) throw new Error("Selected reboot scope is empty; choose devices or explicit Reboot All");
  const body = macs?.length ? {macs,...opts} : (opts?.target ? {...opts} : {all:true,...opts});
  const r = await fetch('/api/device-actions/reboot/bulk/start', {method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function fetchBulkRebootStatus(id: string): Promise<BulkRebootState> {
  const r = await fetch(`/api/device-actions/reboot/bulk/status?id=${encodeURIComponent(id)}`);
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function fetchRecentRebootBatches(limit=10): Promise<RebootBatchSummary[]> {
  const r = await fetch(`/api/device-actions/reboot/bulk/recent?limit=${encodeURIComponent(String(limit))}`);
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function fetchAutoRebootConfig(): Promise<AutoRebootConfig> {
  const r = await fetch('/api/device-actions/reboot/auto'); if (!r.ok) throw new Error(await readError(r)); return r.json();
}
export async function saveAutoRebootConfig(c: AutoRebootConfig): Promise<AutoRebootConfig> {
  const r = await fetch('/api/device-actions/reboot/auto',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(c)});
  if (!r.ok) throw new Error(await readError(r)); return r.json();
}


export type DeviceIdentityPin = { pinned:boolean; mac?:string; key?: {mac?:string;host_key_sha256?:string;cert_sha256?:string;first_seen?:string;last_seen?:string} };
export async function cancelBulkReboot(id:string): Promise<void> {
  const r=await fetch('/api/device-actions/reboot/bulk/cancel',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({id})});
  if(!r.ok) throw new Error(await readError(r));
}
export async function fetchSSHHostKey(mac:string):Promise<DeviceIdentityPin>{const r=await fetch(`/api/device-actions/ssh-host-key?mac=${encodeURIComponent(mac)}`);if(!r.ok)throw new Error(await readError(r));return r.json();}
export async function resetSSHHostKey(mac:string):Promise<void>{const r=await fetch(`/api/device-actions/ssh-host-key?mac=${encodeURIComponent(mac)}`,{method:'DELETE'});if(!r.ok)throw new Error(await readError(r));}
export async function fetchHTTPSCertKey(mac:string):Promise<DeviceIdentityPin>{const r=await fetch(`/api/device-actions/https-cert-key?mac=${encodeURIComponent(mac)}`);if(!r.ok)throw new Error(await readError(r));return r.json();}
export async function resetHTTPSCertKey(mac:string):Promise<void>{const r=await fetch(`/api/device-actions/https-cert-key?mac=${encodeURIComponent(mac)}`,{method:'DELETE'});if(!r.ok)throw new Error(await readError(r));}
