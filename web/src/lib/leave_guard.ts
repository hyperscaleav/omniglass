import { createEffect, createSignal, flush, getOwner, onCleanup, onSettled } from "solid-js";
import { useBeforeLeave, type BeforeLeaveEventArgs } from "@solidjs/router";
import { lastWrite, NoAnswerError, writesOut } from "../api/client";
import type { BladeEdit } from "./blades";
import { confirmAction } from "./confirm";
import { pendingConfirm } from "./confirm_store";
import { DRAWER_PARAM } from "./drawer_address";
import { describeError } from "./format";
import { toast } from "./toast";

// The one leave guard (#3913, #4180, #4181): every place that holds typed text
// or a running save says so here, and everything that could drop it asks. Each
// drawer, each blade and each Configure face registers itself with holdUnsaved.
// The router and a page reload read the registry (installLeaveGuard); a page's
// tab rail and the blade stack ask through createLeaveGuard and lib/blades.

export type Unsaved = {
  // Something is typed or staged that nobody has saved.
  dirty: () => boolean;
  // A save is out and has not been answered.
  saving?: () => boolean;
  // That save has gone unanswered so long the person may leave it (createSlow).
  slow?: () => boolean;
  // The person is leaving: whoever can no longer report the answer arranges it.
  left?: () => void;
};

// What the router and a reload see. A modal holder (a drawer, a blade) covers
// the page, so while it saves, Back does nothing, as its Close does.
type Holder = Unsaved & { modal?: boolean };

const holders = new Set<Holder>();

export function holdUnsaved(holder: Holder): () => void {
  holders.add(holder);
  return () => void holders.delete(holder);
}

// A save that holds the person where they are (#4180).
export const blocking = (u: Unsaved) => !!u.saving?.() && !u.slow?.();

export const modalSaving = () => [...holders].some((h) => h.modal && blocking(h));

// Typed and not on its way to the server: what leaving would lose.
export const losing = (u: Pick<Unsaved, "dirty" | "saving">) => u.dirty() && !u.saving?.();
export const anyUnsaved = () => [...holders].some(losing);

// How long a save may go unanswered before the person may leave it.
export const saveWait = { ms: 10_000 };

// createSlow answers true once saving has been true for saveWait.ms.
export function createSlow(saving: () => boolean): () => boolean {
  if (!getOwner()) return () => false;
  const [slow, setSlow] = createSignal(false, { ownedWrite: true });
  createEffect(saving, (out) => {
    if (!out) return void setSlow(false);
    const timer = setTimeout(() => setSlow(true), saveWait.ms);
    return () => clearTimeout(timer);
  });
  return () => slow() && saving();
}

// How a save that outlived its form ended. A lost answer is not a refusal
// (#4185), so it keeps its own words.
export const savedLate = () => void toast.success("Your save went through.");
// landed counts the requests of this save that did get through.
export function notSaved(title: string, e: unknown, landed = 0) {
  if (landed) toast.error("Part of your change was saved.", { body: () => describeError(e) });
  else if (e instanceof NoAnswerError) toast.error(e.detail);
  else toast.error(title, { body: () => describeError(e) });
}

// A save made of several requests cannot be judged from any one of them
// (#4180): each goes through the run's step, which counts what landed. A step
// that names its part ("the label") lets why() say which parts were saved when
// a later one is not (#4184).
export type Step = <T>(write: Promise<T>, part?: string | string[]) => Promise<T>;
export const justSend: Step = (write) => write;

const listed = (l: string[]) => (l.length < 2 ? l.join("") : `${l.slice(0, -1).join(", ")} and ${l[l.length - 1]}`);

export function createSaveRun(): { step: Step; landed: () => number; why: (e: unknown) => string } {
  let landed = 0;
  const saved = new Set<string>();
  let failed: string[] = [];
  const step: Step = async (write, part = []) => {
    const parts = [part].flat();
    try {
      const done = await write;
      landed++;
      parts.forEach((p) => saved.add(p));
      return done;
    } catch (e) {
      failed = parts;
      throw e;
    }
  };
  // Why the save stopped, after what of it is stored.
  const why = (e: unknown) => {
    const reason = describeError(e);
    if (!landed) return reason;
    // A part of several requests can be both saved and refused.
    const partly = failed.length > 0 && failed.every((p) => saved.has(p));
    const done = [...saved].filter((p) => !failed.includes(p));
    if (partly) done.push(`part of ${listed(failed)}`);
    const what = listed(done) || "part of your change";
    const rest = partly || !failed.length ? "the rest" : listed(failed);
    return e instanceof NoAnswerError ? `Saved ${what}. No answer about ${rest}: ${reason}` : `Saved ${what}, but the server refused ${rest}: ${reason}`;
  };
  return { step, landed: () => landed, why };
}

// The same for a form in a panel: run the save through it and bind its tell, so
// a closed panel reports the save's own end. said replaces the word on success,
// for a form whose own save already says it.
export function createFormSave(said: () => void = savedLate) {
  let out: { ended: Promise<void>; landed: () => number; told?: boolean } | undefined;
  let last: ReturnType<typeof createSaveRun> | undefined;
  return {
    run: (save: (step: Step) => Promise<void>): Promise<void> => {
      const run = (last = createSaveRun());
      const mine = { ended: save(run.step), landed: run.landed };
      out = mine;
      const over = () => {
        if (out === mine) out = undefined;
      };
      mine.ended.then(over, over);
      return mine.ended;
    },
    // What the form says about the last run's failure.
    why: (e: unknown): string => last?.why(e) ?? describeError(e),
    // False when no save of this form is out.
    tell: (): boolean => {
      const mine = out;
      if (!mine) return false;
      if (!mine.told) mine.ended.then(said, (e) => notSaved("Your change was not saved.", e, mine.landed()));
      mine.told = true;
      return true;
    },
  };
}

// For a form that cannot report its own answer: watch the writes it has out.
// Give watch the panel's element and whether its save is out. A write is the
// panel's when it was sent after the person last pressed something in it, so a
// save someone else has out is left to its owner.
export function watchWrites(saving: () => boolean): { watch: (el: HTMLElement) => void; reset: () => void; tell: () => void } {
  let since = lastWrite();
  const reset = () => void (since = lastWrite());
  return {
    reset,
    watch: (el) => {
      // Before the handler that sends, and not once it is out.
      const mark = () => {
        if (!saving()) reset();
      };
      el.addEventListener("click", mark, true);
      el.addEventListener("keydown", mark, true);
    },
    tell: () => tellWhenAnswered(since),
  };
}

function tellWhenAnswered(since: number) {
  const writes = writesOut().filter((w) => !w.told && w.seq > since);
  if (!writes.length) return;
  writes.forEach((w) => (w.told = true));
  const refused = (e: unknown) => notSaved("Your change was not saved.", e);
  Promise.all(writes.map((w) => w.done)).then((ends) => {
    const refusal = ends.find(Boolean);
    if (refusal) refused(refusal);
    else savedLate();
  }, refused);
}

export const LEAVE_PROMPT = "Discard your unsaved changes?";

export const confirmDiscard = () =>
  confirmAction({ title: LEAVE_PROMPT, body: "What you typed is lost.", confirmLabel: "Discard changes", tone: "danger", reads: true });

// A navigation the person already answered for (a tab switch after "Discard").
let passing = false;
export function pass(go: () => void) {
  passing = true;
  try {
    go();
  } finally {
    passing = false;
  }
}

// A move inside a page that drops nothing (?edit=1, a time range) is not a
// leave. Back may also close an addressed drawer; a link or a body's own close
// never does so behind the person's back.
function leaves(from: { pathname: string; search: string }, to: URL, back: boolean): boolean {
  if (to.pathname !== from.pathname) return true;
  const was = new URLSearchParams(from.search);
  const keys = back ? ["tab", DRAWER_PARAM] : ["tab"];
  return keys.some((k) => was.get(k) !== to.searchParams.get(k));
}

function onLeave(e: BeforeLeaveEventArgs) {
  if (passing || e.defaultPrevented) return;
  const back = typeof e.to === "number";
  // A traversal has already moved the address bar; e.from is still the old one.
  const to = new URL(typeof e.to === "number" ? window.location.href : e.to, window.location.href);
  // A session that ended, or a sign-out, goes to the sign-in page regardless.
  if (to.pathname.endsWith("/login") || !leaves(e.from, to, back)) return;
  // A body that closes its drawer and then navigates has not been applied yet.
  try {
    flush();
  } catch {
    // Already inside a flush: the registry is as fresh as it can be.
  }
  if (back && modalSaving()) return e.preventDefault();
  const left = () => holders.forEach((h) => h.left?.());
  if (![...holders].some(losing)) return left();
  e.preventDefault();
  // A question already open stays the one question.
  if (pendingConfirm()) return;
  void confirmDiscard().then((ok) => {
    if (!ok) return;
    left();
    e.retry(true);
  });
}

const onUnload = (e: BeforeUnloadEvent) => {
  if (![...holders].some((h) => h.dirty() || h.saving?.())) return;
  e.preventDefault();
  // Older browsers ask only when this is set.
  e.returnValue = true;
};

// Mounted once, under the router (AppRoot).
export function installLeaveGuard() {
  useBeforeLeave(onLeave);
  onSettled(() => window.addEventListener("beforeunload", onUnload));
  onCleanup(() => window.removeEventListener("beforeunload", onUnload));
}

// whenGone answers true once the component that asked is off the page: a save
// that lands late says so in a toast rather than to a form nobody is on.
export function whenGone(): () => boolean {
  let gone = false;
  if (getOwner()) onCleanup(() => (gone = true));
  return () => gone;
}

// The page's guard: a page that hosts edit slots (a workspace's Configure
// faces) asks it before it drops them, so switching tab with unsaved drafts is
// a question rather than a silent loss.
export type LeaveGuard = {
  // Track a slot; the returned function untracks it (call it on cleanup).
  track: (slot: Pick<BladeEdit, "dirty"> & Partial<Pick<BladeEdit, "saving">>) => () => void;
  dirty: () => boolean;
  saving: () => boolean;
  // True when the operator may leave: nothing is dirty, or they confirmed
  // discarding what is (in the one confirm dialog, #2463). Clean answers
  // true at once, so a tab with nothing to lose switches without a tick.
  confirmLeave: () => true | Promise<boolean>;
};

export function createLeaveGuard(): LeaveGuard {
  const slots = new Set<Unsaved>();
  const dirty = () => [...slots].some(losing);
  return {
    track: (slot) => {
      slots.add(slot);
      return () => slots.delete(slot);
    },
    dirty,
    saving: () => [...slots].some((s) => s.saving?.()),
    confirmLeave: () => !dirty() || confirmDiscard(),
  };
}
