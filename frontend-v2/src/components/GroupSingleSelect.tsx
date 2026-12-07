import type { Group } from "../api/groups.z4";

type Props = {
  groups: Group[];
  value: string[];          // shared selected group ids
  onChange: (id: string) => void;
  placeholder?: string;
  allowEmpty?: boolean;
};

export function GroupSingleSelect({
  groups,
  value,
  onChange,
  placeholder = "Select group",
  allowEmpty = false,
}: Props) {
  const selectedId = groups.find((g) => value.includes(g.id))?.id ?? "";

  return (
    <select
      value={selectedId}
      onChange={(e) => {
        const id = e.target.value;
        if (!id && !allowEmpty) return;
        onChange(id);
      }}
      style={{ width: "100%" }}
    >
      <option value="" disabled={!allowEmpty}>
        {placeholder}
      </option>
      {groups.map((g) => (
        <option key={g.id} value={g.id}>
          {g.name}
        </option>
      ))}
    </select>
  );
}
