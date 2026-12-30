// What a tab says after another tab started View as or Act as (#4254): this tab
// loads fresh as the other person, so anything typed in it is gone, and it says
// so once it has loaded. Said only when there was something to lose.
import { setSavedHandler, writesOut } from "../api/client";
import { fieldValue, isEditor, typedField } from "./drawerdraft";
import { anyUnsaved } from "./leave_guard";
import { pagePerson, sharedUser, startedAs, type Started } from "./session_gate";
import { toast } from "./toast";

// This tab's own note, for its next load: what took its typing.
const KEY = "og-lost-typing";

// Every field on the page, read the way a drawer reads its own (lib/drawerdraft):
// a form outside any drawer is typing too. The maps are weak, so a page left open
// all day holds on to no field it has dropped. The sign-in box is not the page.
let before = new WeakMap<HTMLElement, string>();
let typed = new WeakSet<HTMLElement>();
const pageField = (t: EventTarget | null) => {
  const el = typedField(t);
  return el?.closest("[data-sign-in-box]") ? null : el;
};
function onFocusIn(e: Event) {
  const el = pageField(e.target);
  if (el && !before.has(el)) before.set(el, fieldValue(el));
}
function onInput(e: Event) {
  const el = pageField(e.target);
  if (!el || isEditor(el)) return;
  if (!before.has(el)) before.set(el, (el as HTMLInputElement).defaultValue);
  typed.add(el);
}
// A code editor applies a paste with no input event, so one that had the focus
// is compared.
const fieldTyped = () =>
  [...document.querySelectorAll<HTMLElement>("input, textarea, [contenteditable]")].some(
    (el) => (typed.has(el) || isEditor(el)) && before.has(el) && fieldValue(el) !== before.get(el),
  );
export function forgetTyped(): void {
  before = new WeakMap();
  typed = new WeakSet();
}

// Typing that a form keeps outside its field (data-draft="kept"), so the page
// cannot read it there, and that a fresh load loses.
const kept = new Set<() => boolean>();
export function holdTyped(dirty: () => boolean): () => void {
  kept.add(dirty);
  return () => void kept.delete(dirty);
}

// The app calls this once (index.tsx). A save that lands leaves its text on the
// screen, so what was typed up to then counts as saved.
export function watchTyping(): () => void {
  document.addEventListener("focusin", onFocusIn, true);
  document.addEventListener("input", onInput, true);
  setSavedHandler(forgetTyped);
  return () => {
    document.removeEventListener("focusin", onFocusIn, true);
    document.removeEventListener("input", onInput, true);
    setSavedHandler(null);
    forgetTyped();
  };
}

// noteTyping is called just before the page loads fresh for somebody else. It
// notes nothing unless that is for a View as or Act as this page's person
// started, and there was something to lose.
export function noteTyping(): void {
  const who = pagePerson()?.id;
  const started = startedAs();
  if (!who || started?.by !== who || started.as !== sharedUser()) return;
  if (!(fieldTyped() || anyUnsaved() || [...kept].some((h) => h()))) return;
  // A save still out may land, and the next page cannot tell.
  sessionStorage.setItem(KEY, JSON.stringify({ ...started, unsure: writesOut().length > 0 }));
}

// sayLostTyping says it on the page that loaded, if the tabs are still the user
// the View as or Act as started on.
export function sayLostTyping(): void {
  const note = sessionStorage.getItem(KEY);
  if (!note) return;
  const { as, mode, unsure } = JSON.parse(note) as Started & { unsure: boolean };
  sessionStorage.removeItem(KEY);
  if (sharedUser() !== as) return;
  const what = mode === "view_as" ? "View as" : "Act as";
  const gone = unsure ? "may not have been saved" : "was not saved";
  toast({ tone: "warning", title: `Another tab started ${what}, so what you typed here ${gone}.`, ttlMs: 0 });
}
