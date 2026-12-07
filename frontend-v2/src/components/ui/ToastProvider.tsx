import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { ToastContext } from "./toastContext";
import type { ToastApi, ToastInput, ToastTone } from "./toastContext";

type ToastRecord = Required<Pick<ToastInput, "message" | "tone" | "durationMs">> & {
  id: number;
  title?: string;
};

function ToastItem({ item, onDismiss }: { item: ToastRecord; onDismiss: (id: number) => void }) {
  useEffect(() => {
    if (item.durationMs <= 0) return;
    const timer = window.setTimeout(() => onDismiss(item.id), item.durationMs);
    return () => window.clearTimeout(timer);
  }, [item.durationMs, item.id, onDismiss]);

  return (
    <div
      className={`cxUiToast cxUiToast--${item.tone}`}
      role={item.tone === "error" ? "alert" : "status"}
      aria-live={item.tone === "error" ? "assertive" : "polite"}
    >
      <div className="cxUiToastMark" aria-hidden="true" />
      <div className="cxUiToastContent">
        {item.title && <strong className="cxUiToastTitle">{item.title}</strong>}
        <span className="cxUiToastMessage">{item.message}</span>
      </div>
      <button type="button" className="cxUiToastClose" onClick={() => onDismiss(item.id)} aria-label="Dismiss notification">×</button>
    </div>
  );
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastRecord[]>([]);
  const nextId = useRef(1);

  const dismiss = useCallback((id: number) => {
    setItems((current) => current.filter((item) => item.id !== id));
  }, []);

  const clear = useCallback(() => setItems([]), []);

  const push = useCallback((input: ToastInput) => {
    const id = nextId.current++;
    const record: ToastRecord = {
      id,
      tone: input.tone ?? "info",
      title: input.title,
      message: input.message,
      durationMs: input.durationMs ?? 4500,
    };
    setItems((current) => [...current.slice(-3), record]);
    return id;
  }, []);

  const api = useMemo<ToastApi>(() => ({
    push,
    info: (message, title) => push({ tone: "info", message, title }),
    success: (message, title) => push({ tone: "success", message, title }),
    warning: (message, title) => push({ tone: "warning", message, title, durationMs: 6500 }),
    error: (message, title) => push({ tone: "error", message, title, durationMs: 7000 }),
    dismiss,
    clear,
  }), [clear, dismiss, push]);

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div className="cxUiToastViewport" aria-label="Notifications">
        {items.map((item) => <ToastItem key={item.id} item={item} onDismiss={dismiss} />)}
      </div>
    </ToastContext.Provider>
  );
}

export type { ToastTone };
