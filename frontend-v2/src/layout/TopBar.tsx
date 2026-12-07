import { useEffect, useMemo, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { setAppLanguage } from "../i18n";

import { fetchNotificationUnreadCount } from "../api/notifications.z4";
import { getLicenseStatus, type LicenseStatus } from "../api/license";
import { canAdmin, useAppRole } from "../auth/navigation";
import { ProductMark } from "../components/Brand/ProductMark";
import { Badge, Button } from "../components/ui";

const notificationsEnabled = () => {
	const v = (import.meta as any).env?.VITE_NOTIFICATIONS_ENABLED;
	if (v == null || v === "") return true; // stable foundation: enabled by default
	return !(v === "0" || v === "false" || v === "off" || v === "no");
};

export default function TopBar({ onToggleSidebar }: { onToggleSidebar?: () => void }) {
	const { t, i18n } = useTranslation();
	const enabled = useMemo(() => notificationsEnabled(), []);
	const [unread, setUnread] = useState<number>(0);
	const [license, setLicense] = useState<LicenseStatus | null>(null);
	const loc = useLocation();
	const role = useAppRole();

	async function refresh() {
		if (!enabled) return;
		try {
			const c = await fetchNotificationUnreadCount();
			setUnread(c);
		} catch {
			// best-effort: ignore errors (e.g. notifications disabled on backend)
		}
	}

	useEffect(() => {
		if (!enabled) return;
		refresh();
		const t = window.setInterval(refresh, 15000);
		return () => window.clearInterval(t);
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [enabled]);

	useEffect(() => {
		let live = true;
		const refreshLicense = async () => {
			try {
				const st = await getLicenseStatus();
				if (live) setLicense(st);
			} catch {
				// The license page exposes detailed diagnostics; top bar is best-effort.
			}
		};
		void refreshLicense();
		const id = window.setInterval(() => void refreshLicense(), 60000);
		return () => { live = false; window.clearInterval(id); };
	}, []);

	// refresh on navigation (keeps badge in sync after reading)
	useEffect(() => {
		refresh();
		// eslint-disable-next-line react-hooks/exhaustive-deps
	}, [loc.pathname]);

	return (
		<div
			style={{
				height: 64,
				display: "flex",
				alignItems: "center",
				justifyContent: "space-between",
				padding: "0 16px",
				borderBottom: "1px solid var(--cx-border)",
				background:
					"linear-gradient(180deg, rgba(7,17,30,0.96) 0%, rgba(8,18,31,0.92) 100%)",
				backdropFilter: "blur(16px)",
				position: "sticky",
				top: 0,
				zIndex: 30,
			}}
		>
			{/* scoped styles (no global refactor) */}
			<style>{`
				@keyframes corexPulse {
					0%, 100% { filter: drop-shadow(0 0 0 rgba(77,163,255,0)); }
					50% { filter: drop-shadow(0 0 10px rgba(77,163,255,0.18)); }
				}
				@keyframes corexSheen {
					0% { background-position: 0% 50%; }
					100% { background-position: 100% 50%; }
				}
				@media (prefers-reduced-motion: reduce) {
					.corex-x { animation: none !important; }
					.corex-brand { transition: none !important; }
				}
			`}</style>

			<div
				className="corex-brand corexTopbarBrand"
				style={{
					display: "flex",
					userSelect: "none",
				}}
				title="Core-X"
			>
				<ProductMark compact />
			</div>
			<div style={{ display: "flex", gap: 12, alignItems: "center" }}>
      {license?.enforcement_enabled && (license.trial || license.warning || !license.can_execute) && (
        <Link to="/license" style={{ textDecoration: "none" }} title={license.reason || t("product.license")}>
          <Badge tone={!license.can_execute ? "critical" : license.warning ? "warning" : "info"} dot>
            {!license.can_execute ? t("product.licenseBadgeLocked") : license.warning ? t("product.licenseBadgeCheck") : t("product.licenseBadgeTrial")}
          </Badge>
        </Link>
      )}

      <Button
        className="corexHamburger"
        size="sm"
        variant="ghost"
        onClick={() => onToggleSidebar?.()}
        aria-label="Open navigation"
        title={t("ui.menu")}
      >
        <span aria-hidden="true">☰</span>
      </Button>

			{enabled && canAdmin(role) && (
					<Link
						to="/settings/notifications"
						aria-label={t("nav.notifications")}
						title={t("nav.notifications")}
						style={{
							color: "#e5e7eb",
							textDecoration: "none",
							display: "flex",
							alignItems: "center",
							position: "relative",
							width: 34,
							height: 34,
							justifyContent: "center",
							borderRadius: 10,
							border: "1px solid var(--cx-border)",
							background: "rgba(15,29,46,0.72)",
							transition: "transform 160ms ease, background 160ms ease",
						}}
						onMouseEnter={(e) => {
							e.currentTarget.style.transform = "translateY(-1px)";
							e.currentTarget.style.background = "rgba(255,255,255,0.06)";
						}}
						onMouseLeave={(e) => {
							e.currentTarget.style.transform = "translateY(0px)";
							e.currentTarget.style.background = "rgba(255,255,255,0.04)";
						}}
					>
						{/* simple bell icon (inline SVG) */}
						<svg
							width="18"
							height="18"
							viewBox="0 0 24 24"
							fill="none"
							xmlns="http://www.w3.org/2000/svg"
							style={{ opacity: 0.95 }}
						>
							<path
								d="M18 8a6 6 0 10-12 0c0 7-3 7-3 7h18s-3 0-3-7"
								stroke="currentColor"
								strokeWidth="2"
								strokeLinecap="round"
								strokeLinejoin="round"
							/>
							<path
								d="M13.73 21a2 2 0 01-3.46 0"
								stroke="currentColor"
								strokeWidth="2"
								strokeLinecap="round"
								strokeLinejoin="round"
							/>
						</svg>

						{unread > 0 && (
							<span
								style={{
									position: "absolute",
									top: -6,
									right: -6,
									minWidth: 20,
									height: 20,
									display: "inline-flex",
									alignItems: "center",
									justifyContent: "center",
									borderRadius: 999,
									background: "#2563eb",
									color: "#fff",
									fontSize: 12,
									padding: "0 6px",
									border: "2px solid #0b1220",
									lineHeight: "20px",
								}}
							>
								{unread > 99 ? "99+" : unread}
							</span>
						)}
					</Link>
				)}
<select
  className="corexLangSelect"
  value={(i18n.language === "en" || i18n.language === "ar" || i18n.language === "ar-egy") ? i18n.language : "ar"}
  onChange={(e) => setAppLanguage(e.target.value as "ar" | "ar-egy" | "en")}
  title={t("ui.language")}
  aria-label={t("ui.language")}
  style={{
    height: 32,
    borderRadius: 10,
    border: "1px solid var(--cx-border)",
    background: "rgba(15,29,46,0.78)",
    color: "inherit",
    padding: "0 10px",
    cursor: "pointer",
    outline: "none",
  }}
>
  <option value="ar">AR</option>
  <option value="ar-egy">AR-EGY</option>
  <option value="en">EN</option>
</select>

<Button
  variant="ghost"
  size="sm"
  onClick={async () => {
    try {
      await fetch("/api/auth/logout", { method: "POST" });
    } finally {
      window.location.href = "/login";
    }
  }}
  style={{
    padding: "6px 10px",
    borderRadius: 12,
    border: "1px solid var(--cx-border)",
    background: "rgba(15,29,46,0.78)",
    color: "inherit",
    cursor: "pointer",
  }}
  title={t("ui.logout")}
>
  {t("ui.logout")}
</Button>
			</div>
		</div>
	);
}
