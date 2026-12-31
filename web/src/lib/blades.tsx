import { type Context, createContext, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { createDrawerDraft } from "./drawerdraft";
import { readOnly } from "./read_only";
import { blocking, confirmDiscard, createSaveRun, createSlow, losing, modalSaving, notSaved, savedLate, saveWait, whenGone, type Step, type Unsaved } from "./leave_guard";

// The blade stack's shared state and cross-entity refs. A stack entry is a
// { kind, id } ref (not a bare node id), so one stack can hold a user blade with
// a group blade drilled over it. The registry (see BladeStack) maps a kind to the
// components that render its title and body from the id alone.
//
// Depth is bounded by construction, not by a guard here: each page roots one kind
// and drills one direction down a fixed chain (Users: user->group; Groups:
// group->user; Locations: location->child), so the drill graph is acyclic.
// `push` still folds a revisit back to its existing entry, which keeps the stack
// tidy (and cycle-safe) even if a page ever wired a two-way drill.

export type BladeRef = { kind: string; id: string };

export type BladeDef = {
  Title: (p: { id: string }) => JSX.Element;
  Body: (p: { id: string }) => JSX.Element;
  // Optional slot beside Close (e.g. Maximize on a Locations blade, or a
  // "manage in <page>" cross-over on a terminal identity blade).
  headerExtra?: (p: { id: string }) => JSX.Element;
  // "wide" (about 720 px) for a blade whose body is an entity's whole detail
  // body (#2423): the fleet kinds render the page's body here, reflowed by
  // container query, and need the room to read without sideways scroll.
  width?: "wide";
};

export type BladeController = {
  stack: () => BladeRef[];
  push: (ref: BladeRef) => void; // truncate-to-existing on `${kind}:${id}`, else append
  pop: () => void; // drop the top blade
  close: () => void; // clear the stack
  filter: (pred: (r: BladeRef) => boolean) => void; // prune (e.g. a node deleted upstream)
  isTop: (i: number) => boolean;
  // A body's leave guard, registered against its own blade (#2423): a pop,
  // close or fold-back that would drop that blade asks it first, so a detail
  // body's unsaved Configure drafts are never discarded silently. Returns the
  // unregister function (call it on cleanup).
  guard: (ref: BladeRef, g: BladeGuard) => () => void;
  // The blade's own typed text and running save, which dismiss reads.
  hold: (ref: BladeRef, u: Unsaved) => () => void;
  // The person's own way out: Escape, Close, a click outside, Back, or a click
  // on a covered blade. While a save is out it does nothing; typed text is
  // asked about first. A body closing itself after its own act uses pop, close
  // or push, which only its registered guards can hold.
  dismiss: (to: "pop" | "close" | BladeRef, then?: () => void) => void;
};

export type BladeGuard = { confirmLeave: () => true | Promise<boolean> } & Partial<Unsaved>;

const key = (r: BladeRef) => `${r.kind}:${r.id}`;

export function createBladeController(): BladeController {
  // The stack as the last call left it. Solid 2 batches writes: a read of a
  // signal right after its write still sees the old value until the next
  // flush. Every call here reads and writes `current`, which is plain and
  // always up to date, and mirrors it into `shown` for the view. So two calls
  // in one step (a pop, then a push) see each other, and no caller needs a flush.
  let current: BladeRef[] = [];
  const [shown, setShown] = createSignal<BladeRef[]>([], { ownedWrite: true });
  const set = (next: BladeRef[]) => {
    current = next;
    setShown(next);
  };
  const stack = () => shown();
  const guards = new Map<string, BladeGuard>();
  const holds = new Map<string, Unsaved>();
  // May these blades be dropped? Each one's guard is asked, top first; a clean
  // guard answers at once, a dirty one in the one confirm dialog (#2463). Only
  // if every one agrees, and the stack is still the one asked about, does the
  // drop happen. A later push, pop, close or filter makes it a different stack,
  // so a question still open then is dropped: the newer call wins, and a panel
  // is never dropped by an answer to a stack that is gone.
  const whenMayDrop = (dropped: BladeRef[], drop: () => void) => {
    const asked = current;
    const gs = [...dropped].reverse().flatMap((r) => guards.get(key(r)) ?? []);
    const step = (i: number): void => {
      if (i >= gs.length) {
        if (current === asked) drop();
        return;
      }
      const a = gs[i].confirmLeave();
      if (a === true) return step(i + 1);
      void a.then((ok) => ok && step(i + 1));
    };
    step(0);
  };
  const push = (ref: BladeRef) => {
    const s = current;
    const i = s.findIndex((r) => key(r) === key(ref));
    if (i < 0) return set([...s, ref]);
    whenMayDrop(s.slice(i + 1), () => set(s.slice(0, i + 1)));
  };
  const pop = () => {
    const s = current;
    if (!s.length) return;
    whenMayDrop(s.slice(-1), () => set(s.slice(0, -1)));
  };
  const close = () => whenMayDrop(current, () => set([]));
  const guard = (ref: BladeRef, g: BladeGuard) => {
    guards.set(key(ref), g);
    return () => {
      if (guards.get(key(ref)) === g) guards.delete(key(ref));
    };
  };
  const hold = (ref: BladeRef, u: Unsaved) => {
    holds.set(key(ref), u);
    return () => {
      if (holds.get(key(ref)) === u) holds.delete(key(ref));
    };
  };
  const dismiss: BladeController["dismiss"] = (to, then) => {
    const s = current;
    const keep = to === "close" ? 0 : to === "pop" ? s.length - 1 : s.findIndex((r) => key(r) === key(to)) + 1;
    const dropped = s.slice(Math.max(0, keep));
    const held = dropped.flatMap((r) => [holds.get(key(r)), guards.get(key(r))]).filter((u) => !!u);
    // A save in a drawer opened over a blade holds the stack too.
    if (modalSaving() || held.some((u) => "saving" in u && blocking(u as Unsaved))) return;
    const drop = () => {
      dropped.forEach((r) => holds.get(key(r))?.left?.());
      set(s.slice(0, Math.max(0, keep)));
      then?.();
    };
    if (held.some((u) => !!u.dirty && losing(u as Unsaved))) return void confirmDiscard().then((ok) => ok && current === s && drop());
    whenMayDrop(dropped, drop);
  };
  const filter = (pred: (r: BladeRef) => boolean) => {
    const next = current.filter(pred);
    if (next.length !== current.length) set(next);
  };
  // For the view, so it reads the signal and re-draws with the stack.
  const isTop = (i: number) => i === shown().length - 1;
  return { stack, push, pop, close, filter, isTop, guard, hold, dismiss };
}

export const BladesContext: Context<BladeController | null> = createContext<BladeController | null>(null);

export function useBlades(): BladeController {
  const c = useContext(BladesContext) ?? undefined;
  if (!c) throw new Error("useBlades called outside a BladesContext provider");
  return c;
}

// The per-blade edit slot: the uniform read -> Edit -> Save contract. A blade opens
// read-only; `begin` enters edit mode; the body `bind`s how to commit and revert;
// `save` runs the bound saver then leaves edit mode, `cancel` reverts and leaves.
// BladeStack owns the header chrome (the pencil, and Save / Cancel while editing);
// the detail body reads `editing` to switch its sections read-only vs live.
//
// Editability comes from the body, not the BladeDef: only the body knows the
// caller's permission, so it decides whether to `bind` (and passes an optional
// `editable` predicate). A body that never binds (a read-only blade like a role) is
// not editable, so no pencil renders.
// The footer action bar's non-edit slots, also registered by the body: a single
// destructive action (Delete for a group, Disable / Enable for a user), always
// available, and a list of secondary actions (Impersonate, copy id) shown in a
// kebab. Both are accessors so their label / tone stay reactive (Disable <-> Enable).
// tone: "danger" (red, a hard/irreversible action), "warn" (yellow, a reversible
// pause), or "ok" (green, a restore). A read-only session greys all three unless
// they say `reads`. The left footer slot holds one at a time.
export type BladeDestructive = { label: string; tone?: "danger" | "warn" | "ok"; onClick: () => void };
// A kebab item; tone "danger" renders it red (a destructive escalation like
// archive or purge sitting among neutral secondary actions).
export type BladeSecondary = { label: string; icon?: JSX.Element; tone?: "danger"; reads?: boolean; onClick: () => void };
// The one prominent right-side footer action for a blade whose edit is NOT the
// inline pencil model but a separate flow (a Files row edits in a Drawer, a
// create blade submits a form): a filled button (e.g. Edit, Create interface).
// Shown only when not in inline edit. `disabled` and `busy` let a create blade
// gate its own submit on validity and spin while it is in flight, so a form
// hosted in a blade needs no buttons of its own.
export type BladePrimary = {
  label: string;
  icon?: JSX.Element;
  onClick: () => void;
  reads?: boolean;
  disabled?: () => boolean;
  busy?: () => boolean;
};
// The lock health a detail body binds (see `locked` below). Null is no lock.
// A string locks BOTH footer sides with that one reason (the official row) and
// overrides every live slot. An object locks each side independently: a side
// with a reason renders greyed carrying it, a null / absent side keeps its live
// binding, so a live Delete can sit beside a greyed Edit.
export type BladeLock = string | { edit?: string | null; delete?: string | null } | null;

export type BladeEdit = {
  editable: () => boolean;
  editing: () => boolean;
  saving: () => boolean;
  // The save out has gone unanswered so long the person may leave it (#4180).
  slow: () => boolean;
  // Why the last save failed, in the operator's words, or null. Set when a save
  // rejects (the slot stays editing), cleared by the next save, begin or cancel.
  // The host shows it beside Save: a long form scrolled to its last section
  // would otherwise show the spinner stopping and nothing else.
  saveError: () => string | null;
  // True while editing with drafts that differ from the row, from the bound
  // `dirty`, or while a field under `watch` holds typed text. A host asks it
  // before dropping the drafts.
  dirty: () => boolean;
  // The host's element whose typed fields count as dirty (lib/drawerdraft), so
  // a body registers nothing to have its typing guarded.
  watch: (root: HTMLElement) => void;
  // valid gates the footer Save: false disables it, so a body with a field that
  // fails inline validation cannot be committed. Defaults to always-valid.
  valid: () => boolean;
  begin: () => void;
  cancel: () => void;
  save: () => Promise<void>;
  // Re-run the bound `seed`, for a body that replaces the ROW underneath an open
  // editor. The slot seeds on the way into edit, which covers every blade whose
  // row only changes when the operator saves it; `:restoreDefaults` is the other case,
  // discarding an operator's fork so the row goes back to the shipped values
  // while the drafts still hold the fork. Left unseeded the fields show values
  // the row no longer has, and the next Save writes the discarded fork back over
  // them (#741, first seen on the location type blade in #710, where restore
  // finally sat beside a field whose value restore changes).
  //
  // It lives here rather than as a call each page remembers to make because the
  // slot is the only shared thing that knows an editor is open: "seed the drafts
  // from the row" is one concept with two triggers, and a page that binds the
  // seeder gets both.
  reseed: () => void;
  // Register an extra saver a panel contributes to the blade's Save (e.g. the
  // Fields panel flushing its staged field values). Contributors run before the
  // bound primary save, so they target the entity's current name before a rename;
  // a contributor that throws aborts the save and keeps the blade in edit mode.
  // Returns an unregister function for onCleanup.
  // `unsaved` says whether it holds something not stored, which counts toward
  // `dirty`, so leaving asks about it (#4404).
  onSave: (saver: (step: Step) => Promise<void>, unsaved?: () => boolean) => () => void;
  destructive: () => BladeDestructive | undefined;
  secondary: () => BladeSecondary[];
  primary: () => BladePrimary | undefined;
  // The lock (human copy: an official row). A button a caller has no permission
  // for is not a lock: the page leaves it unbound, so it is not drawn. A string
  // reason greys the Edit / Delete pair in their usual spots, both carrying it
  // as a tooltip, overriding every live slot; an object greys only the sides
  // it names, each with its own reason, leaving the other side's live binding
  // in place. Null (or an unbound lock) is today's behavior exactly. Detail
  // blades only: never bind `locked` beside `primary` (a create blade under a
  // lock renders a dead form); BladeStack warns once in dev on the composition.
  locked: () => BladeLock;
  bind: (h: {
    editable?: () => boolean;
    valid?: () => boolean;
    // Do the drafts differ from the row as it stands (see `dirty` above).
    dirty?: () => boolean;
    // Each request of a save goes through step, so a partial one is told as such.
    save?: (step: Step) => Promise<void>;
    cancel?: () => void;
    // Fill this body's draft signals from the row as it stands. Bound, the slot
    // runs it on entering edit (so the body needs no effect of its own) and
    // again whenever the body calls `reseed`. Unbound, nothing changes: a blade
    // that seeds with its own effect on `editing` behaves exactly as before.
    seed?: () => void;
    destructive?: () => BladeDestructive | undefined;
    secondary?: () => BladeSecondary[];
    primary?: () => BladePrimary | undefined;
    locked?: () => BladeLock;
  }) => void;
};

export function createEditSlot(): BladeEdit {
  const [editing, setEditing] = createSignal(false, { ownedWrite: true });
  const [saving, setSaving] = createSignal(false, { ownedWrite: true });
  const [saveError, setSaveError] = createSignal<string | null>(null, { ownedWrite: true });
  // bind runs in a body's setup, an owned scope, so the write is owned.
  const [bound, setBound] = createSignal(false, { ownedWrite: true });
  let handler: { save: (step: Step) => Promise<void>; cancel: () => void } = { save: async () => {}, cancel: () => {} };
  let editablePred: () => boolean = () => false;
  let validPred: () => boolean = () => true;
  let dirtyPred: () => boolean = () => false;
  const typed = createDrawerDraft();
  // A save refused after its host left the page is still reported (#4180).
  const gone = whenGone();
  // out stays true while a save the person walked away from is unanswered.
  const [out, setOut] = createSignal(false, { ownedWrite: true });
  const slow = createSlow(out);
  let attempt = 0;
  let destructivePred: () => BladeDestructive | undefined = () => undefined;
  let secondaryPred: () => BladeSecondary[] = () => [];
  let primaryPred: () => BladePrimary | undefined = () => undefined;
  let lockedPred: () => BladeLock = () => null;
  let seedFn: () => void = () => {};
  // Extra savers panels contribute (the fields panel, etc.), flushed before the
  // primary save.
  const contributors = new Set<(step: Step) => Promise<void>>();
  const held = new Set<() => boolean>();
  return {
    // Not while a save left behind is out: editing would change what it sends.
    editable: () => bound() && editablePred() && !(out() && !saving()),
    slow,
    editing,
    saving,
    valid: () => validPred(),
    saveError,
    dirty: () => (editing() && (dirtyPred() || typed.chosen() || [...held].some((u) => u()))) || typed.dirty(),
    watch: typed.watch,
    // Seed BEFORE the edit controls render, so they mount holding the row's
    // values rather than being filled a tick later.
    begin: () => {
      // A link that opens a page in edit mode opens it to read (#4252).
      if (readOnly()) return;
      setSaveError(null);
      seedFn();
      setEditing(true);
    },
    reseed: () => seedFn(),
    cancel: () => {
      // The save is out: there is nothing left to take back (#4180). Once it
      // is slow the person may walk away, and the drafts wait for its answer.
      if (saving() && !slow()) return;
      typed.clear();
      if (saving()) {
        attempt++;
        setSaving(false);
      } else handler.cancel();
      setSaveError(null);
      setEditing(false);
    },
    save: async () => {
      const mine = ++attempt;
      const sentAt = Date.now();
      const walkedAway = () => mine !== attempt || gone();
      setSaving(true);
      setOut(true);
      setSaveError(null);
      const run = createSaveRun();
      try {
        // The one panel that saves beside the form is the properties panel.
        for (const contribute of [...contributors]) await contribute((write, part = "the properties") => run.step(write, part));
        await handler.save(run.step);
        if (walkedAway() && Date.now() - sentAt >= saveWait.ms) savedLate();
        if (mine === attempt) {
          typed.clear();
          setEditing(false);
        }
      } catch (e) {
        if (mine === attempt) setSaveError(run.why(e));
        if (walkedAway()) notSaved("Your change was not saved.", e, run.landed());
        throw e;
      } finally {
        if (mine === attempt) setSaving(false);
        else if (!gone()) handler.cancel();
        setOut(false);
      }
    },
    onSave: (saver, unsaved) => {
      contributors.add(saver);
      if (unsaved) held.add(unsaved);
      return () => {
        contributors.delete(saver);
        if (unsaved) held.delete(unsaved);
      };
    },
    destructive: () => (bound() ? destructivePred() : undefined),
    secondary: () => (bound() ? secondaryPred() : []),
    primary: () => (bound() ? primaryPred() : undefined),
    locked: () => (bound() ? lockedPred() : null),
    bind: (h) => {
      // A body that supplies a saver is editable (unless it gates with `editable`);
      // one that only registers a destructive / secondary action is not.
      editablePred = h.editable ?? (() => !!h.save);
      validPred = h.valid ?? (() => true);
      dirtyPred = h.dirty ?? (() => false);
      handler = { save: h.save ?? (async () => {}), cancel: h.cancel ?? (() => {}) };
      destructivePred = h.destructive ?? (() => undefined);
      secondaryPred = h.secondary ?? (() => []);
      primaryPred = h.primary ?? (() => undefined);
      lockedPred = h.locked ?? (() => null);
      seedFn = h.seed ?? (() => {});
      setBound(true);
    },
  };
}

export const BladeEditContext: Context<BladeEdit | null> = createContext<BladeEdit | null>(null);

export function useBladeEdit(): BladeEdit {
  const e = useContext(BladeEditContext) ?? undefined;
  if (!e) throw new Error("useBladeEdit called outside a BladeEditContext provider");
  return e;
}
