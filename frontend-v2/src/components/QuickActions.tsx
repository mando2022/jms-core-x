import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";

type MoreItemBase = {
  label: string;
  title?: string;
  disabled?: boolean;
};

export type MoreMenuItem =
  | ({ type?: "item"; onClick: () => void; danger?: boolean } & MoreItemBase)
  | { type: "divider" }
  | ({ type: "submenu"; items: MoreMenuItem[] } & MoreItemBase);

type Props = {
  ip?: string;

  /** Visible buttons (kept minimal): Open + Ping */
  onOpen?: () => void;
  onPing?: () => void;

  /** Optional: if you still need copy buttons anywhere */
  disableCopy?: boolean;
  mac?: string;

  /** Full definition of More menu (ordered by caller). */
  moreItems?: MoreMenuItem[];
};

function isDivider(it: MoreMenuItem): it is { type: "divider" } {
  return (it as any).type === "divider";
}
function isSubmenu(it: MoreMenuItem): it is { type: "submenu"; label: string; items: MoreMenuItem[] } {
  return (it as any).type === "submenu";
}

export function QuickActions({
  ip,
  onOpen,
  onPing,
  disableCopy,
  mac,
  moreItems,
}: Props) {
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const [open, setOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const [menuPos, setMenuPos] = useState<{ top: number; left: number; align: "right" | "left" } | null>(null);

  useEffect(() => {
    const onDoc = (e: MouseEvent) => {
      const el = wrapRef.current;
      if (!el) return;
      if (!open) return;
      const menuEl = menuRef.current;
      const target = e.target as any;
      if (el.contains(target)) return;
      if (menuEl && menuEl.contains(target)) return;
      setOpen(false);
    };
    if (!open) return;
    document.addEventListener("mousedown", onDoc);
    return () => document.removeEventListener("mousedown", onDoc);
  }, [open]);
  useEffect(() => {
    if (!open) return;
    if (!menuPos) return;
    const el = menuRef.current;
    if (!el) return;

    const r = el.getBoundingClientRect();
    const margin = 8;

    let nextTop = menuPos.top;
    let nextLeft = menuPos.left;
    let nextAlign = menuPos.align;

    // clamp horizontally
    if (r.left < margin) {
      nextAlign = "left";
      nextLeft = Math.max(margin, r.left);
    }
    if (r.right > window.innerWidth - margin) {
      nextAlign = "right";
      nextLeft = Math.min(window.innerWidth - margin, menuPos.left);
    }

    // open upwards if overflowing bottom
    if (r.bottom > window.innerHeight - margin) {
      const anchor = wrapRef.current?.getBoundingClientRect();
      if (anchor) nextTop = Math.max(margin, anchor.top - r.height - 6);
    }

    if (nextTop !== menuPos.top || nextLeft !== menuPos.left || nextAlign !== menuPos.align) {
      setMenuPos({ top: nextTop, left: nextLeft, align: nextAlign });
    }
  }, [open, menuPos]);


  // Optional copy items (only if caller wants them)
  const copyItems: MoreMenuItem[] = !disableCopy && mac
    ? [
        { label: "Copy MAC", onClick: () => navigator.clipboard.writeText(mac) },
        ...(ip ? [{ label: "Copy IP", onClick: () => navigator.clipboard.writeText(ip) } as MoreMenuItem] : []),
      ]
    : [];

  const mergedMore: MoreMenuItem[] = [
    ...(moreItems || []),
    ...(copyItems.length ? [{ type: "divider" as const }, ...copyItems] : []),
  ];

  const handleOpen = () => {
    if (onOpen) return onOpen();
    if (ip) window.open(`http://${ip}`, "_blank");
  };

  return (
    <div ref={wrapRef} style={{ display: "flex", gap: 6, alignItems: "center" }}>
      <button
        onClick={handleOpen}
        disabled={!onOpen && !ip}
        title={onOpen ? "Open" : ip ? "Open device page" : "No IP available"}
      >
        Open
      </button>

      {onPing && (
        <button onClick={onPing} title="Live Ping">
          Ping
        </button>
      )}

      {/* More */}
      {mergedMore.length > 0 && (
        <div style={{ position: "relative" }}>
          <button
            onClick={() => {
              setOpen((v) => {
                const next = !v;
                if (next) {
                  const el = wrapRef.current;
                  const rect = el?.getBoundingClientRect();
                  if (rect) {
                    // default: align right edge of menu to right edge of trigger
                    setMenuPos({ top: rect.bottom + 6, left: rect.right, align: "right" });
                  } else {
                    setMenuPos({ top: 0, left: 0, align: "right" });
                  }
                }
                return next;
              });
            }}
            title="More">
            More ▾
          </button>

          {open && menuPos &&
            createPortal(
              <div
                ref={menuRef}
                style={{
                  position: "fixed",
                  top: menuPos.top,
                  left: menuPos.left,
                  transform: menuPos.align === "right" ? "translateX(-100%)" : undefined,
                  minWidth: 220,
                  background: "rgba(17,17,20,0.98)",
                  border: "1px solid rgba(255,255,255,0.08)",
                  borderRadius: 10,
                  boxShadow: "0 18px 45px rgba(0,0,0,0.45)",
                  padding: 6,
                  zIndex: 2000,
                }}
              >
                <MenuList items={mergedMore} onAnyClick={() => setOpen(false)} />
              </div>,
              document.body
            )}
        </div>
      )}
    </div>
  );
}

function MenuList({ items, onAnyClick }: { items: MoreMenuItem[]; onAnyClick: () => void }) {
  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 2 }}>
      {items.map((it, idx) => {
        if (isDivider(it)) {
          return <div key={`d-${idx}`} style={{ height: 1, background: "rgba(255,255,255,0.08)", margin: "6px 4px" }} />;
        }

        if (isSubmenu(it)) {
          return <SubMenu key={`s-${idx}`} label={it.label} title={it.title} disabled={it.disabled} items={it.items} onAnyClick={onAnyClick} />;
        }

        const disabled = !!it.disabled;
        return (
          <button
            key={`i-${idx}`}
            onClick={() => {
              if (disabled) return;
              it.onClick();
              onAnyClick();
            }}
            disabled={disabled}
            title={it.title}
            style={{
              width: "100%",
              textAlign: "left",
              padding: "8px 10px",
              borderRadius: 8,
              border: "none",
              background: "transparent",
              color: it.danger ? "#ef4444" : "#e5e7eb",
              cursor: disabled ? "not-allowed" : "pointer",
              opacity: disabled ? 0.55 : 1,
            }}
          >
            {it.label}
          </button>
        );
      })}
    </div>
  );
}

function SubMenu({
  label,
  title,
  disabled,
  items,
  onAnyClick,
}: {
  label: string;
  title?: string;
  disabled?: boolean;
  items: MoreMenuItem[];
  onAnyClick: () => void;
}) {
  const [open, setOpen] = useState(false);
  const subRef = useRef<HTMLDivElement | null>(null);
  const [side, setSide] = useState<"left" | "right">("left");

  useEffect(() => {
    if (!open) return;
    const el = subRef.current;
    if (!el) return;
    const r = el.getBoundingClientRect();
    const margin = 8;
    if (r.left < margin) setSide("right");
    else if (r.right > window.innerWidth - margin) setSide("left");
  }, [open]);

  return (
    <div style={{ position: "relative" }}>
      <button
        onClick={() => !disabled && setOpen((v) => !v)}
        disabled={!!disabled}
        title={title}
        style={{
          width: "100%",
          textAlign: "left",
          padding: "8px 10px",
          borderRadius: 8,
          border: "none",
          background: "transparent",
          color: "#e5e7eb",
          cursor: disabled ? "not-allowed" : "pointer",
          opacity: disabled ? 0.55 : 1,
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
        }}
      >
        <span>{label}</span>
        <span style={{ opacity: 0.7 }}>▸</span>
      </button>

      {open && (
        <div
          ref={subRef}
          style={{
            position: "absolute",
            top: 0,
            ...(side === "left"
              ? { right: "100%", marginRight: 6 }
              : { left: "100%", marginLeft: 6 }),
            minWidth: 210,
            background: "rgba(17,17,20,0.98)",
            border: "1px solid rgba(255,255,255,0.08)",
            borderRadius: 10,
            boxShadow: "0 18px 45px rgba(0,0,0,0.45)",
            padding: 6,
            zIndex: 90,
          }}
        >
          <MenuList
            items={items}
            onAnyClick={() => {
              setOpen(false);
              onAnyClick();
            }}
          />
        </div>
      )}
    </div>
  );
}
