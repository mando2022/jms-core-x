import { useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { getMessageLang } from "../i18n";
import type { Group } from "../api/groups.z4";
import { fetchTopologyLinks } from "../api/topology.z4";
import { fetchDeviceTopologyLinks, type DeviceTopologyMember } from "../api/topology.z4";
import type { UiDevice } from "../models/UiDevice";
import { GroupMultiSelect } from "./GroupMultiSelect";
import { GroupSingleSelect } from "./GroupSingleSelect";
import { normalizeIp } from "../api/adapters/normalize";

const PRIORITY_SCORE: Record<string, number> = { LOW: 1, NORMAL: 2, HIGH: 3 };

function normMac(v: string): string {
  return String(v || "").trim().toLowerCase().replace(/-/g, ":");
}

function pickPrimaryGroupNameByIds(ids: string[], groups: Group[]): string {
  if (!ids?.length) return "";
  const picked = groups
    .filter((g) => ids.includes(g.id))
    .map((g) => ({ name: g.name, priority: (g as any)?.priority ?? "NORMAL" }));
  if (!picked.length) return "";
  picked.sort((a, b) => {
    const pa = PRIORITY_SCORE[a.priority] ?? 2;
    const pb = PRIORITY_SCORE[b.priority] ?? 2;
    if (pa !== pb) return pb - pa;
    return a.name.localeCompare(b.name);
  });
  return picked[0].name;
}

function splitGroupsByType(groups: Group[]) {
  const out = { role: [] as Group[], firmware: [] as Group[], location: [] as Group[], tag: [] as Group[] };
  for (const g of groups) {
    const gt = String((g as any)?.group_type ?? "tag").toLowerCase();
    if (gt === "role") out.role.push(g);
    else if (gt === "firmware") out.firmware.push(g);
    else if (gt === "location") out.location.push(g);
    else out.tag.push(g);
  }
  return out;
}

type SaveData = {
  mac: string;
  ipv4: string;
  name?: string;
  dtype?: string;
  group?: string;
  comment?: string;
  groupIds?: string[];
  parentMac?: string;
  parentChanged?: boolean;
  // Kept for source compatibility with callers from older Core-X builds.
  upstreamMac?: string;
  downstreamMac?: string;
};

type Props = {
  open: boolean;
  isEdit?: boolean;
  onClose: () => void;
  onSave: (data: SaveData) => Promise<void>;
  groups: Group[];
  devices?: UiDevice[]; // retained for caller compatibility
  initial?: {
    mac?: string;
    ipv4?: string;
    name?: string;
    dtype?: string;
    group?: string;
    comment?: string;
    groups?: Group[];
  };
};

export function TrustedModal({ open, isEdit = false, onClose, onSave, groups, initial }: Props) {
  const [mac, setMac] = useState("");
  const [ipv4, setIpv4] = useState("");
  const [name, setName] = useState("");
  const [dtype, setDtype] = useState("");
  const [group, setGroup] = useState("");
  const [groupIds, setGroupIds] = useState<string[]>([]);
  const [comment, setComment] = useState("");
  const [showMore, setShowMore] = useState(false);
  const [hasTechLink, setHasTechLink] = useState(false);
  const [parentMac, setParentMac] = useState("");
  const [parentDevices, setParentDevices] = useState<DeviceTopologyMember[]>([]);
  const [parentLoading, setParentLoading] = useState(false);
  const [parentLoadError, setParentLoadError] = useState(false);
  const parentEditedRef = useRef(false);
  const [err, setErr] = useState("");
  const initialLocationIdRef = useRef<string>("");

  const { i18n } = useTranslation();
  const tMsg = i18n.getFixedT(getMessageLang(i18n.language));
  const grouped = useMemo(() => splitGroupsByType(groups), [groups]);

  const sortByPriorityThenName = (a: Group, b: Group) => {
    const pa = PRIORITY_SCORE[(a as any)?.priority ?? "NORMAL"] ?? 2;
    const pb = PRIORITY_SCORE[(b as any)?.priority ?? "NORMAL"] ?? 2;
    if (pa !== pb) return pb - pa;
    return a.name.localeCompare(b.name);
  };

  const roles = useMemo(() => [...grouped.role].sort(sortByPriorityThenName), [grouped]);
  const firmwares = useMemo(() => [...grouped.firmware].sort(sortByPriorityThenName), [grouped]);
  const locations = useMemo(() => [...grouped.location].sort(sortByPriorityThenName), [grouped]);
  const tags = useMemo(() => [...grouped.tag].sort(sortByPriorityThenName), [grouped]);

  useEffect(() => {
    if (!open) return;
    setMac(initial?.mac || "");
    setIpv4(initial?.ipv4 || "");
    setName(initial?.name || "");
    setDtype(initial?.dtype || "");
    setGroup(initial?.group || "");
    setComment(initial?.comment || "");
    setErr("");
    setHasTechLink(false);
    setParentMac("");
    setParentDevices([]);
    setParentLoadError(false);
    parentEditedRef.current = false;
    setShowMore(!!String(initial?.comment || "").trim());

    const savedIds = (initial?.groups || []).map((g) => g.id);
    setGroupIds(savedIds);
    const primaryName = pickPrimaryGroupNameByIds(savedIds, groups);
    setGroup(primaryName || initial?.group || "");

    const savedLoc = (initial?.groups || []).find((g) => groups.some((known) => known.id === g.id && known.group_type === "location"));
    initialLocationIdRef.current = savedLoc?.id || "";
  // Initialize only when the modal opens/target device changes. Background
  // discovery/monitoring refreshes must never wipe fields while the operator types.
  }, [open, initial?.mac]);

  useEffect(() => {
    if (!open) return;
    let alive = true;
    setParentLoading(true);
    setParentLoadError(false);
    void fetchDeviceTopologyLinks().then(({ devices, links }) => {
      if (!alive) return;
      setParentDevices(devices);
      const ownMac = normMac(initial?.mac || "");
      const parent = links.find(l => l.enabled && normMac(l.downstream_mac) === ownMac)?.upstream_mac || "";
      if (!parentEditedRef.current) setParentMac(parent);
    }).catch(() => {
      if (alive) { setParentDevices([]); setParentLoadError(true); }
    }).finally(() => { if (alive) setParentLoading(false); });
    return () => { alive = false; };
  }, [open, initial?.mac]);

  useEffect(() => {
    if (!open) return;
    setGroupIds((prev) => {
      const next = [...prev];
      let changed = false;
      // Smart but evidence-safe defaults: only auto-select when there is exactly
      // one possible Role/Location. We never guess between multiple policies/sites.
      if (!next.some((id) => roles.some((g) => g.id === id)) && roles.length === 1) { next.push(roles[0].id); changed = true; }
      if (!next.some((id) => locations.some((g) => g.id === id)) && locations.length === 1) { next.push(locations[0].id); changed = true; }
      if (changed) setGroup(pickPrimaryGroupNameByIds(next, groups));
      return next;
    });
  }, [open, roles, locations, groups]);

  // Read site links so a Location edit can warn about an existing dependency.
  useEffect(() => {
    if (!open || !initial?.mac) return;
    let alive = true;
    (async () => {
      try {
        const links = await fetchTopologyLinks();
        if (!alive) return;
        const m = normMac(initial.mac || "");
        setHasTechLink(
          links.some((l) => !!l.enabled && (normMac(l.upstream_device_mac || "") === m || normMac(l.downstream_device_mac || "") === m)),
        );
      } catch {
        // Topology awareness is advisory and must never block device editing.
      }
    })();
    return () => { alive = false; };
  }, [open, initial?.mac]);

  const selectedLocationId = useMemo(() => {
    const locIds = groupIds.filter((id) => locations.some((l) => l.id === id));
    return locIds[0] || "";
  }, [groupIds, locations]);

  const showLocationTechWarning = useMemo(() => {
    const prev = initialLocationIdRef.current;
    return !!prev && !!selectedLocationId && prev !== selectedLocationId && hasTechLink;
  }, [selectedLocationId, hasTechLink]);

  function replaceSingleKind(prev: string[], kindGroups: Group[], id: string) {
    const rest = prev.filter((gid) => !kindGroups.some((g) => g.id === gid));
    return id ? [...rest, id] : rest;
  }

  async function submit() {
    if (!mac.trim()) { setErr(tMsg("validation.mac_required")); return; }
    const ipNorm = normalizeIp(ipv4);
    if (!ipNorm) {
      const raw = String(ipv4 || "").trim();
      setErr(raw ? tMsg("validation.ip_invalid") : tMsg("validation.ip_required"));
      return;
    }

    const hasRole = roles.some((g) => groupIds.includes(g.id));
    const hasLocation = locations.some((g) => groupIds.includes(g.id));
    if (!hasRole) { setErr(tMsg("validation.role_required")); return; }
    if (!hasLocation) { setErr(tMsg("validation.location_required")); return; }

    try {
      await onSave({ mac, ipv4: ipNorm, name, dtype, group, comment, groupIds, parentMac, parentChanged: parentEditedRef.current });
      onClose();
    } catch (e: unknown) {
      setErr(e instanceof Error ? e.message : "failed to save device");
    }
  }

  if (!open) return null;

  return createPortal(
    <div className="modal">
      <div className="modal-content">
        <div className="modal-body">
          <div className="trustedModalHeader">
            <h3 className="trustedModalTitle">{isEdit ? "Edit Network Device" : "Add Network Device"}</h3>
            <button type="button" className="trustedModalClose" onClick={onClose} aria-label="Close" title="Close">×</button>
          </div>
          <div className="trustedModalDivider" />

          {err && <div style={{ color: "red", marginBottom: 8 }}>{err}</div>}

          <div className="trustedModalPanel">
            <div className="trustedModalPanelTitle">Device Info</div>
            <div className="trustedModalGrid2">
              <input placeholder="MAC" value={mac} onChange={(e) => setMac(e.target.value)} className="trustedModalField" disabled={isEdit} />
              <input placeholder="IPv4" value={ipv4} onChange={(e) => setIpv4(e.target.value)} className="trustedModalField" />
              <input placeholder="Name" value={name} onChange={(e) => setName(e.target.value)} className="trustedModalField" />
              <input placeholder="Type" value={dtype} onChange={(e) => setDtype(e.target.value)} className="trustedModalField" />
            </div>
          </div>

          <div className="trustedModalPanel" style={{ marginTop: 12 }}>
            <div className="trustedModalPanelTitle">Classification</div>
            <div className="trustedModalGrid3">
              <div className="trustedModalFieldBlock">
                <div className="trustedModalLabel">Role</div>
                <GroupSingleSelect
                  groups={roles}
                  value={groupIds}
                  placeholder={roles.length === 0 ? "Create a Role group first" : "Select role"}
                  onChange={(id) => setGroupIds((prev) => replaceSingleKind(prev, roles, id))}
                />
              </div>

              <div className="trustedModalFieldBlock">
                <div className="trustedModalLabel">Firmware <span style={{ opacity: 0.55 }}>(optional)</span></div>
                <GroupSingleSelect
                  groups={firmwares}
                  value={groupIds}
                  allowEmpty
                  placeholder="Not assigned (monitoring only)"
                  onChange={(id) => {
                    setGroupIds((prev) => {
                      const next = replaceSingleKind(prev, firmwares, id);
                      setGroup(pickPrimaryGroupNameByIds(next, groups));
                      return next;
                    });
                  }}
                />
                <div style={{ fontSize: 11, opacity: 0.58, marginTop: 4 }}>
                  Discovery may suggest a Firmware profile. You can clear it; control capabilities are never required to add the device.
                </div>
              </div>

              <div className="trustedModalFieldBlock">
                <div className="trustedModalLabel">Location</div>
                <GroupSingleSelect
                  groups={locations}
                  value={groupIds}
                  placeholder={locations.length === 0 ? "Create a Location group first" : "Select location"}
                  onChange={(id) => {
                    setGroupIds((prev) => {
                      const next = replaceSingleKind(prev, locations, id);
                      setGroup(pickPrimaryGroupNameByIds(next, groups));
                      return next;
                    });
                  }}
                />
              </div>
            </div>

            {showLocationTechWarning && (
              <div className="trustedModalWarning" style={{ marginTop: 10 }}>
                <b>⚠️ This device is already used in Topology.</b>
                <div style={{ opacity: 0.9, marginTop: 4 }}>
                  Saving the device is safe. Review its Topology links after changing Location.
                </div>
              </div>
            )}

            <div className="trustedModalFieldBlock" style={{ marginTop: 12 }}>
              <div className="trustedModalLabel">Receives from (parent device)</div>
              <select className="trustedModalField" value={parentMac} disabled={parentLoading || parentLoadError} onChange={(e) => { parentEditedRef.current = true; setParentMac(e.target.value); }}>
                <option value="">No parent · central/root device</option>
                {parentDevices.filter(d => normMac(d.mac) !== normMac(mac)).map(d => (
                  <option key={d.mac} value={d.mac}>{d.name || d.mac} · {d.mac}{d.location_id === selectedLocationId ? "" : " · another Location"}</option>
                ))}
              </select>
              {parentLoadError && <div role="alert" style={{ color: "#fca5a5", fontSize: 11, marginTop: 4 }}>Could not load device connections. Save the device, then set its parent in Topology.</div>}
              <div style={{ fontSize: 11, opacity: 0.7, marginTop: 4 }}>
                A receiving device can feed this whole Location and multiple devices or other Locations. Add each child from Topology after enrollment. This setting never removes this device's children.
              </div>
            </div>

            <div className="trustedModalTags" style={{ marginTop: 12 }}>
              <div className="trustedModalLabel">Tags</div>
              <GroupMultiSelect
                groups={tags}
                value={groupIds}
                onChange={(ids) => {
                  setGroupIds(ids);
                  setGroup(pickPrimaryGroupNameByIds(ids, groups));
                }}
              />
            </div>
          </div>

          <div style={{ marginTop: 14, paddingTop: 12, borderTop: "1px solid rgba(255,255,255,0.06)" }}>
            <button
              type="button"
              onClick={() => setShowMore((v) => !v)}
              style={{ width: "100%", display: "flex", alignItems: "center", justifyContent: "space-between", padding: "10px 12px", borderRadius: 10, border: "1px solid rgba(255,255,255,0.10)", background: "rgba(255,255,255,0.04)", cursor: "pointer" }}
            >
              <span style={{ fontSize: 13, opacity: 0.9, fontWeight: 600 }}>More</span>
              <span style={{ opacity: 0.7 }}>{showMore ? "▴" : "▾"}</span>
            </button>
            {showMore && (
              <div style={{ marginTop: 12 }}>
                <textarea placeholder="Comment" value={comment} onChange={(e) => setComment(e.target.value)} className="trustedModalTextarea" />
                <div style={{ fontSize: 12, opacity: 0.58, marginTop: 8 }}>
                  More device connections and Management Access can be configured after the device is Managed.
                </div>
              </div>
            )}
          </div>
        </div>

        <div className="modal-footer">
          <button onClick={onClose}>Cancel</button>
          <button onClick={submit}>Save</button>
        </div>
      </div>
    </div>,
    document.body,
  );
}
