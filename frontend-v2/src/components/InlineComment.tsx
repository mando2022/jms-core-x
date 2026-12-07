import { useState } from "react";
import { Button } from "./ui";

type Props = {
  value?: string;
  onSave: (comment: string) => Promise<void>;
};

export function InlineComment({ value, onSave }: Props) {
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState(value || "");
  const [busy, setBusy] = useState(false);

  if (!editing) {
    const hasValue = !!(value && String(value).trim());
    const display = hasValue ? String(value) : "Add note";
    return (
      <span
        className={hasValue ? "inlineCommentView" : "inlineCommentView inlineCommentPlaceholder"}
        title={hasValue ? display : "Click to add a note"}
        onClick={() => setEditing(true)}
      >
        {display}
      </span>
    );
  }

  async function save() {
    setBusy(true);
    await onSave(text);
    setBusy(false);
    setEditing(false);
  }

  return (
    <span>
      <input
        value={text}
        onChange={e => setText(e.target.value)}
        className="inlineCommentInput"
      />
      <Button className="inlineCommentBtn" variant="ghost" size="sm" disabled={busy} onClick={save} aria-label="Save note">✓</Button>
      <Button className="inlineCommentBtn" variant="ghost" size="sm" disabled={busy} onClick={() => setEditing(false)} aria-label="Cancel note">✕</Button>
    </span>
  );
}
