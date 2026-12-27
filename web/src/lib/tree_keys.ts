import { createMemo, createSignal } from "solid-js";

// The keys of a tree (#867, #4036), as the ARIA practices have them: one row is the tab
// stop, the up and down arrows move it, right opens a row and then goes into it, left
// closes it and then goes to its parent, and Enter or Space does what a click does.
export type TreeKeyRow = { key: string; parent?: string | null; expandable: boolean; expanded: boolean };

export type TreeKeys = {
  // The row Tab lands on.
  tabKey: () => string | null;
  focused: (key: string) => void;
  onKeyDown: (e: KeyboardEvent, key: string) => void;
};

export function createTreeKeys(o: {
  // The element the rows are in, each with its key as data-key.
  host: () => HTMLElement | undefined;
  role: "treeitem" | "row";
  // Every row on show, in order.
  rows: () => TreeKeyRow[];
  toggle: (key: string) => void;
  open: (key: string) => void;
  // A key of the tree's own; true when it was one.
  extra?: (e: KeyboardEvent, key: string) => boolean;
}): TreeKeys {
  const [focusKey, setFocusKey] = createSignal<string | null>(null);
  // Every row asks for the tab stop, so the list is made once for all of them.
  const list = createMemo(o.rows);
  const tabKey = createMemo(() => {
    const k = focusKey();
    return k && list().some((r) => r.key === k) ? k : (list()[0]?.key ?? null);
  });
  const focus = (key: string) => {
    setFocusKey(key);
    o.host()?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`)?.focus();
  };
  return {
    tabKey,
    focused: (key) => { setFocusKey(key); },
    onKeyDown: (e, key) => {
      // A menu a row opens is drawn elsewhere, but its events still bubble through the
      // row (Solid re-parents a portal's delegated events), and a control in the row has
      // keys of its own: a key meant for either is not the row's.
      if ((e.target as Element).closest?.(`[role=${o.role}]`) !== e.currentTarget) return;
      const all = list();
      const at = all.findIndex((r) => r.key === key);
      const row = all[at];
      if (!row) return;
      const next = all[at + 1];
      if (e.key === "ArrowDown" && next) { e.preventDefault(); focus(next.key); }
      else if (e.key === "ArrowUp" && at > 0) { e.preventDefault(); focus(all[at - 1]!.key); }
      else if (e.key === "ArrowRight" && row.expandable) {
        e.preventDefault();
        if (!row.expanded) o.toggle(key);
        else if (next) focus(next.key);
      } else if (e.key === "ArrowLeft") {
        e.preventDefault();
        if (row.expanded) o.toggle(key);
        else if (row.parent) focus(row.parent);
      } else if (o.extra?.(e, key)) { /* the tree's own */ }
      else if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        o.open(key);
      }
    },
  };
}
