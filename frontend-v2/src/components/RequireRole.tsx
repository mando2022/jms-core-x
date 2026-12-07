import { useEffect, useState, type ReactNode } from "react";
import { Link, Navigate } from "react-router-dom";
import { normalizeRole } from "../auth/navigation";
import { useTranslation } from "react-i18next";

type MeResponse = {
  ok: boolean;
  authenticated?: boolean;
  role?: string;
};

export function RequireRole({ roles, children }: { roles: string[]; children: ReactNode }) {
	const { t } = useTranslation();
	const allowedRoles = roles.join("|").toLowerCase();
	const [state, setState] = useState<"loading" | "ok" | "forbidden" | "unauthenticated">("loading");

  useEffect(() => {
    fetch("/api/auth/me")
      .then((r) => r.json())
      .then((m: MeResponse) => {
		const role = normalizeRole(m?.role);
		const allowed = allowedRoles.split("|").includes(role);
		setState(!m?.authenticated ? "unauthenticated" : allowed ? "ok" : "forbidden");
      })
		.catch(() => setState("unauthenticated"));
	}, [allowedRoles]);

  if (state === "loading") return null;
	if (state === "unauthenticated") return <Navigate to="/login" replace />;
	if (state === "forbidden") return <div role="alert" className="cxSectionCard" style={{ margin: 24 }}>
		<h1>{t("d1.accessDenied")}</h1><p>{t("d1.accessDeniedHint")}</p><Link to="/dashboard">{t("d1.backDashboard")}</Link>
	</div>;
  return children;
}
