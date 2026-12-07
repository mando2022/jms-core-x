import { useId } from "react";
import type { InputHTMLAttributes, ReactNode } from "react";

type Props = InputHTMLAttributes<HTMLInputElement> & {
  label?: ReactNode;
  hint?: ReactNode;
  error?: ReactNode;
  containerClassName?: string;
};

export function Input({
  id,
  label,
  hint,
  error,
  containerClassName = "",
  className = "",
  "aria-describedby": ariaDescribedBy,
  ...props
}: Props) {
  const generatedId = useId();
  const inputId = id || generatedId;
  const hintId = `${inputId}-hint`;
  const errorId = `${inputId}-error`;
  const describedBy = [ariaDescribedBy, hint ? hintId : "", error ? errorId : ""].filter(Boolean).join(" ") || undefined;

  return (
    <div className={["cxUiField", containerClassName].filter(Boolean).join(" ")}>
      {label && <label className="cxUiFieldLabel" htmlFor={inputId}>{label}</label>}
      <input
        {...props}
        id={inputId}
        className={["cxUiInput", error ? "cxUiInput--error" : "", className].filter(Boolean).join(" ")}
        aria-invalid={error ? true : props["aria-invalid"]}
        aria-describedby={describedBy}
      />
      {hint && !error && <span id={hintId} className="cxUiFieldHint">{hint}</span>}
      {error && <span id={errorId} className="cxUiFieldError" role="alert">{error}</span>}
    </div>
  );
}
