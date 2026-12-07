import {canOperate,useAppRole} from "../auth/navigation";
import "./rebootOperations.css";
import {useEffect,useState} from "react";
import {Button} from "./ui/Button";
import {checkDeviceAccess,estimateUptime,formatUptime,operationCounts,readRebootOperations,type RebootOperations} from "../api/rebootOperations";

export function RebootOperationsPanel({mac}:{mac?:string}){
 const role=useAppRole();
 const [data,setData]=useState<RebootOperations|null>(null),[error,setError]=useState(""),[now,setNow]=useState(Date.now()),[busy,setBusy]=useState<string[]>([]),[refresh,setRefresh]=useState(0);
 useEffect(()=>{let alive=true;const c=new AbortController();let pending=false;
  const read=async()=>{if(pending)return;pending=true;try{const result=await readRebootOperations(AbortSignal.any([c.signal,AbortSignal.timeout(10000)]),mac);if(alive){setData(result);setError("");}}catch(e){if(alive)setError(e instanceof Error?e.message:"Operations unavailable");}finally{pending=false;}};
  void read();const id=setInterval(read,10000);return()=>{alive=false;c.abort();clearInterval(id);};
 },[mac,refresh]);
 useEffect(()=>{const id=setInterval(()=>setNow(Date.now()),1000);return()=>clearInterval(id);},[]);
 async function check(key:string){setBusy(x=>[...x,key]);try{await checkDeviceAccess(key);setRefresh(x=>x+1);}catch(e){setError(e instanceof Error?e.message:"Check failed");}finally{setBusy(x=>x.filter(v=>v!==key));}}
 const devices=mac?data?.devices:(data?.devices||[]).filter(d=>d.status!=="ready");
 const next=data?.next;const countdown=next?Math.max(0,Math.floor((Date.parse(next.at)-now)/1000)):0;
 return <section className="cxRebootOperations" aria-label={mac?"Device uptime and management access":"Reboot operations"}>
  <div className="cxRebootOperationsHeader"><strong>{mac?"Uptime & management access":"Reboot operations"}</strong><Button size="sm" variant="secondary" onClick={()=>setRefresh(x=>x+1)}>Refresh</Button></div>
  {error&&<div role="alert" className="cxRebootOperationsError">{error}</div>}
  {!data&&!error&&<div role="status">Loading operations…</div>}
  {!mac&&data&&<>
   {data.active.length===0?<p>No reboot operation is running.</p>:data.active.map(b=>{const c=operationCounts(b),current=b.items?.find(i=>i.state==="running");return <div className="cxRebootOperation" key={b.id}><strong>{b.options?.schedule_name||"Manual reboot"}</strong> · {b.source==="auto"?"Automatic":"Manual"} · {b.state}<div>{c.done}/{b.total_items} finished · {c.verified} verified · {c.unverified} unverified · {c.skipped} skipped · {c.failed} failed</div>{current&&<div>Current device: {current.preflight?.name||current.mac}</div>}<progress value={c.done} max={Math.max(1,b.total_items)}/></div>;})}
   <div>{next?<><strong>Next: {next.name}</strong> · {Math.floor(countdown/3600)}h {Math.floor(countdown%3600/60)}m {countdown%60}s<div>{new Date(next.at).toLocaleString(undefined,{timeZone:next.timezone})} · {next.timezone}</div></>:"No enabled upcoming schedule."}</div>
  </>}
  <details open={!!mac}><summary>{mac?"Device observation":`Management access attention (${devices?.length||0})`}</summary>
   <p className="cxRebootOperationsHint">Read-only checks never reboot a device. Uptime is estimated locally after a successful read; another read follows a monitored recovery.</p>
   <div className="cxRebootAccessList">{devices?.map(d=>{const up=estimateUptime(d,now);return <div className="cxRebootAccessRow" key={d.mac}><div><strong>{d.name||d.mac}</strong><div>{d.ip} · {d.status.replaceAll("_"," ")}</div><div>{up===undefined?(d.seconds===undefined?"Uptime not available":`Last observed uptime: ${formatUptime(d.seconds)}`):`Estimated uptime: ${formatUptime(up)}`}</div>{d.reason&&<div>{d.reason}</div>}{d.recovery_result&&<div>{d.recovery_result==="restart_observed"?"Uptime indicates a restart":"Uptime continued across the connectivity interruption"}</div>}{d.checked_at&&Date.parse(d.checked_at)>0&&<small>Checked: {new Date(d.checked_at).toLocaleString()}</small>}</div><Button size="sm" variant="secondary" disabled={!canOperate(role)} loading={busy.includes(d.mac)||d.status==="checking"} onClick={()=>void check(d.mac)}>Check access</Button></div>;})}</div>
  </details>
 </section>;
}
