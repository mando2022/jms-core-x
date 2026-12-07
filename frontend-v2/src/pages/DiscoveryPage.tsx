import { useEffect, useMemo, useState } from "react";
import { fetchGroupsZ4, type Group } from "../api/groups.z4";
import { upsertTrustedWithParent } from "../api/trusted.upsert_v2.z4";
import { fetchTrustedReadZ4 } from "../api/trusted.read.z4";
import {
  fetchDiscoveryNetworksZ4,
  runDiscoveryScanZ4,
  type DiscoveryNetwork,
  type DiscoveryScanDevice,
} from "../api/discovery.z4";
import { TrustedModal } from "../components/TrustedModal";
import { inferDetectedFirmwareGroup } from "../api/adapters/managedPrefill.z4";
import type { UiDevice } from "../models/UiDevice";
import { useTranslation } from "react-i18next";
import { getMessageLang } from "../i18n";
import { Button } from "../components/ui";

function norm(s: unknown): string {
  return typeof s === "string" ? s : "";
}

export function DiscoveryPage() {
  const { i18n } = useTranslation();
  const tMsg = i18n.getFixedT(getMessageLang(i18n.language));
  const [nets, setNets] = useState<DiscoveryNetwork[]>([]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [trustedDevices, setTrustedDevices] = useState<UiDevice[]>([]);
  const [selectedCidr, setSelectedCidr] = useState<string>("");

  const [manualCidr, setManualCidr] = useState<string>("");
  const [startIp, setStartIp] = useState<string>("");
  const [endIp, setEndIp] = useState<string>("");

  const [loading, setLoading] = useState(false);
  const [status, setStatus] = useState<string>("");
  const [error, setError] = useState<string>("");

  const [results, setResults] = useState<DiscoveryScanDevice[]>([]);
  const [q, setQ] = useState("");

  // Modal state (match DetectedPage behavior)
  const [modalOpen, setModalOpen] = useState(false);
  const [modalInitial, setModalInitial] = useState<{
    mac: string;
    ipv4: string;
    name?: string;
    dtype?: string;
    comment?: string;
    group?: string;
    groups?: any[];
  } | null>(null);

  async function load() {
    setError("");
    try {
      const [n, g, t] = await Promise.all([
        fetchDiscoveryNetworksZ4(),
        fetchGroupsZ4(),
        fetchTrustedReadZ4().catch(() => []),
      ]);

      setNets(n);
      setGroups(g);
      setTrustedDevices(Array.isArray(t) ? t : []);

      const auto = n.find((x) => x.auto) || n[0];
      if (auto?.cidr) setSelectedCidr(auto.cidr);
    } catch (e: any) {
      setError(e?.message || "Failed to load discovery data");
    }
  }

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const filtered = useMemo(() => {
    const qq = q.trim().toLowerCase();
    if (!qq) return results;

    return results.filter((d) => {
      const ip = norm(d.ip).toLowerCase();
      const mac = norm(d.mac).toLowerCase();
      const type = norm(d.type).toLowerCase();
      const vendor = norm(d.vendor).toLowerCase();
      const family = norm(d.family).toLowerCase();
      const model = norm(d.model).toLowerCase();
      const firmware = norm(d.firmware).toLowerCase();
      const evidence = (d.evidence || []).map((e) => `${e.source} ${e.kind} ${e.value}`).join(" ").toLowerCase();
      return (
        ip.includes(qq) ||
        mac.includes(qq) ||
        type.includes(qq) ||
        vendor.includes(qq) ||
        family.includes(qq) ||
        model.includes(qq) ||
        firmware.includes(qq) ||
        evidence.includes(qq)
      );
    });
  }, [results, q]);

  const counts = useMemo(() => {
    let trusted = 0;
    let classified = 0;
    for (const d of results) {
      if (d.trusted) trusted++;
      if (d.type && d.type !== "Unknown" && (d.confidence || 0) > 0) classified++;
    }
    return {
      total: results.length,
      trusted,
      notTrusted: results.length - trusted,
      classified,
      unclassified: results.length - classified,
    };
  }, [results]);

  function buildPayload():
    | { cidr: string }
    | { start_ip: string; end_ip: string } {
    const c = manualCidr.trim();
    const s = startIp.trim();
    const e = endIp.trim();

    if (c) return { cidr: c };
    if (s && e) return { start_ip: s, end_ip: e };
    return { cidr: selectedCidr };
  }

  async function onScan() {
    setError("");
    setLoading(true);
    setStatus("Scanning...");
    setResults([]);

    try {
      const payload = buildPayload();
      const res = await runDiscoveryScanZ4(payload);
      setResults(res);
      setStatus(`Scan complete. Devices: ${res.length}`);
    } catch (e: any) {
      setError(e?.message || "Scan failed");
      setStatus("");
    } finally {
      setLoading(false);
    }
  }

  function openDevice(ip: string) {
    const clean = ip.trim();
    if (!clean) return;
    window.open(`http://${clean}`, "_blank", "noopener,noreferrer");
  }
  function openAddFromScan(dev: DiscoveryScanDevice) {
    const ip = norm(dev.ip).trim();
    const mac = norm(dev.mac).trim();
    const dtype = norm(dev.type) || norm(dev.family) || norm(dev.vendor) || norm(dev.model) || "";

    if (!mac) return;

    const firmwareGroup = inferDetectedFirmwareGroup(
      {
        id: `scan:${mac}`,
        mac,
        ip,
        displayName: norm(dev.model) || norm(dev.family) || norm(dev.type) || ip,
        hostname: undefined,
        vendor: norm(dev.vendor),
        type: norm(dev.type),
        model: norm(dev.model),
        platform: norm(dev.family),
        version: norm(dev.firmware),
        firmware: norm(dev.firmware),
        sources: Array.isArray(dev.sources) ? dev.sources : [],
        source: "unknown",
        trusted: !!dev.trusted,
        raw: dev,
      },
      groups,
    );

    setModalInitial({
      mac,
      ipv4: ip,
      // Preserve the historic Silent Scan onboarding behavior: model is
      // evidence, not a user-defined device name.
      name: "",
      dtype,
      comment: "",
      group: "",
      groups: firmwareGroup ? [firmwareGroup] : [],
    });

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
    setError("");

    try {
      const { groupIds, ...legacy } = data as any;

      const memberships: Record<string, string[]> = {
        role: [],
        location: [],
        firmware: [],
        tag: [],
      };
      const byId = new Map<string, any>(groups.map((g) => [g.id, g]));
      for (const id of Array.isArray(groupIds) ? groupIds : []) {
        const g = byId.get(id);
        const gt = String((g as any)?.group_type ?? "tag").toLowerCase();
        if (gt === "role") memberships.role.push(id);
        else if (gt === "location") memberships.location.push(id);
        else if (gt === "firmware") memberships.firmware.push(id);
        else memberships.tag.push(id);
      }

      await upsertTrustedWithParent({
        device: {
          mac: legacy.mac,
          ipv4: legacy.ipv4,
          name: legacy.name,
          dtype: legacy.dtype,
          comment: legacy.comment,
          group: legacy.group,
        },
        memberships,
      }, { changed: data.parentChanged, mac: data.parentMac });

      setModalOpen(false);
      setModalInitial(null);
    } catch (err: any) {
      setError(err?.message || "failed to add device");
    }
  }


  return (
    <div className="trustedPage">
      <div
        style={{
          display: "flex",
          alignItems: "flex-end",
          justifyContent: "space-between",
          gap: 12,
          flexWrap: "wrap",
        }}
      >
        <div>
          <div className="dashTitle3d" style={{ margin: 0 }}>
            Discovery
          </div>
          <div style={{ opacity: 0.75, marginTop: 6, maxWidth: 920 }}>
            Silent device search: local-L2 reachability + ARP identity + evidence-based HTTP/HTTPS/SSH/TCP fingerprinting.
          </div>
        </div>

        <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
          <input
            value={q}
            onChange={(e) => setQ(e.target.value)}
            placeholder="Search IP / MAC / vendor / family / model / evidence..."
            style={{
              minWidth: 320,
              padding: "10px 12px",
              borderRadius: 10,
              border: "1px solid #334155",
              background: "#0b1220",
              color: "#e5e7eb",
            }}
          />
          <button onClick={load} disabled={loading} style={{ padding: "10px 12px", borderRadius: 10 }}>
            Reload
          </button>
        </div>
      </div>

      <div
        style={{
          marginTop: 14,
          display: "flex",
          gap: 12,
          flexWrap: "wrap",
          alignItems: "center",
        }}
      >
        <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
          Network:
          <select
            value={selectedCidr}
            onChange={(e) => setSelectedCidr(e.target.value)}
            style={{ padding: "8px 10px", minWidth: 260 }}
            disabled={loading}
          >
            {nets.length === 0 ? <option value="">No networks found</option> : null}
            {nets.map((n) => (
              <option key={n.cidr} value={n.cidr}>
                {n.label} ({n.cidr})
              </option>
            ))}
          </select>
        </label>

        <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
          CIDR override:
          <input
            value={manualCidr}
            onChange={(e) => setManualCidr(e.target.value)}
            placeholder="e.g. 192.168.10.0/24"
            style={{ padding: "8px 10px", minWidth: 220 }}
            disabled={loading}
          />
        </label>

        <label style={{ display: "flex", alignItems: "center", gap: 8 }}>
          Range:
          <input
            value={startIp}
            onChange={(e) => setStartIp(e.target.value)}
            placeholder="Start IP"
            style={{ padding: "8px 10px", width: 160 }}
            disabled={loading}
          />
          <input
            value={endIp}
            onChange={(e) => setEndIp(e.target.value)}
            placeholder="End IP"
            style={{ padding: "8px 10px", width: 160 }}
            disabled={loading}
          />
        </label>

        <Button variant="primary" loading={loading} onClick={onScan} disabled={loading}>
          {loading ? "Scanning..." : "Run Scan"}
        </Button>

        <div style={{ opacity: 0.9 }}>
          Total: <b>{counts.total}</b> | Managed: <b>{counts.trusted}</b> | Not managed:{" "}
          <b>{counts.notTrusted}</b> | Classified: <b>{counts.classified}</b> | Unclassified:{" "}
          <b>{counts.unclassified}</b>
        </div>
      </div>

      {status ? <div style={{ marginTop: 10, opacity: 0.9 }}>{status}</div> : null}
      {error ? <div style={{ marginTop: 10, color: "#ff6b6b" }}>{error}</div> : null}

      <div className="trustedTableOuter" style={{ marginTop: 14 }}>
        <div className="trustedTableScroll">
          <table className="trustedTable" style={{ width: "100%" }}>
            <thead>
              <tr>
                <th className="trustedTh">IP Address</th>
                <th className="trustedTh">MAC Address</th>
                <th className="trustedTh">Fingerprint</th>
                <th className="trustedTh">Model / Firmware</th>
                <th className="trustedTh">Confidence</th>
                <th className="trustedTh">Managed</th>
                <th className="trustedTh">Actions</th>
              </tr>
            </thead>
            <tbody>
              {filtered.map((d) => (
                <tr key={`${d.ip}-${d.mac ?? ""}`} className="trustedRow">
                  <td>{d.ip}</td>
                  <td style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace" }}>
                    {d.mac || "-"}
                  </td>
                  <td style={{ minWidth: 220 }}>
                    <div style={{ fontWeight: 800 }}>{d.family || d.type || "Unknown"}</div>
                    <div style={{ marginTop: 3, fontSize: 12, opacity: 0.72 }}>
                      {[d.vendor, ...(d.sources || [])].filter(Boolean).join(" · ") || "ARP only"}
                    </div>
                    {(d.evidence?.length || d.services?.length) ? (
                      <details style={{ marginTop: 6 }}>
                        <summary style={{ cursor: "pointer", fontSize: 12, opacity: 0.86 }}>Evidence</summary>
                        <div style={{ marginTop: 6, display: "grid", gap: 4, maxWidth: 520 }}>
                          {(d.evidence || []).slice(0, 12).map((e, idx) => (
                            <div key={`${e.source}-${e.kind}-${idx}`} style={{ fontSize: 11, lineHeight: 1.35, opacity: 0.82 }}>
                              <b>{String(e.source || "evidence").toUpperCase()}</b> · {e.kind}: {e.value}
                              {e.weight ? ` (+${e.weight})` : ""}
                            </div>
                          ))}
                          {(d.services || []).map((svc, idx) => (
                            <div key={`${svc.protocol}-${svc.port}-${idx}`} style={{ fontSize: 11, lineHeight: 1.35, opacity: 0.82 }}>
                              <b>SERVICE</b> · {svc.protocol}/{svc.port}: {svc.state}{svc.detail ? ` · ${svc.detail}` : ""}
                            </div>
                          ))}
                        </div>
                      </details>
                    ) : null}
                  </td>
                  <td>
                    <div style={{ fontWeight: 800 }}>{d.model || "-"}</div>
                    {d.firmware ? <div style={{ marginTop: 3, fontSize: 12, opacity: 0.72 }}>Firmware: {d.firmware}</div> : null}
                  </td>
                  <td>
                    <span
                      style={{
                        padding: "4px 10px",
                        borderRadius: 999,
                        background:
                          (d.confidence || 0) >= 80
                            ? "rgba(15,185,129,.16)"
                            : (d.confidence || 0) >= 50
                              ? "rgba(245,158,11,.16)"
                              : "rgba(100,116,139,.16)",
                        fontSize: 12,
                        fontWeight: 800,
                      }}
                    >
                      {d.type && d.type !== "Unknown" ? `${d.confidence || 0}%` : "UNCLASSIFIED"}
                    </span>
                  </td>
                  <td>
                    <span
                      style={{
                        padding: "4px 10px",
                        borderRadius: 999,
                        background: d.trusted ? "rgba(0,180,0,.18)" : "rgba(220,0,0,.18)",
                        color: d.trusted ? "#7CFF7C" : "#FFB3B3",
                        fontSize: 12,
                        fontWeight: 800,
                        letterSpacing: 0.6,
                      }}
                    >
                      {d.trusted ? "YES" : "NO"}
                    </span>
                  </td>
                  <td style={{ display: "flex", gap: 8, alignItems: "center" }}>
                    <button onClick={() => openDevice(d.ip)} style={{ padding: "6px 10px" }}>
                      Open
                    </button>
                    <button
                      onClick={() => openAddFromScan(d)}
                      disabled={!!d.trusted || !d.mac}
                      title={!d.mac ? tMsg("validation.mac_required_short") : d.trusted ? tMsg("validation.already_managed") : tMsg("validation.add_to_managed")}
                      style={{ padding: "6px 10px" }}
                    >
                      Add
                    </button>
                  </td>
                </tr>
              ))}
              {filtered.length === 0 ? (
                <tr>
                  <td colSpan={7} style={{ padding: "12px 8px", opacity: 0.8 }}>
                    No results.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </div>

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
