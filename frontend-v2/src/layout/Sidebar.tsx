import { useEffect, useMemo, useState } from "react";
import { NavLink, useLocation } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { canAdmin, useAppRole } from "../auth/navigation";
import { ProductMark } from "../components/Brand/ProductMark";
import { Button } from "../components/ui";


const notificationsEnabled = (() => {
	const v = (import.meta as any).env?.VITE_NOTIFICATIONS_ENABLED;
	if (v == null || v === "") return true; // stable foundation: enabled by default
	return !(v === "0" || v === "false" || v === "off" || v === "no");
})();

const auditEnabled = (() => {
	const v = (import.meta as any).env?.VITE_AUDIT_ENABLED;
	if (v == null || v === "") return true; // stable: enabled by default
	return !(v === "0" || v === "false" || v === "off" || v === "no");
})();

function navItemClass(isActive: boolean, extra?: string) {
  return ["corexNavItem", isActive ? "isActive" : "", extra || ""].filter(Boolean).join(" ");
}


export function Sidebar({ mobileOpen, onRequestClose }: { mobileOpen?: boolean; onRequestClose?: () => void }) {
  const { t } = useTranslation();

const role = useAppRole();
const isAdmin = canAdmin(role);
  const location = useLocation();

  const pinnedSection = useMemo<null | "settings" | "alerts" | "system">(() => {
    const p = location.pathname || "";
    // System routes can live under /settings (Notifications/Audit) or standalone.
    if (p === "/ping/debug" || p.startsWith("/ping/debug/")) return "system";
    if (p === "/about" || p.startsWith("/about/")) return "system";
    if (p === "/license" || p.startsWith("/license/")) return "system";
    if (p === "/system/restore" || p.startsWith("/system/restore/")) return "system";
    if (p === "/settings/notifications" || p.startsWith("/settings/notifications/")) return "system";
    if (p === "/settings/audit" || p.startsWith("/settings/audit/")) return "system";

    if (p.startsWith("/settings")) return "settings";
    if (p.startsWith("/alerts") || p.startsWith("/incidents")) return "alerts";
    return null;
  }, [location.pathname]);

  const [openSection, setOpenSection] = useState<null | "settings" | "alerts" | "system">(null);

  useEffect(() => {
    // When navigating, keep the relevant section open; otherwise collapse.
    setOpenSection(pinnedSection);
  }, [pinnedSection]);

  return (
    <aside className={"corexSidebar" + (mobileOpen ? " isMobileOpen" : "")} aria-label="Primary navigation">
      <div className="corexSidebarBrand" aria-label="Core-X brand">
        <Button className="corexSidebarClose" variant="ghost" size="sm" onClick={() => onRequestClose?.()} aria-label={t("ui.close_navigation")} title={t("ui.close")}>×</Button>
        <ProductMark />
      </div>

      <NavLink to="/dashboard" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.dashboard")}
      </NavLink>
      <NavLink to="/trusted" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.trusted")}
      </NavLink>

      <NavLink to="/reboot-operations" className={({ isActive }) => navItemClass(isActive, "isSub")}>
        Reboot Operations
      </NavLink>

      <NavLink to="/technical-support" className={({ isActive }) => navItemClass(isActive)}>
        Technical Support
      </NavLink>

      <NavLink to="/detected" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.detected")}
      </NavLink>

      <NavLink to="/discovery" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.discovery")}
      </NavLink>

      <NavLink to="/topology" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.topology")}
      </NavLink>

      <NavLink to="/traffic" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.traffic")}
      </NavLink>

      {/* Alerts (hover to open; pinned when inside Alerts/Incidents routes) */}
      <div
          className={"corexSidebarSection" +
          (openSection === "alerts" ? " isOpen" : "") +
          (pinnedSection === "alerts" ? " isPinned" : "")
        }
        onMouseEnter={() => setOpenSection("alerts")}
        onMouseLeave={() => setOpenSection(pinnedSection)}
      >
        <NavLink to="/alerts" className={({ isActive }) => navItemClass(isActive, "isSection")}>
          {t("nav.alerts")}
        </NavLink>

        <div className={"corexSidebarSubmenu" + (openSection === "alerts" ? " isOpen" : "")}
          aria-hidden={openSection !== "alerts"}
        >
          <NavLink to="/alerts" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.readiness")}
          </NavLink>
          <NavLink to="/incidents" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.incidents")}
          </NavLink>
          {isAdmin && (

          <NavLink to="/alerts/wizard" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.alert_setup")}
          </NavLink>

          )}
        </div>
      </div>

      {/* Settings (hover to open; pinned when inside /settings routes) */}
      <div
          className={"corexSidebarSection" +
          (openSection === "settings" ? " isOpen" : "") +
          (pinnedSection === "settings" ? " isPinned" : "")
        }
        onMouseEnter={() => setOpenSection("settings")}
        onMouseLeave={() => setOpenSection(pinnedSection)}
      >
        <div className="corexSidebarLabel">{t("nav.settings")}</div>

        <div className={"corexSidebarSubmenu" + (openSection === "settings" ? " isOpen" : "")}
          aria-hidden={openSection !== "settings"}
        >
          {isAdmin && (

          <NavLink to="/settings/ping" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.ping")}
          </NavLink>

          )}
          {isAdmin && (

          <NavLink to="/settings/groups" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.groups")}
          </NavLink>

          )}
          {isAdmin && (

          <NavLink to="/settings/automation" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.automation")}
          </NavLink>

          )}
        </div>
      </div>


      {/* System (hover to open; pinned when inside System routes) */}
      <div
        className={"corexSidebarSection" +
          (openSection === "system" ? " isOpen" : "") +
          (pinnedSection === "system" ? " isPinned" : "")
        }
        onMouseEnter={() => setOpenSection("system")}
        onMouseLeave={() => setOpenSection(pinnedSection)}
      >
        <div className="corexSidebarLabel">{t("nav.system")}</div>

        <div
          className={"corexSidebarSubmenu" + (openSection === "system" ? " isOpen" : "")}
          aria-hidden={openSection !== "system"}
        >
          {isAdmin && (
          <NavLink to="/settings/users" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.users")}
          </NavLink>
          )}

          <NavLink to="/settings/password" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.password")}
          </NavLink>

          {isAdmin && (
          <NavLink to="/system/restore" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.backup_restore")}
          </NavLink>
          )}

            {isAdmin && auditEnabled && (
            <NavLink to="/settings/audit" className={({ isActive }) => navItemClass(isActive, "isSub")}>
              {t("nav.audit")}
            </NavLink>
            )}

            {isAdmin && notificationsEnabled && (
            <NavLink to="/settings/notifications" className={({ isActive }) => navItemClass(isActive, "isSub")}>
              {t("nav.notifications")}
            </NavLink>
            )}

          <NavLink to="/license" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("product.license")}
          </NavLink>

          <NavLink to="/ping/debug" className={({ isActive }) => navItemClass(isActive, "isSub")}>
            {t("nav.network_diagnostics")}
          </NavLink>

        </div>
      </div>

      {/* About */}
      <NavLink to="/about" className={({ isActive }) => navItemClass(isActive)}>
        {t("nav.about")}
      </NavLink>
    </aside>
  );
}
