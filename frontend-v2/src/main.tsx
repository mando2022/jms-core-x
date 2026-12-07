import React from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import App from "./App";
import { ToastProvider } from "./components/ui";
import "./index.css";
import "./components/ui/ui.css";
import "./i18n";

function installDashTitle3DParallax() {
  // Make the Dashboard-style 3D title reusable across pages.
  // Applies to any element with class "dashTitle3d".
  try {
    if (window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    if (window.matchMedia && !window.matchMedia("(pointer: fine)").matches) return;
  } catch {
    // If matchMedia fails, we still try to apply it safely.
  }

  let active: HTMLElement | null = null;
  const reset = (el: HTMLElement) => {
    el.style.setProperty("--corex-tilt-x", "0deg");
    el.style.setProperty("--corex-tilt-y", "0deg");
    el.style.setProperty("--corex-shine-x", "50%");
  };

  const onMove = (e: PointerEvent) => {
    const target = (e.target as HTMLElement | null)?.closest?.(".dashTitle3d") as HTMLElement | null;
    if (!target) {
      if (active) {
        reset(active);
        active = null;
      }
      return;
    }
    active = target;
    const r = target.getBoundingClientRect();
    const cx = r.left + r.width / 2;
    const cy = r.top + r.height / 2;
    const dx = r.width ? (e.clientX - cx) / (r.width / 2) : 0;
    const dy = r.height ? (e.clientY - cy) / (r.height / 2) : 0;
    const nx = Math.max(-1, Math.min(1, dx));
    const ny = Math.max(-1, Math.min(1, dy));
    // Tilt is subtle (3D feel) and shine follows the cursor.
    target.style.setProperty("--corex-tilt-y", `${(nx * 10).toFixed(2)}deg`);
    target.style.setProperty("--corex-tilt-x", `${(-ny * 6).toFixed(2)}deg`);
    target.style.setProperty("--corex-shine-x", `${(50 + nx * 22).toFixed(2)}%`);
  };

  window.addEventListener("pointermove", onMove, { passive: true });
  window.addEventListener("blur", () => {
    if (active) {
      reset(active);
      active = null;
    }
  });
}

installDashTitle3DParallax();

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <ToastProvider>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </ToastProvider>
  </React.StrictMode>
);
