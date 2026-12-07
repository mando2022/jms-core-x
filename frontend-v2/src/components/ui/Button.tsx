import type { ButtonHTMLAttributes, ReactNode } from "react";

export type ButtonVariant = "primary" | "secondary" | "danger" | "ghost";
export type ButtonSize = "sm" | "md";

type Props = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: ButtonVariant;
  size?: ButtonSize;
  loading?: boolean;
  leadingIcon?: ReactNode;
  trailingIcon?: ReactNode;
};

export function Button({
  variant = "secondary",
  size = "md",
  loading = false,
  leadingIcon,
  trailingIcon,
  className = "",
  disabled,
  type = "button",
  children,
  ...props
}: Props) {
  const classes = [
    "cxUiButton",
    `cxUiButton--${variant}`,
    `cxUiButton--${size}`,
    className,
  ].filter(Boolean).join(" ");

  return (
    <button
      {...props}
      type={type}
      className={classes}
      disabled={disabled || loading}
      aria-busy={loading || undefined}
    >
      {loading ? <span className="cxUiButtonSpinner" aria-hidden="true" /> : leadingIcon}
      <span className="cxUiButtonLabel">{children}</span>
      {!loading && trailingIcon}
    </button>
  );
}
