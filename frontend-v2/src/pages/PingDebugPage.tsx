import { useEffect, useMemo, useRef, useState } from "react";
import { fetchPingDebug } from "../api/ping.z4";
import type { PingDebugInfo } from "../models/PingDebug";

type TreeNode = PingDebugInfo & {
  depth: number;
  hasChildren: boolean;
};

function healthRank(h: string) {
  switch (h) {
    case "offline":
      return 0;
    case "degraded":
      return 1;
    case "online":
      return 2;
    default:
      return 3;
  }
}

function healthColor(h: string) {
  switch (h) {
    case "online":
      return "text-green-400";
    case "degraded":
      return "text-yellow-400";
    case "offline":
      return "text-red-400";
    default:
      return "text-gray-400";
  }
}

export default function PingDebugPage() {
  const [data, setData] = useState<PingDebugInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [lastUpdate, setLastUpdate] = useState<Date | null>(null);

  const timerRef = useRef<number | null>(null);

  const load = () => {
    fetchPingDebug()
      .then((res) => {
        setData(res);
        setLastUpdate(new Date());
      })
      .catch((err) => setError(err.message ?? "Failed to load"))
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    load();
    timerRef.current = window.setInterval(load, 5000);
    return () => {
      if (timerRef.current) clearInterval(timerRef.current);
    };
  }, []);

  const treeRows: TreeNode[] = useMemo(() => {
    if (!data.length) return [];

    const byParent = new Map<string | undefined, PingDebugInfo[]>();
    for (const d of data) {
      const key = d.parentId ?? "__root__";
      if (!byParent.has(key)) byParent.set(key, []);
      byParent.get(key)!.push(d);
    }

    const sortFn = (a: PingDebugInfo, b: PingDebugInfo) => {
      const hr = healthRank(a.health) - healthRank(b.health);
      if (hr !== 0) return hr;
      const pr = (a.priority ?? 999) - (b.priority ?? 999);
      if (pr !== 0) return pr;
      return a.deviceId.localeCompare(b.deviceId);
    };

    const result: TreeNode[] = [];

    const visit = (parentKey: string | undefined, depth: number) => {
      const key = parentKey ?? "__root__";
      const children = (byParent.get(key) ?? []).slice().sort(sortFn);

      for (const child of children) {
        const hasChildren = byParent.has(child.deviceId);
        result.push({ ...child, depth, hasChildren });

        const isOpen = expanded[child.deviceId] ?? true;
        if (hasChildren && isOpen) {
          visit(child.deviceId, depth + 1);
        }
      }
    };

    visit(undefined, 0);
    return result;
  }, [data, expanded]);

  const toggle = (id: string) => {
    setExpanded((e) => ({ ...e, [id]: !(e[id] ?? true) }));
  };

  return (
    <div className="p-6">
      <div className="flex items-center justify-between mb-3">
        <h1 className="text-xl font-semibold">
          Ping Debug — Tree / Sort / Auto-Refresh
        </h1>
        <div className="text-xs text-gray-400">
          {lastUpdate
            ? `Last update: ${lastUpdate.toLocaleTimeString()}`
            : "—"}
        </div>
      </div>

      {loading && <div>Loading…</div>}
      {error && <div className="text-red-500 mb-4">{error}</div>}

      {!loading && !error && treeRows.length === 0 && (
        <div className="text-gray-400">No ping debug data available.</div>
      )}

      {!loading && !error && treeRows.length > 0 && (
        <div className="overflow-auto">
          <table className="min-w-full border border-gray-700 text-sm">
            <thead className="bg-gray-800">
              <tr>
                <th className="px-3 py-2 border">Device</th>
                <th className="px-3 py-2 border">Health</th>
                <th className="px-3 py-2 border">Interval</th>
                <th className="px-3 py-2 border">Reasons</th>
              </tr>
            </thead>
            <tbody>
              {treeRows.map((d) => (
                <tr key={d.deviceId} className="hover:bg-gray-900">
                  <td className="px-3 py-2 border font-mono">
                    <span
                      style={{ paddingLeft: d.depth * 16 }}
                      className="inline-flex items-center gap-1"
                    >
                      {d.hasChildren && (
                        <button
                          onClick={() => toggle(d.deviceId)}
                          className="text-gray-400 hover:text-white"
                        >
                          {expanded[d.deviceId] ?? true ? "▼" : "▶"}
                        </button>
                      )}
                      {d.deviceId}
                    </span>
                  </td>

                  <td
                    className={`px-3 py-2 border font-semibold ${healthColor(
                      d.health
                    )}`}
                  >
                    {d.health}
                  </td>

                  <td className="px-3 py-2 border">
                    {d.nextIntervalMs} ms
                  </td>

                  <td className="px-3 py-2 border">
                    <div className="flex flex-wrap gap-1">
                      {d.reasons?.length ? (
                        d.reasons.map((r, i) => (
                          <span
                            key={i}
                            className="px-2 py-0.5 text-xs rounded bg-gray-700 text-gray-200"
                          >
                            {r}
                          </span>
                        ))
                      ) : (
                        <span className="text-gray-500 text-xs">—</span>
                      )}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
