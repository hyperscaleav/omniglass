// The session gate (#4194, ADR-4194): whose page this is, and what the page may
// do once that person's session has ended.
//
// A page belongs to the person /auth/me named when it loaded. When the server
// refuses that session, the gate shuts: the sign-in box (SignInBox) opens over
// the page and every request the page makes waits here. A request that saves
// nothing is sent again once the same person is back, so the page never sees the
// refusal; an answer that lands meanwhile waits too, so nothing new is drawn.
// The gate opens only for the person it shut on. For anyone else, and for anyone
// who cannot be shown to be that person, it never opens: the page loads fresh.
//
// It holds no timers and knows no routes. The transport (api/client.ts) asks it
// about each request, lib/auth.ts tells it who signed in, and the few things
// that move on a timer (lib/read.ts, lib/live.ts, lib/clock.ts) stop with it.
import { createSignal } from "solid-js";

// proven: the id names one human. It does not for the guest (every visitor is
// the same guest), an impersonated user, an agent, or a token not yet checked.
export type Person = { id: string; proven: boolean };

// in: a session is live, or none has been seen yet. leaving: the person asked to
// sign out and the server has not said it did. asking: the gate is shut and the
// box is open. out: signed out on purpose.
type Phase = "in" | "leaving" | "asking" | "out";

const USER_KEY = "og-user";

let person: Person | null = null;
let phase: Phase = "in";
// How many times the session has changed under this page. A request carries the
// turn it was sent on, so a refusal of an old session never shuts a new one out.
let turn = 0;
let back = Promise.resolve();
let release = () => {};
let signingOut: Promise<boolean> | undefined;
// A save that was under way when the gate shut would carry on by itself once it
// opens, its first reads answered at last. Nothing is saved until the person who
// signed in asks for it, so two things hold a write back (unasked). untouched:
// nobody has pressed anything since. stepping: a call left over from before has
// just answered, and what is sent now is its next step, whatever was pressed.
let untouched = false;
let stepping: symbol | undefined;
const calls = new Set<symbol>();
const leftOver = new Set<symbol>();
const holders = new Set<(held: boolean) => void>();
const [signInNeeded, setSignInNeeded] = createSignal(false, { ownedWrite: true });

// signInNeeded follows the gate on screen; pageHeld answers now, for a timer or
// a request, which cannot wait for the signal to settle.
export { signInNeeded };
export const pageHeld = () => phase === "asking";
export const gateTurn = () => turn;
export const pagePerson = () => person;
export const unasked = () => untouched || stepping !== undefined;

// signedInAgain resolves once the gate is open: at once when it is not shut.
export const signedInAgain = (): Promise<void> => back;

// onHold calls fn as the gate shuts and opens, before anything else can run.
export function onHold(fn: (held: boolean) => void): () => void {
  holders.add(fn);
  return () => void holders.delete(fn);
}

function hold(held: boolean) {
  for (const fn of [...holders]) fn(held);
  setSignInNeeded(held);
}

function shut() {
  phase = "asking";
  back = new Promise((r) => (release = r));
  hold(true);
}

// meet notes who /auth/me says is signed in, and answers whether the page may
// go on. It may not when the page is somebody else's.
export function meet(id: string, proven: boolean): boolean {
  if (person && person.id !== id) return false;
  person = { id, proven };
  if (phase === "out") phase = "in";
  share(id);
  return true;
}

// welcome settles a sign-in. False means this may not be the person the page
// belongs to: the gate stays shut and the caller loads the page fresh.
export function welcome(id: string, proven: boolean): boolean {
  share(id);
  if (person && !(person.id === id && person.proven && proven)) return false;
  person = { id, proven };
  turn++;
  return true;
}

// reopen lets the page go on, once welcome said yes and who is signed in is set.
export function reopen(): void {
  const wasShut = phase === "asking";
  phase = "in";
  if (!wasShut) return;
  untouched = true;
  for (const c of calls) leftOver.add(c);
  hold(false);
  release();
}

// callStarted counts a call in, and returns what counts it out. The next step of a
// left-over call is left over too. A step is taken as soon as the one before it
// answers, so before any timer runs.
export function callStarted(): () => void {
  const call = Symbol();
  calls.add(call);
  if (stepping) leftOver.add(call);
  return () => {
    calls.delete(call);
    if (!leftOver.delete(call)) return;
    stepping = call;
    setTimeout(() => {
      if (stepping === call) stepping = undefined;
    });
  };
}

// A press is a task of its own, so every step due before it has been taken.
function pressed() {
  untouched = false;
  stepping = undefined;
}
for (const t of ["pointerdown", "keydown", "click"]) window.addEventListener(t, pressed, true);

// refused says what a 401 means for a request sent on turn `at`: "again" once
// the same person is back, or "over" when nobody is signed in here to ask for.
export async function refused(at: number): Promise<"again" | "over"> {
  if (signingOut) await signingOut;
  if (!person || phase === "out") return "over";
  if (at === turn) {
    // They asked to sign out and were not told it worked. It had.
    if (phase === "leaving") {
      signedOut();
      return "over";
    }
    if (phase === "in") shut();
  }
  await back;
  return "again";
}

// stillIn notes an answer the session was let in for: a sign-out that did not
// finish did not land either.
export function stillIn(at: number): void {
  if (phase === "leaving" && !signingOut && at === turn) phase = "in";
}

export function signedOut(): void {
  phase = "out";
  turn++;
}

// signOut runs the sign-out request, which answers whether the server said the
// session is over. Refusals that land meanwhile wait for that answer.
export async function signOut(ask: () => Promise<boolean>): Promise<boolean> {
  phase = "leaving";
  signingOut = ask().catch(() => false);
  const over = await signingOut;
  signingOut = undefined;
  if (over) signedOut();
  else turn++;
  return over;
}

// share tells this browser's other tabs who is signed in: they hold the same
// cookie (and the same stored token), so another person's page must not stay up in
// one of them.
export function share(id: string) {
  if (localStorage.getItem(USER_KEY) !== id) localStorage.setItem(USER_KEY, id);
}

// loadFresh throws this page away. It never resolves, so nothing after it runs.
export function loadFresh(to?: string): Promise<never> {
  noQuestion();
  if (to === undefined) window.location.reload();
  else window.location.assign(to);
  return new Promise<never>(() => {});
}

// The page's own "discard your changes?" question must not stop a fresh load.
// The window runs its beforeunload listeners in the order they were added, so
// this one is added as the module loads, before any page is drawn.
let goingFresh = false;
export function noQuestion(): void {
  goingFresh = true;
}
window.addEventListener("beforeunload", (e) => {
  if (goingFresh) e.stopImmediatePropagation();
});

// watchOtherTabs loads the page fresh when somebody else signs in in another
// tab, or when Back brings a page out of the browser's memory shut or not the
// signed-in person's. The app calls it once (index.tsx).
export function watchOtherTabs(fresh: () => void = () => void loadFresh()): () => void {
  const notOurs = (id: string | null) => !!person && phase !== "out" && id !== null && id !== person.id;
  const onStorage = (e: StorageEvent) => {
    if (e.key === USER_KEY && notOurs(e.newValue)) fresh();
  };
  const onShow = (e: PageTransitionEvent) => {
    if (e.persisted && (pageHeld() || notOurs(localStorage.getItem(USER_KEY)))) fresh();
  };
  window.addEventListener("storage", onStorage);
  window.addEventListener("pageshow", onShow);
  return () => {
    window.removeEventListener("storage", onStorage);
    window.removeEventListener("pageshow", onShow);
  };
}

// resetGate puts the gate back to a page nobody has signed in to (tests). What
// was waiting is left waiting, so it cannot run into the next test.
export function resetGate(): void {
  if (phase === "asking") hold(false);
  person = null;
  phase = "in";
  signingOut = undefined;
  back = Promise.resolve();
  calls.clear();
  leftOver.clear();
  pressed();
  goingFresh = false;
}
