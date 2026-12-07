import { useEffect, useState } from "react";

export type AppRole = "admin" | "operator" | "viewer" | "";
export const ROUTES = {
	dashboard: "/dashboard", trusted: "/trusted", detected: "/detected", discovery: "/discovery",
	rebootOperations: "/reboot-operations", support: "/technical-support", topology: "/topology", incidents: "/incidents", notifications: "/settings/notifications",
	automation: "/settings/automation", audit: "/settings/audit", about: "/about", license: "/license",
} as const;

const adminRoutes = new Set([
	"/settings/groups", "/settings/ping", "/settings/automation", "/settings/notifications",
	"/settings/audit", "/settings/users", "/alerts/wizard", "/alerts/policies", "/system/restore",
]);

export function normalizeRole(raw: unknown): AppRole {
	const role = String(raw || "").toLowerCase();
	return role === "admin" || role === "operator" || role === "viewer" ? role : "";
}

export function canAccessRoute(role: AppRole, path: string): boolean {
	if (!role) return false;
	return !adminRoutes.has(path.split("?")[0]) || role === "admin";
}

export function canOperate(role: AppRole): boolean { return role === "admin" || role === "operator"; }
export function canAdmin(role: AppRole): boolean { return role === "admin"; }

export function useAppRole(): AppRole {
	const [role, setRole] = useState<AppRole>("");
	useEffect(() => {
		let active = true;
		void fetch("/api/auth/me").then(r => r.json()).then(m => {
			if (active) setRole(m?.authenticated ? normalizeRole(m.role) : "");
		}).catch(() => { if (active) setRole(""); });
		return () => { active = false; };
	}, []);
	return role;
}
