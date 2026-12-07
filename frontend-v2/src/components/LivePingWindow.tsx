import { useEffect, useMemo, useRef, useState } from "react";
import type { PingLiveOnceResponse } from "../api/ping.z4";
import { pingLiveOnce } from "../api/ping.z4";

type Props = {
  title: string;
  deviceId: string;
  ip?: string;
  onClose: () => void;
  intervalMs?: number;
  maxPoints?: number;
  /** initial window position */
  initial?: { x: number; y: number };
  /** z-index so multiple windows stack */
  zIndex?: number;
  onFocus?: () => void;
};

type Point = PingLiveOnceResponse & { t: number };

function fmtMs(ms?: number | null) {
  if (ms == null || !Number.isFinite(ms)) return "-";
  const v = Math.round(ms);
  return v < 1 ? "<1ms" : `${v}ms`;
}

export function LivePingWindow({
  title,
  deviceId,
  ip,
  onClose,
  intervalMs = 1200,
  maxPoints = 40,
  initial = { x: 24, y: 96 },
  zIndex = 1000,
  onFocus,
}: Props) {
  const [points, setPoints] = useState<Point[]>([]);
  const [running, setRunning] = useState(true);
  const [err, setErr] = useState<string>("");
  const timer = useRef<number | null>(null);

  // draggable state
  const [pos, setPos] = useState(initial);
  const drag = useRef<{ dx: number; dy: number; active: boolean }>({ dx: 0, dy: 0, active: false });

  useEffect(() => {
    // reset when device changes
    setPoints([]);
    setErr("");
    setRunning(true);
  }, [deviceId]);

  useEffect(() => {
    const tick = async () => {
      try {
        const r = await pingLiveOnce(deviceId, ip);
        const t = Date.now();
        setPoints((prev) => {
          const next = [...prev, { ...r, t }];
          return next.length > maxPoints ? next.slice(next.length - maxPoints) : next;
        });
      } catch (e: any) {
        setErr(String(e?.message || e));
      }
    };

    // run immediately
    if (running) tick();

    if (timer.current) window.clearInterval(timer.current);
    if (running) timer.current = window.setInterval(tick, intervalMs);

    return () => {
      if (timer.current) window.clearInterval(timer.current);
      timer.current = null;
    };
  }, [running, deviceId, ip, intervalMs, maxPoints]);

  const stats = useMemo(() => {
    const n = points.length;
    const ok = points.filter((p) => p.success).length;
    const loss = n ? Math.round(((n - ok) / n) * 100) : 0;
    const last = points[n - 1];
    return { n, ok, loss, last };
  }, [points]);

  const series = useMemo(() => {
    const vals = points.map((p) => (p.success ? (p.latencyMs ?? 0) : 0));
    const max = Math.max(1, ...vals);
    return { vals, max };
  }, [points]);

  const width = 520;
  const height = 90;
  const pad = 6;
  const path = (() => {
    if (series.vals.length < 2) return "";
    const dx = (width - pad * 2) / (series.vals.length - 1);
    return series.vals
      .map((v, i) => {
        const x = pad + i * dx;
        const y = pad + (1 - Math.min(1, v / series.max)) * (height - pad * 2);
        return `${i === 0 ? "M" : "L"}${x.toFixed(1)} ${y.toFixed(1)}`;
      })
      .join(" ");
  })();

  const beginDrag = (clientX: number, clientY: number) => {
    drag.current = { dx: clientX - pos.x, dy: clientY - pos.y, active: true };
  };
  const moveDrag = (clientX: number, clientY: number) => {
    if (!drag.current.active) return;
    setPos({ x: clientX - drag.current.dx, y: clientY - drag.current.dy });
  };
  const endDrag = () => {
    drag.current.active = false;
  };

  useEffect(() => {
    const onMove = (e: MouseEvent) => moveDrag(e.clientX, e.clientY);
    const onUp = () => endDrag();
    window.addEventListener("mousemove", onMove);
    window.addEventListener("mouseup", onUp);
    return () => {
      window.removeEventListener("mousemove", onMove);
      window.removeEventListener("mouseup", onUp);
    };
  }, [pos.x, pos.y]);

  return (
    <div
      onMouseDown={onFocus}
      style={{
        position: "fixed",
        left: pos.x,
        top: pos.y,
        width: 640,
        maxWidth: "calc(100vw - 24px)",
        background: "#0a1020",
        border: "1px solid #1f2937",
        borderRadius: 14,
        padding: 14,
        color: "#e5e7eb",
        boxShadow: "0 20px 60px rgba(0,0,0,0.45)",
        zIndex,
      }}
    >
      {/* Header (draggable) */}
      <div
        onMouseDown={(e) => {
          onFocus?.();
          beginDrag(e.clientX, e.clientY);
        }}
        style={{
          cursor: "grab",
          display: "flex",
          justifyContent: "space-between",
          gap: 12,
          userSelect: "none",
        }}
      >
        <div>
          <div style={{ fontSize: 16, fontWeight: 800 }}>{title}</div>
          <div style={{ marginTop: 4, color: "#94a3b8", fontSize: 12 }}>
            {deviceId}{ip ? ` • ${ip}` : ""}
          </div>
        </div>
        <button onClick={onClose} title="Close">
          ✕
        </button>
      </div>

      <div style={{ marginTop: 10, display: "flex", gap: 10, flexWrap: "wrap", alignItems: "center" }}>
        <span
          style={{
            padding: "2px 10px",
            borderRadius: 999,
            background: stats.last?.success ? "#22c55e" : "#ef4444",
            color: stats.last?.success ? "#000" : "#fff",
            fontSize: 12,
            fontWeight: 700,
          }}
        >
          {stats.last ? (stats.last.success ? "online" : "offline") : "-"}
        </span>
        <span style={{ color: "#cbd5e1", fontSize: 12 }}>
          RTT: <b style={{ color: "#e5e7eb" }}>{fmtMs(stats.last?.latencyMs)}</b>
        </span>
        <span style={{ color: "#cbd5e1", fontSize: 12 }}>
          Loss: <b style={{ color: "#e5e7eb" }}>{stats.loss}%</b>
        </span>
        <span style={{ color: "#cbd5e1", fontSize: 12 }}>
          Samples: <b style={{ color: "#e5e7eb" }}>{stats.n}</b>
        </span>

        <div style={{ marginLeft: "auto", display: "flex", gap: 8 }}>
          <button onClick={() => setRunning((v) => !v)}>{running ? "Pause" : "Resume"}</button>
          <button onClick={() => setPoints([])} title="Clear local history">
            Clear
          </button>
        </div>
      </div>

      <div style={{ marginTop: 10, border: "1px solid #1f2937", borderRadius: 12, padding: 10, background: "#0b1226" }}>
        <svg width={width} height={height} style={{ display: "block", width: "100%" }}>
          <path d={path} fill="none" stroke="rgba(255,255,255,0.85)" strokeWidth={2} />
        </svg>
        <div style={{ display: "flex", justifyContent: "space-between", marginTop: 6, color: "#94a3b8", fontSize: 11 }}>
          <span>0ms</span>
          <span>{Math.round(series.max)}ms</span>
        </div>
      </div>

      {err && <div style={{ marginTop: 10, color: "#f87171", fontSize: 12 }}>{err}</div>}
    </div>
  );
}
