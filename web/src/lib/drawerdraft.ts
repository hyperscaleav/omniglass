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

export function typedField(t: EventTarget | null): HTMLElement | null {
  if (!(t instanceof HTMLElement) || t.closest("[data-draft=kept]")) return null;
  if (t instanceof HTMLTextAreaElement) return t;
  if (t instanceof HTMLInputElement) return TYPED.includes(t.type) ? t : null;
  // A code editor (ExpressionField) is a contenteditable, not an input.
  return t.closest<HTMLElement>("[contenteditable]:not([contenteditable=false])");
}

export const fieldValue = (el: HTMLElement) =>
  el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement ? el.value : (el.textContent ?? "");

export const isEditor = (el: HTMLElement) => !(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement);

// A choice: what a person picks with no typing. An edit panel counts these too
// (#4181); a New drawer does not. A picker's trigger is read by what it shows.
const CHOICE = "select, input[type=checkbox], input[type=radio], input[role=combobox], [data-field-target]:not(input)";

const chosenValue = (el: HTMLElement) =>
  el instanceof HTMLInputElement && (el.type === "checkbox" || el.type === "radio")
    ? String(el.checked)
    : el instanceof HTMLInputElement || el instanceof HTMLSelectElement
      ? el.value
      : (el.textContent ?? "");

// The choice an event lands on, by the control itself or by its label.
function choice(t: EventTarget | null): HTMLElement | null {
  if (!(t instanceof Element) || t.closest("[data-draft=kept]")) return null;
  const el = t.closest<HTMLElement>(CHOICE) ?? t.closest("label")?.control;
  return el?.matches(CHOICE) ? (el as HTMLElement) : null;
}

export function createDrawerDraft() {
  // Each field's value before it was typed in, and the inputs typed in.
  const before = new Map<HTMLElement, string>();
  const typed = new Set<HTMLElement>();
  const held = new Set<() => boolean>();
  // Each choice's value before it was first touched.
  const picked = new Map<HTMLElement, string>();
  // Read on the way down, before the click or key changes it. A radio's whole
  // group is read, since picking one changes another.
  const onTouch = (e: Event) => {
    const el = choice(e.target);
    if (!el) return;
    const group =
      el instanceof HTMLInputElement && el.type === "radio" && el.name
        ? [...(e.currentTarget as HTMLElement).querySelectorAll<HTMLInputElement>("input[type=radio]")].filter((r) => r.name === el.name)
        : [el];
    for (const one of group) if (!picked.has(one)) picked.set(one, chosenValue(one));
  };
  const onFocusIn = (e: Event) => {
    const el = typedField(e.target);
    if (el && !before.has(el)) before.set(el, fieldValue(el));
  };
  const onInput = (e: Event) => {
    const el = typedField(e.target);
    if (!el || isEditor(el)) return;
    // Typed in with no focus first (a drop): compare with what it started as.
    if (!before.has(el)) before.set(el, (el as HTMLInputElement).defaultValue);
    typed.add(el);
  };
  const changed = (el: HTMLElement) => el.isConnected && fieldValue(el) !== before.get(el);
  return {
    // Listens on the drawer's own element, so a popover portalled out of it (a
    // picker's search) is not counted.
    watch: (root: HTMLElement) => {
      root.addEventListener("focusin", onFocusIn);
      root.addEventListener("input", onInput);
      for (const type of ["focusin", "pointerdown", "keydown"]) root.addEventListener(type, onTouch, true);
    },
    // A code editor applies a paste or a completion itself, with no input
    // event, so any editor that had the focus is compared.
    dirty: () =>
      [...typed].some(changed) || [...before.keys()].some((el) => isEditor(el) && changed(el)) || [...held].some((h) => h()),
    // Does any touched choice hold something else now?
    chosen: () => [...picked].some(([el, was]) => el.isConnected && chosenValue(el) !== was),
    holds: (h: () => boolean) => {
      held.add(h);
      onCleanup(() => held.delete(h));
    },
    clear: () => {
      before.clear();
      typed.clear();
      picked.clear();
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
