import { Routes, Route, Navigate } from "react-router-dom";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";

import { LoginPage } from "./pages/LoginPage";
import { UsersManagementPage } from "./pages/UsersManagementPage";
import { ChangePasswordPage } from "./pages/ChangePasswordPage";
import { RequireAuth } from "./components/RequireAuth";
import { RequireRole } from "./components/RequireRole";
import { AppShell } from "./layout/AppShell";

import { DashboardPage } from "./pages/DashboardPage";
import { RebootOperationsPage } from "./pages/RebootOperationsPage";
import { TechnicalSupportPage } from "./pages/TechnicalSupportPage";
import { TrustedPage } from "./pages/TrustedPage";
import { DetectedPage } from "./pages/DetectedPage";
import { DiscoveryPage } from "./pages/DiscoveryPage";
import { GroupsPage } from "./pages/settings/GroupsPage";
import PingSettingsPage from "./pages/settings/PingSettingsPage";
import AutomationIncidentsPage from "./pages/settings/AutomationIncidentsPage";
import NotificationsPage from "./pages/settings/NotificationsPage";
import AuditPage from "./pages/settings/AuditPage";
import PingDebugPage from "./pages/PingDebugPage";
import { AboutPage } from "./pages/AboutPage";
import { ProductLicensePage } from "./pages/ProductLicensePage";
import { SystemBackupRestorePage } from "./pages/SystemBackupRestorePage";
import { TopologyPage } from "./pages/TopologyPage";
import { TrafficMonitoringPage } from "./pages/TrafficMonitoringPage";
import AlertsReadinessPage from "./pages/AlertsReadinessPage";
import AlertsPoliciesPage from "./pages/AlertsPoliciesPage";
import AlertsWizardPage from "./pages/AlertsWizardPage";
import IncidentsPage from "./pages/IncidentsPage";
import { useToast } from "./components/ui";

export default function App() {
    const { i18n } = useTranslation();
    const toast = useToast();

  useEffect(() => {
    const rawLang = i18n.language === "ar-egy" ? "ar-egy" : (i18n.language === "en" || i18n.language === "ar") ? i18n.language : "ar";
    document.documentElement.lang = rawLang;
    document.documentElement.dir = rawLang.startsWith("ar") ? "rtl" : "ltr";
  }, [i18n.language]);

  useEffect(() => {
    const onWarning = (event: Event) => {
      const detail = (event as CustomEvent).detail as { warnings?: Array<{ code?: string; detail?: string }> } | undefined;
      const warnings = Array.isArray(detail?.warnings) ? detail!.warnings! : [];
      const text = warnings
        .map((w) => [w.code, w.detail].filter(Boolean).join(": "))
        .filter(Boolean)
        .join(" · ");
      if (text) toast.warning(text, "Runtime warning");
    };
    window.addEventListener("corex:warning", onWarning);
    return () => window.removeEventListener("corex:warning", onWarning);
  }, [toast]);

return (
    <>
      <Routes>
      <Route path="/login" element={<LoginPage />} />
      <Route element={<RequireAuth><AppShell /></RequireAuth>}>
        <Route path="/" element={<Navigate to="/dashboard" replace />} />
        <Route path="/dashboard" element={<DashboardPage />} />
        <Route path="/trusted" element={<TrustedPage />} />
        <Route path="/reboot-operations" element={<RebootOperationsPage />} />
        <Route path="/technical-support" element={<TechnicalSupportPage />} />
        <Route path="/detected" element={<DetectedPage />} />
        <Route path="/discovery" element={<DiscoveryPage />} />

        <Route path="/settings/groups" element={<RequireRole roles={["admin"]}><GroupsPage /></RequireRole>} />
        <Route path="/settings/ping" element={<RequireRole roles={["admin"]}><PingSettingsPage /></RequireRole>} />
        <Route path="/settings/automation" element={<RequireRole roles={["admin"]}><AutomationIncidentsPage /></RequireRole>} />
		<Route path="/settings/notifications" element={<RequireRole roles={["admin"]}><NotificationsPage /></RequireRole>} />
		<Route path="/settings/audit" element={<RequireRole roles={["admin"]}><AuditPage /></RequireRole>} />
            <Route path="/settings/users" element={<RequireRole roles={["admin"]}><UsersManagementPage /></RequireRole>} />
            <Route path="/settings/password" element={<ChangePasswordPage />} />

        <Route path="/ping/debug" element={<PingDebugPage />} />
        <Route path="/topology" element={<TopologyPage />} />
        <Route path="/traffic" element={<TrafficMonitoringPage />} />
        <Route path="/alerts" element={<AlertsReadinessPage />} />
        <Route path="/incidents" element={<IncidentsPage />} />
        <Route path="/alerts/wizard" element={<RequireRole roles={["admin"]}><AlertsWizardPage /></RequireRole>} />
        <Route path="/alerts/policies" element={<RequireRole roles={["admin"]}><AlertsPoliciesPage /></RequireRole>} />
        <Route path="/about" element={<AboutPage />} />
        <Route path="/license" element={<ProductLicensePage />} />
        <Route path="/system/restore" element={<RequireRole roles={["admin"]}><SystemBackupRestorePage /></RequireRole>} />
      </Route>
      </Routes>
    </>
  );
}
