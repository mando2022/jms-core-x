import { createContext, useContext } from "react";

export type ToastTone = "info" | "success" | "warning" | "error";

export type ToastInput = {
  tone?: ToastTone;
  title?: string;
  message: string;
  durationMs?: number;
};

export type ToastApi = {
  push: (input: ToastInput) => number;
  info: (message: string, title?: string) => number;
  success: (message: string, title?: string) => number;
  warning: (message: string, title?: string) => number;
  error: (message: string, title?: string) => number;
  dismiss: (id: number) => void;
  clear: () => void;
};

export const ToastContext = createContext<ToastApi | null>(null);

export function useToast() {
  const value = useContext(ToastContext);
  if (!value) throw new Error("useToast must be used inside ToastProvider");
  return value;
}
