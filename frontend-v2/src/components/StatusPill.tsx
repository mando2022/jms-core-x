import type { ReactNode } from "react";

export type StatusTone = "ok" | "online" | "warning" | "offline" | "error" | "unknown" | "stale" | "info" | "muted";

export function StatusPill({
  tone,
  children,
  title,
  compact = false,
}: {
  tone: StatusTone;
  children: ReactNode;
  title?: string;
  compact?: boolean;
}) {
  return (
    <span
      className={`cxStatusPill cxStatusPill--${tone}${compact ? " cxStatusPill--compact" : ""}`}
      title={title}
    >
      <span className="cxStatusPillDot" aria-hidden="true" />
      <span>{children}</span>
    </span>
  );
}
