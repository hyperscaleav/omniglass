import { type Context, createContext, useContext } from "solid-js";

// What a Drawer's body has had typed into it, so a close can ask before it
// throws that away (#3913). It reads the DOM, so no form registers anything.
// A field is dirty while it holds something other than what it held before the
// first keystroke, so undoing the typing is clean again.
//
// Two things do not count: a search box, and a field marked data-draft="kept",
// whose owner holds the text after the drawer closes. A body that saves and
// stays open calls saved() (useDrawerDraft).

// The input types a person types into. A choice (a select, a checkbox) is not
// typing.
const TYPED = ["text", "password", "number", "email", "url", "tel", "date", "datetime-local", "time", "month", "week"];

function field(t: EventTarget | null): HTMLElement | null {
  if (!(t instanceof HTMLElement) || t.closest("[data-draft=kept]")) return null;
  if (t instanceof HTMLTextAreaElement) return t;
  if (t instanceof HTMLInputElement) return TYPED.includes(t.type) ? t : null;
  // A code editor (ExpressionField) is a contenteditable, not an input.
  return t.closest<HTMLElement>("[contenteditable]:not([contenteditable=false])");
}

const valueOf = (el: HTMLElement) =>
  el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement ? el.value : (el.textContent ?? "");

export function createDrawerDraft() {
  // Each field's value before it was typed in, and the fields typed in.
  const before = new Map<HTMLElement, string>();
  const typed = new Set<HTMLElement>();
  const clear = () => {
    before.clear();
    typed.clear();
  };
  const onFocusIn = (e: Event) => {
    const el = field(e.target);
    if (el && !before.has(el)) before.set(el, valueOf(el));
  };
  const onInput = (e: Event) => {
    const el = field(e.target);
    if (!el) return;
    // Typed in with no focus first (a drop): compare with what it started as.
    if (!before.has(el)) before.set(el, el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement ? el.defaultValue : "");
    typed.add(el);
  };
  return {
    // Listens on the drawer's own element, so a popover portalled out of it (a
    // picker's search) is not counted.
    watch: (root: HTMLElement) => {
      root.addEventListener("focusin", onFocusIn);
      root.addEventListener("input", onInput);
    },
    dirty: () => [...typed].some((el) => el.isConnected && valueOf(el) !== before.get(el)),
    // Forgets the fields rather than reading them again: a body calls this as
    // its save returns, before Solid has written what the save changed.
    saved: clear,
    clear,
  };
}

export const DrawerDraftContext: Context<{ saved: () => void } | null> = createContext<{ saved: () => void } | null>(null);

// For a body that saves and stays open. Outside a Drawer there is nothing to
// tell, so it does nothing.
export function useDrawerDraft(): { saved: () => void } {
  return useContext(DrawerDraftContext) ?? { saved: () => {} };
}
