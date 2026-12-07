import { useMemo } from "react";
import type { UiGroup } from "../models/UiGroup";

type Props = {
  groups: UiGroup[];
  value: string[];              // selected group ids
  onChange: (ids: string[]) => void;
};

export function GroupMultiSelect({ groups, value, onChange }: Props) {
  function readableTextColor(bg: string): string {
    // supports #rgb/#rrggbb only; fallback to dark text if invalid
    const c = String(bg || "").trim();
    const hex = c.startsWith("#") ? c.slice(1) : "";
    const n =
      hex.length === 3
        ? parseInt(hex.split("").map((x) => x + x).join(""), 16)
        : hex.length === 6
          ? parseInt(hex, 16)
          : NaN;
    if (!Number.isFinite(n)) return "#111827";
    const r = (n >> 16) & 255;
    const g = (n >> 8) & 255;
    const b = n & 255;
    // relative luminance (approx)
    const lum = (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
    return lum > 0.62 ? "#111827" : "#ffffff";
  }
  const sorted = useMemo(() => {
    return [...groups].sort((a, b) => {
      const pa = a.priority ?? "NORMAL";
      const pb = b.priority ?? "NORMAL";
      if (pa === pb) return a.name.localeCompare(b.name);
      if (pa === "HIGH") return -1;
      if (pb === "HIGH") return 1;
      if (pa === "LOW") return 1;
      if (pb === "LOW") return -1;
      return 0;
    });
  }, [groups]);

  function toggle(id: string) {
    if (value.includes(id)) {
      onChange(value.filter((x) => x !== id));
    } else {
      onChange([...value, id]);
    }
  }

  return (
    <div className="cxGroupMultiSelect">
      {sorted.length === 0 && <span className="cxGroupMultiEmpty">No groups available</span>}
      {sorted.map((g, idx) => (
        <label
          className="cxGroupMultiOption"
          // Ensure unique keys even if the same group ID is present more than once.
          key={`${g.id}:${idx}`}
        >
          <input
            type="checkbox"
            className="cxGroupMultiCheckbox"
            checked={value.includes(g.id)}
            onChange={() => toggle(g.id)}
          />
          <span
            className="cxGroupMultiLabel"
            style={{
              backgroundColor: g.color || "#374151",
              color: readableTextColor(g.color || "#374151"),
            }}
          >
            {g.name}
          </span>
        </label>
      ))}
    </div>
  );
}
