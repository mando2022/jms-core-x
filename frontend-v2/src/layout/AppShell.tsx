import { useEffect, useState } from "react";
import { Outlet, useLocation } from "react-router-dom";
import { Sidebar } from "./Sidebar";
import TopBar from "./TopBar";
import FooterDock from "./FooterDock";

export function AppShell() {
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const location = useLocation();

  // Close the mobile sidebar when navigation happens
  useEffect(() => {
    if (mobileNavOpen) setMobileNavOpen(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [location.pathname]);

  return (
    <div className="corexShell">
      {mobileNavOpen && (
        <div
          className="corexSidebarOverlay"
          onClick={() => setMobileNavOpen(false)}
          aria-hidden="true"
        />
      )}

      <Sidebar
        mobileOpen={mobileNavOpen}
        onRequestClose={() => setMobileNavOpen(false)}
      />

      <div className="corexMain">
        <TopBar onToggleSidebar={() => setMobileNavOpen((v) => !v)} />
        <main className="corexContent">
          <Outlet />
        </main>
        <FooterDock />
      </div>
    </div>
  );
}
