import type { DashboardTechNode } from "../api/dashboard_technology.z4";

export function resolveNetworkIcon(n: DashboardTechNode): string {
  const text = [n.name, n.dtype, n.firmware, n.role_name, n.role_id, n.icon].join(" ").toLowerCase();
  if (text.includes("708h") || text.includes("708ti") || /\b708\b/.test(text)) return "corex:708h";
  if (text.includes("412h")) return "corex:mikrotik-412h";
  if (text.includes("337h")) return "corex:mikrotik-337h";
  if (text.includes("litebeam") || text.includes("lbe-")) return "corex:ubnt-litebeam";
  if (text.includes("loco5ac") || text.includes("loco 5ac") || text.includes("nanostation loco")) return "corex:ubnt-loco5ac";
  if (text.includes("nanobeam") || text.includes("nbe-m5") || text.includes("nbe m5")) return "corex:ubnt-nbe-m5";
  if (text.includes("nanostation") || text.includes("nano m5") || text.includes("ns-m5")) return "corex:ubnt-nano-m5";
  const base = String(n.icon || "unknown").toLowerCase();
  if (base === "server") return "corex:server";
  if (base === "switch") return "corex:switch";
  if (base === "router") return "corex:router";
  if (text.includes("server")) return "corex:server";
  if (text.includes("switch")) return "corex:switch";
  if (text.includes("mikrotik") || text.includes("routeros") || text.includes("router")) return "corex:router";
  return base || "unknown";
}
