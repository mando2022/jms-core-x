import { useEffect, useMemo, useRef, useState } from "react";
import { presetRebootTransport } from "../../lib/rebootAccess";
import { useActionDialogs } from "../../components/ui/useActionDialogs";
import { useTranslation } from "react-i18next";
import { StatusPill } from "../../components/StatusPill";
import {
  fetchGroupsZ4,
  addGroupZ4,
  updateGroupZ4,
  deleteGroupZ4,
  type Group,
} from "../../api/groups.z4";
import { fetchPingProfile } from "../../api/ping.z4";
import {
  fetchRebootProfiles,
  fetchRebootPreset,
  fetchGroupActionCapability,
  fetchGroupActionCredentials,
  saveGroupActionCredentials,
  saveGroupActionConfigAtomic,
  type GroupActionCapability,
  type ActionMethod,
} from "../../api/deviceActions";
import type { SmartPingProfileResponse } from "../../models/PingSettings";

export function GroupsPage() {
  const dialogs = useActionDialogs();
  const { t } = useTranslation();
  const [groups, setGroups] = useState<Group[]>([]);
  const [roleOptions, setRoleOptions] = useState<string[]>([]);
  const [rebootProfiles, setRebootProfiles] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [name, setName] = useState("");
  const [color, setColor] = useState("#2d6cdf");
  const [description, setDescription] = useState("");
    const [groupType, setGroupType] = useState<
    "role" | "firmware" | "location" | "tag"
  >("tag");
  const [roleId, setRoleId] = useState("");
  const [priority, setPriority] = useState("");
  const [rebootProfile, setRebootProfile] = useState(""); // preset name for new Firmware groups
  const [actionCapability, setActionCapability] = useState<GroupActionCapability | null>(null);
  const [defaultUsernameMode, setDefaultUsernameMode] = useState<"custom" | "none">("none");
  const [defaultUsername, setDefaultUsername] = useState("");
  const [defaultPasswordMode, setDefaultPasswordMode] = useState<"custom" | "none">("none");
  const [defaultPassword, setDefaultPassword] = useState("");
  const [defaultPasswordConfigured, setDefaultPasswordConfigured] = useState(false);
  const [defaultPasswordTouched, setDefaultPasswordTouched] = useState(false);
  const [defaultTransport, setDefaultTransport] = useState("https");
  const transportTouched = useRef(false);
  const presetRequest = useRef(0);
  const [editing, setEditing] = useState<Group | null>(null);

  async function loadGroups() {
    setError("");
    setLoading(true);
    try {
      const res = await fetchGroupsZ4();
      const profile: SmartPingProfileResponse = await fetchPingProfile();
      const profiles = await fetchRebootProfiles().catch(() => ({} as Record<string, string>));
      const roles = Object.keys(profile?.byRole || {}).sort((a, b) => a.localeCompare(b));
      setRoleOptions(roles);
      setRebootProfiles(profiles);
      setGroups(Array.isArray(res) ? res : []);
    } catch (e: any) {
      setGroups([]);
      setError(String(e?.message || e));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadGroups();
  }, []);

  const sorted = useMemo(
    () => [...(groups ?? [])].sort((a, b) => a.name.localeCompare(b.name)),
    [groups]
  );

  async function saveFirmwareActionConfig(group: Group, isNew: boolean) {
    if (groupType !== "firmware") return;

    // Creating a Firmware Group is an inventory/classification operation. Do not
    // create Action rows unless the operator actually configured control settings.
    if (isNew && !rebootProfile && !actionCapability && defaultUsernameMode === "none" && defaultPasswordMode === "none" && defaultTransport === "https") {
      return;
    }

    let cap = actionCapability;
    if (rebootProfile && (!actionCapability || isNew)) {
      cap = await fetchRebootPreset(rebootProfile, group.id);
    }
    const credPayload: Parameters<typeof saveGroupActionCredentials>[0] = {
      group_id: group.id,
      action: "reboot",
      username_mode: defaultUsernameMode,
      username: defaultUsernameMode === "custom" ? defaultUsername : "",
      password_mode: defaultPasswordMode,
      transport: !transportTouched.current && cap && (isNew || !actionCapability) ? presetRebootTransport(cap) : defaultTransport,
    };
    // Omitted password means "keep the existing encrypted secret" when editing.
    // For a new custom default an explicit value (including empty) is sent.
    if (defaultPasswordMode === "custom" && (isNew || defaultPasswordTouched || !defaultPasswordConfigured)) {
      credPayload.password = defaultPassword;
    }

    if (cap) {
      // Capability + defaults are one semantic configuration and must commit
      // atomically so a password/encryption failure cannot leave a half-configured
      // Firmware Group.
      await saveGroupActionConfigAtomic({
        capability: { ...cap, group_id: group.id, group_name: group.name, action: "reboot" },
        credentials: credPayload,
      });
    } else {
      // Defaults may be prepared before a capability is enabled.
      await saveGroupActionCredentials(credPayload);
    }
  }

  async function selectRebootPreset(name: string, loadCapability = false) {
    setRebootProfile(name);
    const generation = ++presetRequest.current;
    if (!name) return;
    try {
      const cap = await fetchRebootPreset(name, editing?.id || "pending");
      if (generation !== presetRequest.current) return;
      if (loadCapability) setActionCapability(cap);
      if (!transportTouched.current) setDefaultTransport(presetRebootTransport(cap));
    } catch (e: unknown) {
      if (generation === presetRequest.current) setError(e instanceof Error ? e.message : String(e));
    }
  }

  function updateMethod(index: number, patch: Partial<ActionMethod>) {
    setActionCapability((prev) => prev ? ({ ...prev, methods: prev.methods.map((m, i) => i === index ? { ...m, ...patch } : m) }) : prev);
  }
  function moveMethod(index: number, delta: number) {
    setActionCapability((prev) => {
      if (!prev) return prev;
      const next = [...prev.methods]; const to = index + delta;
      if (to < 0 || to >= next.length) return prev;
      [next[index], next[to]] = [next[to], next[index]];
      return { ...prev, methods: next };
    });
  }
  function removeMethod(index: number) {
    setActionCapability((prev) => prev ? ({ ...prev, methods: prev.methods.filter((_, i) => i !== index) }) : prev);
  }
  function toggleVerification(name: string, enabled: boolean) {
    setActionCapability((prev) => {
      if (!prev) return prev;
      const set = new Set(prev.verification || []);
      if (enabled) set.add(name); else set.delete(name);
      return { ...prev, verification: Array.from(set) };
    });
  }

  async function beginEdit(g: Group) {
    transportTouched.current = false; ++presetRequest.current;
    setEditing(g); setName(g.name); setColor(g.color); setDescription(g.description || "");
    setGroupType(g.group_type || "tag"); setRoleId(g.role_id || ""); setPriority(g.priority || "");
    setRebootProfile(""); setActionCapability(null); setDefaultUsernameMode("none"); setDefaultUsername("");
    setDefaultPasswordMode("none"); setDefaultPassword(""); setDefaultPasswordConfigured(false); setDefaultPasswordTouched(false); setDefaultTransport("https");
    if (g.group_type === "firmware") {
      try {
        const [cap, cred] = await Promise.all([fetchGroupActionCapability(g.id), fetchGroupActionCredentials(g.id)]);
        setActionCapability(cap);
        if (cred.username_mode === "custom") { setDefaultUsernameMode("custom"); setDefaultUsername(cred.username || ""); }
        setDefaultPasswordMode(cred.password_mode === "custom" ? "custom" : "none");
        setDefaultPasswordConfigured(!!cred.password_available); setDefaultPasswordTouched(false);
        setDefaultTransport(cred.transport || "https");
      } catch (e: unknown) { setError(e instanceof Error ? e.message : String(e)); }
    }
  }

  async function onAdd() {
    if (!name.trim()) return;
    setError("");
    setNotice("");

    if (groupType === "role" && !roleId.trim()) {
      setError("Please select a role");
      return;
    }

    try {
      const created = await addGroupZ4({
        name, color, description,
        priority: groupType === "role" ? (priority || undefined) : undefined,
        group_type: groupType,
        role_id: groupType === "role" ? roleId : undefined,
      });

      let actionWarning = "";
      try {
        await saveFirmwareActionConfig(created, true);
      } catch (e: unknown) {
        actionWarning = e instanceof Error ? e.message : String(e);
      }

      resetForm();
      await loadGroups();
      if (actionWarning) setNotice(`Group created successfully. Optional Automation & Control settings were not saved: ${actionWarning}`);
      else setNotice("Group created successfully.");
    } catch (e: unknown) { setError(e instanceof Error ? e.message : String(e)); }
  }

  async function onUpdate() {
    if (!editing) return;
    setError("");
    setNotice("");

    if (groupType === "role" && !roleId.trim()) {
      setError("Please select a role");
      return;
    }

    try {
      const updated: Group = {
        id: editing.id, name, color, description,
        priority: groupType === "role" ? (priority || undefined) : undefined,
        group_type: groupType,
        role_id: groupType === "role" ? roleId : undefined,
      };
      await updateGroupZ4(updated);

      let actionWarning = "";
      try {
        await saveFirmwareActionConfig(updated, false);
      } catch (e: unknown) {
        actionWarning = e instanceof Error ? e.message : String(e);
      }

      resetForm();
      await loadGroups();
      if (actionWarning) setNotice(`Group updated successfully. Optional Automation & Control settings were not saved: ${actionWarning}`);
      else setNotice("Group updated successfully.");
    } catch (e: unknown) { setError(e instanceof Error ? e.message : String(e)); }
  }

  async function onDelete(id: string) {
    if (!(await dialogs.confirm("Delete this group?", true))) return;
    setError("");
    try {
      await deleteGroupZ4(id);
      await loadGroups();
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

    function resetForm() {
    transportTouched.current = false; ++presetRequest.current;
    setEditing(null);
    setName("");
    setColor("#2d6cdf");
    setDescription("");
    setGroupType("tag");
    setRoleId("");
        setPriority("");
    setRebootProfile("");
    setActionCapability(null);
    setDefaultUsernameMode("none"); setDefaultUsername("");
    setDefaultPasswordMode("none"); setDefaultPassword(""); setDefaultPasswordConfigured(false); setDefaultPasswordTouched(false);
    setDefaultTransport("https");
  }

  const byType = useMemo(() => {
    const buckets: Record<"role" | "location" | "firmware" | "tag", Group[]> = {
      role: [],
      location: [],
      firmware: [],
      tag: [],
    };
    for (const g of Array.isArray(sorted) ? sorted : []) {
      const t = (g.group_type || "tag") as
        | "role"
        | "location"
        | "firmware"
        | "tag";
      if (t in buckets) buckets[t].push(g);
      else buckets.tag.push(g);
    }
    return buckets;
  }, [sorted]);

  function HelpTip({ text }: { text: string }) {
    return (
      <span className="groupsHelp" title={text} aria-label={text}>
        i
      </span>
    );
  }

  const isEditing = !!editing;

  return (
    <div className="groupsPage cxGroupsUx" style={{ padding: 16 }}>
      {dialogs.node}
      <div className="cxGroupsHero">
        <div>
          <div className="cxModalEyebrow">{t("uxR7.classification_control")}</div>
          <div className="dashTitle3d" style={{ marginBottom: 6 }}>
            {t("groupsUx.title")}
          </div>
          <div className="groupsSubtitle">
            {t("groupsUx.subtitle")}
          </div>
        </div>
        <div className="cxGroupsMiniStats" aria-label={t("uxR7.group_inventory")}>
          <div><span>{t("uxR7.total")}</span><b>{sorted.length}</b></div>
          <div><span>{t("uxR7.roles")}</span><b>{byType.role.length}</b></div>
          <div><span>{t("uxR7.locations")}</span><b>{byType.location.length}</b></div>
          <div><span>{t("uxR7.firmware")}</span><b>{byType.firmware.length}</b></div>
          <div><span>{t("uxR7.tags")}</span><b>{byType.tag.length}</b></div>
        </div>
      </div>

      {error && (
        <div style={{ color: "#ef4444", marginBottom: 8 }}>
          {error}
        </div>
      )}

      {notice && (
        <div style={{ color: "#86efac", marginBottom: 8 }}>
          {notice}
        </div>
      )}

      {/* Add / Edit Panel */}
      <div className="groupsPanel">
        <div className="groupsPanelHeader">
          <div className="groupsPanelTitle">
            {isEditing ? "Edit group" : "Add group"}
          </div>
          <div className="groupsPanelHint">
            {isEditing
              ? "Update group attributes. Changing type may affect device classification."
              : "Create a group and assign it to devices."}
          </div>
        </div>

        <div className="groupsFormGrid">
          <div className="groupsField">
            <div className="groupsLabel">
              Name <HelpTip text="Human-friendly group name shown across the UI." />
            </div>
            <input
              className="groupsInput"
              placeholder="e.g., AP7"
              value={name}
              onChange={e => setName(e.target.value)}
              disabled={isEditing}
            />
          </div>

          <div className="groupsField">
            <div className="groupsLabel">
              Color <HelpTip text="Used for chips and labels. Pick a color with good contrast." />
            </div>
            <input
              className="groupsColor"
              type="color"
              value={color}
              onChange={e => setColor(e.target.value)}
              aria-label="Group color"
            />
          </div>

          <div className="groupsField groupsFieldSpan2">
            <div className="groupsLabel">
              Description <HelpTip text="Optional. Briefly explain what this group represents." />
            </div>
            <input
              className="groupsInput"
              placeholder="Optional description"
              value={description}
              onChange={e => setDescription(e.target.value)}
            />
          </div>

          <div className="groupsField groupsFieldSpan2">
            <div className="groupsLabel">
              Group type <HelpTip text="Roles, Locations, Firmware, and Tags are used across the project." />
            </div>
            <div className="groupsTypeRow">
              {(["role", "location", "firmware", "tag"] as const).map(t => (
                <label
                  key={t}
                  className={
                    "groupsTypePill " +
                    (groupType === t ? "groupsTypePillActive" : "")
                  }
                >
                  <input
                    type="radio"
                    name="groupType"
                    value={t}
                    checked={groupType === t}
                    onChange={() => setGroupType(t)}
                    style={{ display: "none" }}
                  />
                  {t.toUpperCase()}
                </label>
              ))}
            </div>
          </div>

          {groupType === "role" && (
            <div className="groupsRoleBox groupsFieldSpan2">
              <div className="groupsRoleTitle">Role configuration</div>
              <div className="groupsRoleGrid">
                <div className="groupsField">
                  <div className="groupsLabel">
                    Role id <HelpTip text="Links this group to a role used by ping profiles and device classification." />
                  </div>
                  <select
                    className="groupsSelect"
                    value={roleId}
                    onChange={e => setRoleId(e.target.value)}
                  >
                    <option value="">Select role</option>
                    {roleOptions.map(r => (
                      <option key={r} value={r}>
                        {r}
                      </option>
                    ))}
                  </select>
                </div>

                <div className="groupsField">
                  <div className="groupsLabel">
                    Priority <HelpTip text="Overrides default priority for devices assigned to this role group." />
                  </div>
                  <select
                    className="groupsSelect"
                    value={priority}
                    onChange={e => setPriority(e.target.value)}
                  >
                    <option value="">Default (from role)</option>
                    <option value="HIGH">HIGH</option>
                    <option value="NORMAL">NORMAL</option>
                    <option value="LOW">LOW</option>
                  </select>
                </div>
              </div>
            </div>
          )}
          {groupType === "firmware" && (
            <div className="groupsRoleBox groupsFieldSpan2">
              <div className="groupsRoleTitle">{t("groupsUx.capability")}</div>
              <div className="cxStateRail" style={{ marginBottom: 12 }}>
                <StatusPill tone={actionCapability?.enabled ? "ok" : "muted"}>{actionCapability?.enabled ? t("status.enabled") : t("status.disabled")}</StatusPill>
                <StatusPill tone={(actionCapability?.methods?.length || 0) > 0 ? "info" : "unknown"}>{t("groupsUx.methods")}: {actionCapability?.methods?.length || 0}</StatusPill>
                <StatusPill tone={(actionCapability?.verification?.length || 0) > 0 ? "ok" : "warning"}>{t("groupsUx.verification")}: {actionCapability?.verification?.length || 0}</StatusPill>
                <StatusPill tone={(defaultUsernameMode === "custom" || defaultPasswordMode === "custom") ? "info" : "muted"}>{t("groupsUx.credentials")}</StatusPill>
              </div>
              {!isEditing && (
                <div className="groupsField">
                  <div className="groupsLabel">Capability preset <HelpTip text="Optional control preset for this Firmware Group. The group remains valid for inventory/monitoring even when control is not configured." /></div>
                  <select className="groupsSelect" value={rebootProfile} onChange={e => void selectRebootPreset(e.target.value)}>
                    <option value="">None (reboot disabled until configured)</option>
                    {Object.entries(rebootProfiles).sort((a,b)=>a[1].localeCompare(b[1])).map(([value,label]) => <option key={value} value={value}>{label}</option>)}
                  </select>
                </div>
              )}

              {isEditing && (
                <div style={{display:"grid",gridTemplateColumns:"1fr auto",gap:8,alignItems:"end",marginBottom:12}}>
                  <div className="groupsField">
                    <div className="groupsLabel">Reboot capability preset</div>
                    <select className="groupsSelect" value={rebootProfile} onChange={e => {++presetRequest.current;setRebootProfile(e.target.value);}}>
                      <option value="">Select preset</option>
                      {Object.entries(rebootProfiles).sort((a,b)=>a[1].localeCompare(b[1])).map(([value,label]) => <option key={value} value={value}>{label}</option>)}
                    </select>
                  </div>
                  <button type="button" className="groupsBtn groupsBtnGhost" disabled={!rebootProfile || !editing} onClick={async()=>{
                    if (!editing || !rebootProfile) return;
                    await selectRebootPreset(rebootProfile, true);
                  }}>Load preset</button>
                  {!actionCapability && <button type="button" className="groupsBtn groupsBtnGhost" onClick={()=>setActionCapability({group_id:editing?.id || "pending",group_name:name,action:"reboot",enabled:true,methods:[],verification:["uptime","monitoring","management"]})}>Create custom capability</button>}
                  <div style={{fontSize:12,opacity:.7,gridColumn:"1 / -1"}}>{actionCapability ? "Load a preset to replace the reboot methods and verification settings. Changes are saved with Update." : "No reboot capability is configured yet. Load a preset or create a custom capability on this existing Firmware Group; changes are saved with Update."}</div>
                </div>
              )}
              {isEditing && actionCapability && (
                <div style={{display:"grid",gap:8,marginBottom:12}}>
                  <label style={{display:"flex",gap:8,alignItems:"center"}}><input type="checkbox" checked={actionCapability.enabled} onChange={e=>setActionCapability({...actionCapability,enabled:e.target.checked})}/> Reboot capability enabled</label>
                  {actionCapability.methods.map((m,idx)=>(
                    <div key={m.id} style={{border:"1px solid rgba(255,255,255,.1)",borderRadius:8,padding:8}}>
                      <div style={{display:"flex",gap:8,alignItems:"center",marginBottom:6}}>
                        <input type="checkbox" checked={m.enabled} onChange={e=>updateMethod(idx,{enabled:e.target.checked})}/>
                        <strong>{idx+1}. {m.id}</strong><span style={{opacity:.65}}>{m.type}</span>
                        <button type="button" className="groupsBtn groupsBtnGhost" onClick={()=>moveMethod(idx,-1)}>↑</button>
                        <button type="button" className="groupsBtn groupsBtnGhost" onClick={()=>moveMethod(idx,1)}>↓</button>
                        <button type="button" className="groupsBtn groupsBtnGhost" onClick={()=>removeMethod(idx)}>Remove</button>
                      </div>
                      {m.type === "ssh" ? <div style={{display:"grid",gridTemplateColumns:"130px 1fr",gap:6,alignItems:"center"}}>
                        <span style={{fontSize:12,opacity:.65}}>SSH port</span><input className="groupsInput" type="number" value={m.ssh_port || 22} onChange={e=>updateMethod(idx,{ssh_port:Number(e.target.value)})}/>
                        <span style={{fontSize:12,opacity:.65}}>Reboot command</span><input className="groupsInput" placeholder="SSH reboot command" value={m.command || ""} onChange={e=>updateMethod(idx,{command:e.target.value})}/>
                        <span style={{fontSize:12,opacity:.65}}>Uptime command</span><input className="groupsInput" placeholder="SSH uptime command" value={m.uptime_command || ""} onChange={e=>updateMethod(idx,{uptime_command:e.target.value})}/>
                        <span style={{fontSize:12,opacity:.65}}>Authentication</span><select className="groupsSelect" value={m.auth || "required"} onChange={e=>updateMethod(idx,{auth:e.target.value as ActionMethod["auth"]})}><option value="required">Username + password required</option><option value="optional">Password optional</option><option value="none">SSH none-auth (username still required)</option></select>
                        <span style={{fontSize:12,opacity:.65}}>Disconnect after command</span><label style={{fontSize:12,display:"flex",gap:7,alignItems:"center"}}><input type="checkbox" checked={!!m.disconnect_means_accepted} onChange={e=>updateMethod(idx,{disconnect_means_accepted:e.target.checked})}/> Treat EOF/reset as accepted</label>
                      </div> : <div style={{fontSize:12,opacity:.75}}>
                        Adapter: {m.adapter} · transport: {m.transport || "inherit"}
                        {m.adapter === "realtek-boa" && <div style={{display:"grid",gridTemplateColumns:"130px 1fr",gap:6,alignItems:"center",marginTop:6}}>
                          <span>Authentication</span>
                          <select className="groupsSelect" value={m.auth || "required"} onChange={e=>updateMethod(idx,{auth:e.target.value as ActionMethod["auth"]})}>
                            <option value="optional">Use configured credentials, or no login</option>
                            <option value="required">Username + password required</option>
                            <option value="none">No web login</option>
                          </select>
                        </div>}
                      </div>}
                    </div>
                  ))}
                  <button type="button" className="groupsBtn groupsBtnGhost" onClick={()=>setActionCapability(prev=>prev ? ({...prev,methods:[...prev.methods,{id:`ssh-${prev.methods.length+1}`,type:"ssh",enabled:true,ssh_port:22,command:"",uptime_command:"",auth:"required",disconnect_means_accepted:true}]}) : prev)}>+ Add SSH method</button>
                  <div style={{display:"flex",gap:14,flexWrap:"wrap",fontSize:12,marginTop:4}}>
                    {(["uptime","monitoring","management"] as const).map(v=><label key={v} style={{display:"flex",gap:6,alignItems:"center"}}><input type="checkbox" checked={(actionCapability.verification || []).includes(v)} onChange={e=>toggleVerification(v,e.target.checked)}/> verify: {v}</label>)}
                  </div>
                </div>
              )}

              <div className="groupsRoleTitle" style={{marginTop:10}}>Default Management Access</div>
              <div style={{display:"grid",gridTemplateColumns:"160px 1fr",gap:8,alignItems:"center"}}>
                <select className="groupsSelect" value={defaultUsernameMode} onChange={e=>setDefaultUsernameMode(e.target.value as "custom"|"none")}><option value="none">No default username</option><option value="custom">Default username</option></select>
                <input className="groupsInput" disabled={defaultUsernameMode!=="custom"} value={defaultUsername} onChange={e=>setDefaultUsername(e.target.value)} placeholder="User-defined default username"/>
                <select className="groupsSelect" value={defaultPasswordMode} onChange={e=>setDefaultPasswordMode(e.target.value as "custom"|"none")}><option value="none">No default password</option><option value="custom">Default password</option></select>
                <div style={{display:"flex",gap:8,alignItems:"center"}}>
                  <input className="groupsInput" style={{flex:1}} type="password" disabled={defaultPasswordMode!=="custom"} value={defaultPassword} onChange={e=>{setDefaultPassword(e.target.value);setDefaultPasswordTouched(true);}} placeholder={defaultPasswordConfigured && !defaultPasswordTouched ? "Saved password unchanged" : "Password may intentionally be empty"}/>
                  {defaultPasswordMode === "custom" && defaultPasswordConfigured && <button type="button" className="groupsBtnSecondary" onClick={()=>{setDefaultPassword("");setDefaultPasswordTouched(true);}}>Set empty password</button>}
                </div>
                <span style={{fontSize:12,opacity:.7}}>Default transport</span>
                <select className="groupsSelect" value={defaultTransport} onChange={e=>{transportTouched.current=true;setDefaultTransport(e.target.value);}}><option value="http">HTTP</option><option value="auto">Auto</option><option value="https">HTTPS</option></select>
                <small style={{display:"block",opacity:.7,marginTop:6}}>Realtek defaults to HTTP. Auto tries HTTP first for Realtek; select HTTPS explicitly for devices that support it. Saved device overrides take priority.</small>
              </div>
              <div style={{fontSize:12,opacity:.58,marginTop:7}}>Defaults are defined by you, never assumed by Core-X. Devices can inherit them, override either field independently, or explicitly use None.</div>
            </div>
          )}        </div>

        <div className="groupsActions">
          {!isEditing ? (
            <button className="groupsBtn groupsBtnPrimary" onClick={onAdd}>
              Add group
            </button>
          ) : (
            <>
              <button className="groupsBtn groupsBtnPrimary" onClick={onUpdate}>
                Update
              </button>
              <button className="groupsBtn groupsBtnGhost" onClick={resetForm}>
                Cancel
              </button>
            </>
          )}
          <button className="groupsBtn groupsBtnGhost" onClick={loadGroups}>
            Reload
          </button>
        </div>
      </div>

      {/* Loading */}
      {loading && <div>Loading…</div>}

      {/* Empty State */}
      {!loading && sorted.length === 0 && (
        <div
          style={{
            opacity: 0.7,
            padding: 16,
            border: "1px dashed #334155",
            borderRadius: 6,
          }}
        >
          No groups defined yet.
        </div>
      )}

      {/* 4-column layout */}
      <div className="groupsGrid">
        {([
          { key: "role" as const, title: "Roles", hint: "Used for priority & ping profiles" },
          { key: "location" as const, title: "Locations", hint: "Sites / regions / zones" },
          { key: "firmware" as const, title: "Firmware", hint: "OS / platform labels" },
          { key: "tag" as const, title: "Tags", hint: "Free-form classification" },
        ] as const).map(col => {
          const items = byType[col.key];
          return (
            <div key={col.key} className="groupsColumn">
              <div className="groupsColumnHeader">
                <div className="groupsColumnTitle">{col.title}</div>
                <div className="groupsColumnMeta">
                  {items.length} {items.length === 1 ? "group" : "groups"}
                </div>
                <div className="groupsColumnHint">{col.hint}</div>
              </div>

              <div className="groupsColumnBody">
                {items.length === 0 && (
                  <div className="groupsEmpty">No {col.title.toLowerCase()} yet.</div>
                )}
                {items.map(g => {
                  const t = (g.group_type || "tag") as
                    | "role"
                    | "location"
                    | "firmware"
                    | "tag";
                  const isRole = t === "role";
                  const role = ((g as any).role_id || "") as string;
                  const pr = ((g as any).priority || "") as string;
                  return (
                    <div key={g.id} className="groupCard">
                      <div
                        className="groupDot"
                        style={{ background: g.color || "#64748b" }}
                      />

                      <div className="groupMain">
                        <div className="groupName">{g.name}</div>

                        {isRole && (
                          <div className="groupMetaRow">
                            <span className="groupMetaKey">Role:</span>
                            <span className="groupMetaVal">
                              {role || "—"}
                            </span>
                            <span className="groupMetaSep">•</span>
                            <span className="groupMetaKey">Priority:</span>
                            <span className="groupMetaVal">
                              {pr || "Default"}
                            </span>
                          </div>
                        )}

                        <div className="groupDesc" title={g.description || ""}>
                          {g.description || "—"}
                        </div>
                      </div>

                      <div className="groupActions">
                        <button
                          className="groupsBtn groupsBtnGhost"
                          onClick={() => { void beginEdit(g); }}
                        >
                          Edit
                        </button>

                        <button
                          className="groupsBtn groupsBtnDanger"
                          onClick={() => onDelete(g.id)}
                        >
                          Delete
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
