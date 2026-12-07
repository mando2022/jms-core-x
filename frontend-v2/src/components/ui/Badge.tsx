import type { HTMLAttributes, ReactNode } from "react";

export type BadgeTone = "neutral" | "info" | "success" | "warning" | "danger" | "critical";

type Props = HTMLAttributes<HTMLSpanElement> & {
  tone?: BadgeTone;
  dot?: boolean;
  children: ReactNode;
};

export function Badge({ tone = "neutral", dot = false, className = "", children, ...props }: Props) {
  const classes = ["cxUiBadge", `cxUiBadge--${tone}`, className].filter(Boolean).join(" ");
  return (
    <span {...props} className={classes}>
      {dot && <span className="cxUiBadgeDot" aria-hidden="true" />}
      <span>{children}</span>
    </span>
  );
}
