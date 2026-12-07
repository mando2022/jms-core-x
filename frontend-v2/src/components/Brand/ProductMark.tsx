import { useId } from "react";

type Props = {
  compact?: boolean;
  showCompany?: boolean;
  className?: string;
};

/** The single Core-X mark used by the authenticated shell and entry screen. */
export function ProductMark({ compact = false, showCompany = true, className = "" }: Props) {
  const rawId = useId();
  const id = rawId.replace(/[^a-zA-Z0-9_-]/g, "");
  return (
    <div className={["corexProductMark", compact ? "corexProductMark--compact" : "", className].filter(Boolean).join(" ")}>
      <span className="corexProductMarkIcon" aria-hidden="true">
        <svg viewBox="0 0 64 64" focusable="false">
          <defs>
            <linearGradient id={`${id}-gradient`} x1="8" y1="8" x2="56" y2="56">
              <stop offset="0" stopColor="#8ab4ff" />
              <stop offset="0.55" stopColor="#22d3ee" />
              <stop offset="1" stopColor="#8b5cf6" />
            </linearGradient>
          </defs>
          <circle cx="32" cy="32" r="25" fill="none" stroke={`url(#${id}-gradient)`} strokeWidth="2.5" />
          <circle cx="32" cy="32" r="19" fill="none" stroke="rgba(226,232,240,.42)" strokeWidth="1.5" strokeDasharray="2 5" />
          <path d="M21 21 43 43M43 21 21 43" stroke="rgba(248,250,252,.96)" strokeWidth="5" strokeLinecap="round" />
          <circle cx="32" cy="32" r="4" fill={`url(#${id}-gradient)`} />
        </svg>
      </span>
      <span className="corexProductMarkText">
        {showCompany && <span className="corexProductMarkCompany">JMS</span>}
        <span className="corexProductMarkName">Core-<b>X</b></span>
        {!compact && <span className="corexProductMarkTagline">NETWORK INTELLIGENCE</span>}
      </span>
    </div>
  );
}
