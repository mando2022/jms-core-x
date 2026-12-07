export type DeviceAccessObservation = { mac: string; name: string; ip: string; status: string; reason?: string; checked_at: string; observed_at: string; seconds?: number; estimated_seconds?: number; online: boolean; recovery_result?: string };
export type OperationBatch = { id: string; source: string; state: string; total_items: number; completed_items?: number; options?: { schedule_name?: string }; items?: { mac: string; state: string; detail?: string; preflight?: { name?: string } }[] };
export type RebootOperations = { server_time: string; active: OperationBatch[]; next?: { id: string; name: string; at: string; timezone: string } | null; devices: DeviceAccessObservation[] };
export async function readRebootOperations(signal?: AbortSignal, mac?: string, summary = false): Promise<RebootOperations> {
 const r=await fetch(`/api/device-actions/operations${mac?`?mac=${encodeURIComponent(mac)}`:summary?"?summary=1":""}`,{signal});
 if(!r.ok)throw new Error(`Operations status unavailable (${r.status})`);return r.json();
}
export async function checkDeviceAccess(mac:string):Promise<void>{
 const r=await fetch("/api/device-actions/access/check",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({mac}),signal:AbortSignal.timeout(10000)});
 if(!r.ok)throw new Error(r.status===409?"A check is active or the check queue is full. Refresh its status.":`Access check was rejected (${r.status})`);
}
export function estimateUptime(o:DeviceAccessObservation,now=Date.now()):number|undefined{
 if(!o.online || o.seconds===undefined)return undefined;
 const at=Date.parse(o.observed_at);if(!Number.isFinite(at))return undefined;
 return o.seconds+Math.max(0,Math.floor((now-at)/1000));
}
export function formatUptime(seconds:number):string{const d=Math.floor(seconds/86400),h=Math.floor(seconds%86400/3600),m=Math.floor(seconds%3600/60);return `${d?`${d}d `:""}${h}h ${m}m`;}
export function operationCounts(b:OperationBatch){const out={verified:0,unverified:0,skipped:0,failed:0,done:0};for(const i of b.items||[]){if(["pending","running","sending","verifying"].includes(i.state))continue;out.done++;if(["verified","already_rebooted"].includes(i.state))out.verified++;else if(i.state==="accepted_unverified")out.unverified++;else if(i.state.startsWith("skipped_")||["not_ready","scope_changed","configuration_changed","cancelled","blocked_by_parent","blocked_by_ancestor"].includes(i.state))out.skipped++;else out.failed++;}return out;}
