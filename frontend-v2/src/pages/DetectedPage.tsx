import { useEffect, useMemo, useState } from "react";
import type { UiDevice } from "../models/UiDevice";
import { fromAnnouncedDeviceZ4 } from "../api/adapters/announcementAdapter.z4";
import { normalizeMac } from "../api/adapters/normalize";
import { buildManagedPrefillFromDetected } from "../api/adapters/managedPrefill.z4";
import { fetchTrustedReadZ4 } from "../api/trusted.read.z4";
import { fetchGroupsZ4, type Group } from "../api/groups.z4";
import { upsertTrustedWithParent } from "../api/trusted.upsert_v2.z4";
import { TrustedModal } from "../components/TrustedModal";

type AnnouncedResp = { devices?: unknown[] };

function discoveredModelLabel(d: UiDevice): string {
  // The old Type cell often showed the announcing protocol/vendor family
  // (UBNT/Cisco). For discovery results, operators need the actual device
  // model when the protocol supplied one (for example KT708H / SK Smart).
  const model = String(d.model || "").trim();
  if (model) return model;
  const platform = String(d.platform || "").trim();
  if (platform) return platform;

  // Preserve a meaningful legacy classification only when no real model was
  // discovered. Do not present protocol labels as if they were hardware models.
  const legacy = String(d.type || "").trim();
  const generic = new Set(["ubnt", "cisco", "lldp", "mndp", "ssdp", "unknown"]);
  return legacy && !generic.has(legacy.toLowerCase()) ? legacy : "—";
}

export function DetectedPage() {
  const [loading, setLoading] = useState(true);
  const [err, setErr] = useState<string>("");

  const [trusted, setTrusted] = useState<UiDevice[]>([]);
  const [announced, setAnnounced] = useState<UiDevice[]>([]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [trustedDevices, setTrustedDevices] = useState<UiDevice[]>([]);

  const [search, setSearch] = useState("");

  // Modal state
  const [modalOpen, setModalOpen] = useState(false);
  const [modalInitial, setModalInitial] = useState<{
    mac: string;
    ipv4: string;
    name?: string;
    dtype?: string;
    comment?: string;
    group?: string;
    groups?: Group[];
  } | null>(null);

  async function loadAll() {
    setLoading(true);
    setErr("");
    try {
      // Trusted (DB) — مصدر الحقيقة
      const trustedList = await fetchTrustedReadZ4();
      setTrusted(trustedList);
      setTrustedDevices(Array.isArray(trustedList) ? trustedList : []);

      // Groups (للـ Modal)
      const g = await fetchGroupsZ4();
      setGroups(g);

      // Unified announcement discovery: UBNT + MNDP + LLDP + CDP + SSDP.
      // The backend performs MAC-safe fusion so the same device is not rendered
      // once per protocol. MAC-less observations (for example some SSDP devices)
      // remain visible but cannot be promoted to Managed until identity is known.
      const aRes = await fetch("/api/devices/announced");
      if (!aRes.ok) throw new Error(`GET /api/devices/announced failed (${aRes.status})`);
      const aJson = (await aRes.json()) as AnnouncedResp;
      const list = Array.isArray(aJson?.devices) ? aJson.devices.map(fromAnnouncedDeviceZ4) : [];
      setAnnounced(list);
    } catch (e: any) {
      setErr(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    loadAll();
  }, []);

  // MACs في Trusted
  const trustedMacSet = useMemo(() => {
    const set = new Set<string>();
    for (const t of trusted) {
      const m = normalizeMac(t.mac);
      if (m) set.add(m);
    }
    return set;
  }, [trusted]);

  // Detected = unified announcement observations minus Managed by MAC.
  // MAC-less observations are deliberately kept visible (for example SSDP),
  // but the Add action remains unavailable until a stable MAC identity exists.
  const detected = useMemo(() => {
    const q = search.trim().toLowerCase();
    return announced
      .filter((d) => {
        const mac = normalizeMac(d.mac);
        if (mac && trustedMacSet.has(mac)) return false;
        if (!q) return true;
        const blob = `${mac || ""} ${d.ip || ""} ${d.hostname || ""} ${d.displayName || ""} ${d.vendor || ""} ${d.model || ""} ${d.firmware || ""} ${d.platform || ""} ${d.capabilities || ""} ${d.desc || ""} ${d.port || ""} ${d.type || ""} ${(d.sources || []).join(" ")} ${d.loopStatus || ""} ${d.loopDetail || ""}`.toLowerCase();
        return blob.includes(q);
      })
      .sort((a, b) => {
        const aLoop = a.loopStatus === "LOOP" ? 0 : 1;
        const bLoop = b.loopStatus === "LOOP" ? 0 : 1;
        if (aLoop !== bLoop) return aLoop - bLoop;
        return (a.displayName || a.ip || a.mac || "").localeCompare(b.displayName || b.ip || b.mac || "");
      });
  }, [announced, trustedMacSet, search]);

  function openAddFromDetected(d: UiDevice) {
    // Keep the original Core-X Add -> TrustedModal -> trusted/upsert_v2 flow.
    // The only change is richer, evidence-backed prefill from JMS discovery.
    const initial = buildManagedPrefillFromDetected(d, groups);
    if (!initial) return;
    setModalInitial(initial);
    setModalOpen(true);
  }

  async function onModalSave(data: {
    mac: string;
    ipv4: string;
    name?: string;
    dtype?: string;
    group?: string;
    comment?: string;
    groupIds?: string[];
    parentMac?: string;
    parentChanged?: boolean;
  }) {
    const memberships: Record<string, string[]> = {
      role: [],
      location: [],
      firmware: [],
      tag: [],
    };

    const byId = new Map<string, any>(groups.map((g) => [g.id, g]));
    for (const id of Array.isArray(data.groupIds) ? data.groupIds : []) {
      const g = byId.get(id);
      const gt = String((g as any)?.group_type ?? "tag").toLowerCase();
      if (gt === "role") memberships.role.push(id);
      else if (gt === "location") memberships.location.push(id);
      else if (gt === "firmware") memberships.firmware.push(id);
      else memberships.tag.push(id);
    }

    await upsertTrustedWithParent({
      device: {
        mac: data.mac,
        ipv4: data.ipv4,
        name: data.name,
        dtype: data.dtype,
        comment: data.comment,
        group: data.group,
      },
      memberships,
    }, { changed: data.parentChanged, mac: data.parentMac });

    setModalOpen(false);
    setModalInitial(null);

    // بعد الإضافة: لازم نعيد تحميل علشان الجهاز يختفي من Detected
    await loadAll();
  }

  return (
    <div className="detectedPage" style={{ padding: 16 }}>
      <div className="detectedHeader">
        <div>
          <div className="dashTitle3d" style={{ margin: 0 }}>Detected Devices</div>
          <div className="detectedSubtitle">
            Showing announcement-discovered devices (UBNT / MNDP / LLDP / CDP / SSDP) not already Managed by MAC.
          </div>
        </div>

        <div className="detectedHeaderActions">
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search MAC / IP / name / desc..."
            className="detectedSearch"
          />
          <button onClick={loadAll} className="detectedBtn">
            Refresh
          </button>
        </div>
      </div>

      <div className="detectedStats">
        <div className="detectedStatPill">Trusted: <b>{trusted.length}</b></div>
        <div className="detectedStatPill">Detected: <b>{detected.length}</b></div>
        <div className="detectedStatPill">Reported LOOP: <b>{detected.filter((d) => d.loopStatus === "LOOP").length}</b></div>
      </div>

      {loading && <p style={{ marginTop: 14 }}>Loading...</p>}
      {!loading && err && (
        <div
          style={{
            marginTop: 14,
            padding: 12,
            borderRadius: 10,
            border: "1px solid rgba(255,80,80,0.4)",
            background: "rgba(255,80,80,0.08)",
          }}
        >
          {err}
        </div>
      )}

      {!loading && !err && (
        <div className="trustedTableOuter" style={{ marginTop: 14 }}>
          <div className="trustedTableScroll">
            <table className="trustedTable">
              <thead>
                <tr>
                  <th className="trustedTh">MAC Address</th>
                  <th className="trustedTh">Device</th>
                  <th className="trustedTh">Description</th>
                  <th className="trustedTh">Port</th>
                  <th className="trustedTh">IPv4</th>
                  <th className="trustedTh">Model</th>
                  <th className="trustedTh">Last Seen</th>
                  <th className="trustedTh">Actions</th>
                </tr>
              </thead>
              <tbody>
                {detected.map((d, idx) => (
                  <tr key={`${d.id}:${idx}`} className="trustedRow">
                    <td>{normalizeMac(d.mac) || d.mac || ""}</td>
                    <td style={{ fontWeight: 800 }}>
                      <div>{d.hostname || d.displayName || ""}</div>
                      <div style={{ marginTop: 4, fontSize: 11, opacity: 0.72, fontWeight: 700 }}>
                        {(d.sources || []).join(" + ") || String(d.source || "").toUpperCase()}
                        {d.loopStatus === "LOOP" ? ` · ⚠ LOOP${d.loopDetail ? ` (${d.loopDetail})` : ""}` : ""}
                        {d.loopStatus === "NORMAL" ? " · ✓ NORMAL" : ""}
                      </div>
                    </td>
                    <td className="detectedDesc">
                      <div>{d.desc || [d.vendor, d.model].filter(Boolean).join(" · ")}</div>
                      {(d.firmware || d.version) && (
                        <div style={{ marginTop: 4, fontSize: 11, opacity: 0.72 }}>
                          Firmware: {d.firmware || d.version}
                        </div>
                      )}
                    </td>
                    <td>{d.port || ""}</td>
                    <td>{d.ip || ""}</td>
                    <td style={{ fontWeight: 800 }}>{discoveredModelLabel(d)}</td>
                    <td>{d.lastSeenText || ""}</td>
                    <td>
                      <button
                        onClick={() => openAddFromDetected(d)}
                        className="detectedPrimaryBtn"
                        disabled={!normalizeMac(d.mac)}
                        title={!normalizeMac(d.mac) ? "MAC required before adding to Managed" : "Add to Managed"}
                      >
                        Add to Managed
                      </button>
                    </td>
                  </tr>
                ))}

                {detected.length === 0 && (
                  <tr>
                    <td style={{ padding: 16 }} colSpan={8}>
                      <div className="detectedEmpty">
                        No detected devices (or everything is already managed).
                      </div>
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      <TrustedModal
        open={modalOpen}
        onClose={() => {
          setModalOpen(false);
          setModalInitial(null);
        }}
        onSave={onModalSave}
        groups={groups}
        devices={trustedDevices}
        initial={
          modalInitial
            ? {
                mac: modalInitial.mac,
                ipv4: modalInitial.ipv4,
                name: modalInitial.name,
                dtype: modalInitial.dtype,
                comment: modalInitial.comment,
                group: modalInitial.group,
                groups: modalInitial.groups || [],
              }
            : undefined
        }
      />
    </div>
  );
}
