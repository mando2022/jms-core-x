import type { UiGroup } from "../models/UiGroup";

type Props = {
  groups?: UiGroup[];
};

const PRIORITY_ORDER: Record<string, number> = {
  HIGH: 1,
  NORMAL: 2,
  LOW: 3,
};

function sortByPriority(a: UiGroup, b: UiGroup): number {
  const pa = PRIORITY_ORDER[a.priority ?? "NORMAL"] ?? 2;
  const pb = PRIORITY_ORDER[b.priority ?? "NORMAL"] ?? 2;
  return pa - pb;
}

export function GroupBadgeList({ groups }: Props) {
  if (!groups || groups.length === 0) {
    return null;
  }

  const sorted = [...groups].sort(sortByPriority);

  return (
    <div style={{ display: "flex", gap: "6px", flexWrap: "wrap" }}>
      {sorted.map((g, idx) => (
        <span
          // Use a stable-but-unique key even if the same group appears twice in the list.
          key={`${g.id}:${idx}`}
          title={g.description || g.name}
          style={{
            padding: "2px 8px",
            borderRadius: "12px",
            fontSize: "12px",
            backgroundColor: g.color || "#e5e7eb",
            color: "#000",
            whiteSpace: "nowrap",
          }}
        >
          {g.name}
        </span>
      ))}
    </div>
  );
}
