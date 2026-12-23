import { type Context, createContext, onCleanup, useContext } from "solid-js";

// What a Drawer's body has had typed into it, so a close can ask before it
// throws that away (#3913). It reads the DOM, so a form registers nothing.
// A field is dirty while it holds something other than what it held before the
// first keystroke, so undoing the typing is clean again.
//
// Two things are not read: a search box, and a field marked data-draft="kept",
// whose owner holds the text. An owner that loses that text on close (a tabbed
// panel whose draft outlives its fields) answers for it with holds().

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

const isEditor = (el: HTMLElement) => !(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement);

export function createDrawerDraft() {
  // Each field's value before it was typed in, and the inputs typed in.
  const before = new Map<HTMLElement, string>();
  const typed = new Set<HTMLElement>();
  const held = new Set<() => boolean>();
  const onFocusIn = (e: Event) => {
    const el = field(e.target);
    if (el && !before.has(el)) before.set(el, valueOf(el));
  };
  const onInput = (e: Event) => {
    const el = field(e.target);
    if (!el || isEditor(el)) return;
    // Typed in with no focus first (a drop): compare with what it started as.
    if (!before.has(el)) before.set(el, (el as HTMLInputElement).defaultValue);
    typed.add(el);
  };
  const changed = (el: HTMLElement) => el.isConnected && valueOf(el) !== before.get(el);
  return {
    // Listens on the drawer's own element, so a popover portalled out of it (a
    // picker's search) is not counted.
    watch: (root: HTMLElement) => {
      root.addEventListener("focusin", onFocusIn);
      root.addEventListener("input", onInput);
    },
    // A code editor applies a paste or a completion itself, with no input
    // event, so any editor that had the focus is compared.
    dirty: () =>
      [...typed].some(changed) || [...before.keys()].some((el) => isEditor(el) && changed(el)) || [...held].some((h) => h()),
    holds: (h: () => boolean) => {
      held.add(h);
      onCleanup(() => held.delete(h));
    },
    clear: () => {
      before.clear();
      typed.clear();
    },
  };
}

type Holder = { holds: (dirty: () => boolean) => void };

export const DrawerDraftContext: Context<Holder | null> = createContext<Holder | null>(null);

// For a body whose draft the DOM cannot show. Outside a Drawer there is nothing
// to close, so it does nothing.
export function useDrawerDraft(): Holder {
  return useContext(DrawerDraftContext) ?? { holds: () => {} };
}
