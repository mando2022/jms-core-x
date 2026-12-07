import React, { useEffect, useMemo, useRef } from "react";

type FancyTitle3DProps = {
  children: React.ReactNode;
  subtitle?: React.ReactNode;
  sizePx?: number;
};

function safeMatchMedia(query: string): boolean {
  try {
    return !!(window.matchMedia && window.matchMedia(query).matches);
  } catch {
    return false;
  }
}

export default function FancyTitle3D({ children, subtitle, sizePx = 28 }: FancyTitle3DProps) {
  const elRef = useRef<HTMLDivElement | null>(null);
  const reduce = useMemo(() => safeMatchMedia("(prefers-reduced-motion: reduce)"), []);
  const finePointer = useMemo(() => safeMatchMedia("(pointer: fine)"), []);

  useEffect(() => {
    const el = elRef.current;
    if (!el) return;
    if (reduce || !finePointer) return;

    const onMove = (e: PointerEvent) => {
      const r = el.getBoundingClientRect();
      const cx = r.left + r.width / 2;
      const cy = r.top + r.height / 2;
      const dx = (e.clientX - cx) / Math.max(1, r.width / 2);
      const dy = (e.clientY - cy) / Math.max(1, r.height / 2);
      const clx = Math.max(-1, Math.min(1, dx));
      const cly = Math.max(-1, Math.min(1, dy));
      el.style.setProperty("--corex-tilt-x", `${(-cly * 7).toFixed(2)}deg`);
      el.style.setProperty("--corex-tilt-y", `${(clx * 10).toFixed(2)}deg`);
      el.style.setProperty("--corex-shine-x", `${((clx + 1) * 50).toFixed(2)}%`);
      el.style.setProperty("--corex-shine-y", `${((cly + 1) * 50).toFixed(2)}%`);
    };

    const onLeave = () => {
      el.style.setProperty("--corex-tilt-x", "0deg");
      el.style.setProperty("--corex-tilt-y", "0deg");
      el.style.setProperty("--corex-shine-x", "50%");
      el.style.setProperty("--corex-shine-y", "50%");
    };

    el.addEventListener("pointermove", onMove);
    el.addEventListener("pointerleave", onLeave);
    return () => {
      el.removeEventListener("pointermove", onMove);
      el.removeEventListener("pointerleave", onLeave);
    };
  }, [reduce, finePointer]);

  return (
    <div className="corexTitle3dWrap">
      <div ref={elRef} className="corexTitle3d" style={{ fontSize: sizePx }}>
        {children}
      </div>
      {subtitle ? <div className="corexTitleSubtitle">{subtitle}</div> : null}
    </div>
  );
}
