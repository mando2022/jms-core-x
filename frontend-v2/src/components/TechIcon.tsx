import type { CSSProperties } from "react";

// Corex icon library (PNG). Vite resolves these imports to URLs.
import corexRouterPng from "../assets/corex-icons/router.png";
import corexServerPng from "../assets/corex-icons/server.png";
import corexSwitchPng from "../assets/corex-icons/switch.png";
import corexUbntLitebeamPng from "../assets/corex-icons/ubnt_litebeam.png";
import corexUbntLoco5acPng from "../assets/corex-icons/ubnt_loco5ac.png";
import corexUbntNanoM5Png from "../assets/corex-icons/ubnt_nano_m5.png";
import corexUbntNbeM5Png from "../assets/corex-icons/ubnt_nbe_m5.png";
import corexMikrotik412hPng from "../assets/corex-icons/mikrotik_412h.png";
import corexMikrotik337hPng from "../assets/corex-icons/mikrotik_337h.png";
import corex708hPng from "../assets/corex-icons/708h.png";

export function TechIcon({
  kind,
  size = 26,
  color = "#e5e7eb",
  style,
}: {
  kind: string;
  size?: number;
  color?: string;
  style?: CSSProperties;
}) {
  const k = (kind || "").toLowerCase();
  const common = {
    width: size,
    height: size,
    display: "inline-block",
    verticalAlign: "middle" as const,
    ...style,
  };

  // For bitmap icons (PNG/data URL), we render them inside a fixed-size wrapper
  // so they visually match the inline SVG icons.
  function renderImg(src: string, alt: string) {
    return (
      <span
        style={{
          width: size,
          height: size,
          display: "inline-flex",
          alignItems: "center",
          justifyContent: "center",
          verticalAlign: "middle",
          ...style,
        }}
      >
        <img
          src={src}
          alt={alt}
          style={{
            width: "100%",
            height: "100%",
            objectFit: "contain",
            // Fill the available icon box. Any internal padding should be fixed at the asset level.
          }}
        />
      </span>
    );
  }

  // Allow custom icons stored as data URLs (uploaded by the user).
  // When kind is a data: URL, render it as an <img>.
  if ((kind || "").startsWith("data:")) {
    return renderImg(kind, "device");
  }

  // Built-in Corex PNG icons.
  // These are referenced via kind keys like: corex:router, corex:server, corex:switch, corex:ubnt-litebeam, ...
  if (k.startsWith("corex:")) {
    const key = k.slice("corex:".length);
    const srcByKey: Record<string, string> = {
      "router": corexRouterPng,
      "server": corexServerPng,
      "switch": corexSwitchPng,
      "ubnt-litebeam": corexUbntLitebeamPng,
      "ubnt-loco5ac": corexUbntLoco5acPng,
      "ubnt-nano-m5": corexUbntNanoM5Png,
      "ubnt-nbe-m5": corexUbntNbeM5Png,
      "mikrotik-412h": corexMikrotik412hPng,
      "mikrotik-337h": corexMikrotik337hPng,
      "708h": corex708hPng,
    };
    const src = srcByKey[key];
    if (src) {
      return renderImg(src, key);
    }
  }

  // Icons are intentionally simple inline SVGs (no external deps).
  if (k === "server") {
    return (
      <svg viewBox="0 0 24 24" style={common} aria-label="server">
        <rect x="4" y="4" width="16" height="6" rx="1.5" fill="none" stroke={color} strokeWidth="2" />
        <circle cx="7" cy="7" r="1" fill={color} />
        <circle cx="10" cy="7" r="1" fill={color} />
        <rect x="4" y="14" width="16" height="6" rx="1.5" fill="none" stroke={color} strokeWidth="2" />
        <circle cx="7" cy="17" r="1" fill={color} />
        <circle cx="10" cy="17" r="1" fill={color} />
      </svg>
    );
  }
  if (k === "switch") {
    return (
      <svg viewBox="0 0 24 24" style={common} aria-label="switch">
        <rect x="4" y="7" width="16" height="10" rx="2" fill="none" stroke={color} strokeWidth="2" />
        <rect x="7" y="10" width="2" height="2" fill={color} />
        <rect x="11" y="10" width="2" height="2" fill={color} />
        <rect x="15" y="10" width="2" height="2" fill={color} />
        <path d="M6 17h12" stroke={color} strokeWidth="2" strokeLinecap="round" />
      </svg>
    );
  }
  if (k === "ap") {
    return (
      <svg viewBox="0 0 24 24" style={common} aria-label="access point">
        <path d="M12 18a2 2 0 0 0 2-2" stroke={color} strokeWidth="2" strokeLinecap="round" fill="none" />
        <path d="M12 18a2 2 0 0 1-2-2" stroke={color} strokeWidth="2" strokeLinecap="round" fill="none" />
        <circle cx="12" cy="16" r="1" fill={color} />
        <path d="M8.5 14.5a5 5 0 0 1 7 0" stroke={color} strokeWidth="2" strokeLinecap="round" fill="none" />
        <path d="M6 12a8 8 0 0 1 12 0" stroke={color} strokeWidth="2" strokeLinecap="round" fill="none" />
      </svg>
    );
  }
  if (k === "nanobeam") {
    return (
      <svg viewBox="0 0 24 24" style={common} aria-label="nanobeam">
        <rect x="8" y="4" width="8" height="12" rx="2" fill="none" stroke={color} strokeWidth="2" />
        <circle cx="12" cy="10" r="2" fill="none" stroke={color} strokeWidth="2" />
        <path d="M10 18h4" stroke={color} strokeWidth="2" strokeLinecap="round" />
      </svg>
    );
  }
  if (k === "nanostation" || k === "station") {
    return (
      <svg viewBox="0 0 24 24" style={common} aria-label="station">
        <rect x="7" y="4" width="10" height="14" rx="3" fill="none" stroke={color} strokeWidth="2" />
        <circle cx="12" cy="9" r="2" fill={color} />
        <path d="M9 20h6" stroke={color} strokeWidth="2" strokeLinecap="round" />
      </svg>
    );
  }
  if (k === "router") {
    return (
      <svg viewBox="0 0 24 24" style={common} aria-label="router">
        <rect x="5" y="12" width="14" height="7" rx="2" fill="none" stroke={color} strokeWidth="2" />
        <path d="M9 12V9" stroke={color} strokeWidth="2" strokeLinecap="round" />
        <path d="M15 12V9" stroke={color} strokeWidth="2" strokeLinecap="round" />
        <circle cx="9" cy="16" r="1" fill={color} />
        <circle cx="12" cy="16" r="1" fill={color} />
        <circle cx="15" cy="16" r="1" fill={color} />
      </svg>
    );
  }

  return (
    <svg viewBox="0 0 24 24" style={common} aria-label="device">
      <circle cx="12" cy="12" r="8" fill="none" stroke={color} strokeWidth="2" />
      <path d="M8 12h8" stroke={color} strokeWidth="2" strokeLinecap="round" />
      <path d="M12 8v8" stroke={color} strokeWidth="2" strokeLinecap="round" />
    </svg>
  );
}
