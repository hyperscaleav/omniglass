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
// It knows no routes. The transport (api/client.ts) asks it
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

// Who is signed in in this browser, for its other tabs: a user id, or NOBODY from
// a sign-out, or the start of a sign-in, until somebody has been read back.
const USER_KEY = "og-user";
export const NOBODY = "";
// The sign-ins still out in any tab, with who was signed in before the first of
// them, and the last one to end with nothing changed (startSignIn).
const ATTEMPT_KEY = "og-attempt";
const UNCHANGED_KEY = "og-unchanged";
const STARTED_KEY = "og-started-as";

let person: Person | null = null;
let phase: Phase = "in";
// How many times the session has changed under this page. A request carries the
// turn it was sent on, so a refusal of an old session never shuts a new one out.
let turn = 0;
// Shut on another tab's word alone: the server has refused this page nothing.
let onWord = false;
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

function shut(word = false) {
  if (phase === "asking") return;
  onWord = word;
  phase = "asking";
  place = depthNow();
  back = new Promise((r) => (release = r));
  hold(true);
}

// meet notes who /auth/me says is signed in, and answers whether the page may
// go on. It may not when the page is somebody else's.
export function meet(id: string, proven: boolean): boolean {
  if (person && person.id !== id) return false;
  // A page that was already going has no news of its own: another tab may know better.
  const news = !person || phase === "out" || sharedUser() === null;
  person = { id, proven };
  if (phase === "out") phase = "in";
  if (news) share(id);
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
  goBackToPlace();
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
    onWord = false;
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
  // A sign-in still out must not bring back who was here before.
  localStorage.removeItem(ATTEMPT_KEY);
  share(NOBODY);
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

// A closed page was drawn for one user and its requests would go out as another:
// its View as or Act as session is over, or one is starting. It sends nothing more
// and waits to be loaded fresh.
let closed = false;
export const pageClosed = () => closed;
export const closePage = () => void (closed = true);

// leftOnPurpose says whether the person ended this session themselves (Stop, Sign
// out), waiting for the answer to one that is out. Its refusals are not news.
export const leftOnPurpose = async (): Promise<boolean> => (signingOut ? await signingOut : phase === "out");

// share tells this browser's other tabs who is signed in: they hold the same
// cookie (and the same stored token), so another person's page must not stay up in
// one of them.
export const sharedUser = () => localStorage.getItem(USER_KEY);
export function share(id: string) {
  if (sharedUser() !== id) localStorage.setItem(USER_KEY, id);
}

// A View as or Act as, as the tab that starts it tells the others: who started
// it, on whom, and which. It is stored before share, so a tab that hears the new
// user can read it, whatever else is still on its way.
export type Started = { by: string; as: string; mode: "view_as" | "act_as" };
export const announce = (s: Started) => localStorage.setItem(STARTED_KEY, JSON.stringify(s));
export const startedAs = () => JSON.parse(localStorage.getItem(STARTED_KEY) ?? "null") as Started | null;

// startSignIn stops the other tabs before a sign-in goes out: its cookie would be
// theirs before anybody had read whose it is. What it returns ends it. accepted:
// the server took it, so nothing from before comes back. refused: it said no.
// unanswered: nothing came back, so nothing changed. Once the last sign-in out
// ends one of those two ways the tabs are put back: after a refusal they ask the
// server who they are, after no answer they go on without it. The stored token is
// put back as it was before the first of them, unless one none of them offered
// has been stored since. A sign-in that never ends (its tab closed) leaves them
// stopped.
type Token = { read: () => string; write: (token: string) => void };
export function startSignIn(token: Token, offered?: string): { accepted: () => void; refused: () => void; unanswered: () => void } {
  const before = sharedUser();
  const id = `${Date.now()}.${Math.random()}`;
  const out = before ? { was: before, token: token.read(), tried: [], open: [] } : attempts();
  // Whoever the tabs are next, it is not by an earlier View as or Act as.
  localStorage.removeItem(STARTED_KEY);
  if (out) keep({ ...out, tried: offered ? [...out.tried, offered] : out.tried, open: [...out.open, id] });
  share(NOBODY);
  // ended takes this one off the list, and answers what was there if it was the last.
  const ended = () => {
    const now = attempts();
    if (!now?.open.includes(id)) return null;
    const left = { ...now, open: now.open.filter((o) => o !== id) };
    keep(left);
    if (left.open.length || sharedUser() !== NOBODY) return null;
    localStorage.removeItem(ATTEMPT_KEY);
    return left;
  };
  // restore puts the earlier token back and the tabs' user with it. False means
  // somebody else's token is there now, and it stays.
  const restore = (last: Attempts) => {
    const now = token.read();
    // No token is what a refused one leaves; an offered one is one nobody took.
    const ours = !now || last.tried.includes(now);
    if (ours && now !== last.token) token.write(last.token);
    share(last.was);
    return ours || now === last.token;
  };
  return {
    accepted: () => localStorage.removeItem(ATTEMPT_KEY),
    refused: () => {
      const last = ended();
      if (last) restore(last);
    },
    unanswered: () => {
      const last = ended();
      // Over another token the tabs ask the server, and do not take our word.
      if (last && restore(last)) localStorage.setItem(UNCHANGED_KEY, id);
    },
  };
}
type Attempts = { was: string; token: string; tried: string[]; open: string[] };
const attempts = () => JSON.parse(localStorage.getItem(ATTEMPT_KEY) ?? "null") as Attempts | null;
const keep = (a: Attempts) => localStorage.setItem(ATTEMPT_KEY, JSON.stringify(a));

// leavingToSignIn stops the other tabs as the page leaves for single sign-on. A
// sign-in still out must not bring them back: the cookie may be somebody else's.
export function leavingToSignIn(): void {
  localStorage.removeItem(ATTEMPT_KEY);
  localStorage.removeItem(STARTED_KEY);
  share(NOBODY);
}

// What the page does when another tab's news is that it is somebody else's
// (fresh), or its own person's again (same). The app sets them (index.tsx).
type Tabs = { fresh: () => void; same: () => void };
const alone: Tabs = { fresh: () => void loadFresh(), same: () => {} };
let tabs = alone;

// heed acts on who is signed in, as the other tabs last wrote it. The transport
// calls it before each request. It fails closed: with nobody known the gate is
// shut, and only the same person, read back from the server, opens it.
export function heed(): void {
  const id = sharedUser();
  if (!person || phase === "out" || id === null || id === person.id) return;
  if (id !== NOBODY) {
    shut(true);
    tabs.fresh();
  } else if (phase === "in") shut(true);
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
  // The box says that what was typed is still here.
  else if (pageHeld() && person?.proven) e.preventDefault();
});

// Back and Forward do nothing under the box. The browser has moved by the time it
// says so, so this moves it back to the entry the page was on, by the depth the
// router stamps on each one. It is added before the router's own listener, which
// never hears of it: no page changes, and no page asks about its unsaved typing.
let place: number | undefined;
const depthNow = () => (window.history.state as { _depth?: number } | null)?._depth;
window.addEventListener("popstate", (e) => {
  if (!pageHeld()) return;
  e.stopImmediatePropagation();
  goBackToPlace();
});
let checking: ReturnType<typeof setTimeout> | undefined;
function goBackToPlace() {
  clearTimeout(checking);
  if (place === undefined) return;
  // An entry with no depth is from before the router started, so it is further back.
  const away = place - (depthNow() ?? place - 1);
  if (!away) return;
  window.history.go(away);
  // The browser drops a move when several are asked for at once: look again.
  checking = setTimeout(() => pageHeld() && goBackToPlace(), 250);
}

// watchOtherTabs follows who the other tabs say is signed in: the page stops when
// somebody signs out in one of them, loads fresh for somebody else, and goes on for
// the same person, or when a sign-in there got no answer. A page that Back brings out of the browser's memory shut loads
// fresh. The app calls it once (index.tsx).
export function watchOtherTabs(on: Partial<Tabs>): () => void {
  tabs = { ...alone, ...on };
  const onStorage = (e: StorageEvent) => {
    if (e.key === UNCHANGED_KEY) {
      if (onWord && pageHeld() && sharedUser() === person?.id) reopen();
      return;
    }
    if (e.key !== USER_KEY) return;
    if (pageHeld() && person && sharedUser() === person.id) tabs.same();
    else heed();
  };
  const onShow = (e: PageTransitionEvent) => {
    if (!e.persisted) return;
    if (pageHeld()) tabs.fresh();
    else heed();
  };
  window.addEventListener("storage", onStorage);
  window.addEventListener("pageshow", onShow);
  return () => {
    tabs = alone;
    window.removeEventListener("storage", onStorage);
    window.removeEventListener("pageshow", onShow);
  };
}

// resetGate puts the gate back to a page nobody has signed in to (tests). What
// was waiting is left waiting, so it cannot run into the next test.
export function resetGate(): void {
  if (phase === "asking") hold(false);
  clearTimeout(checking);
  person = null;
  phase = "in";
  signingOut = undefined;
  closed = false;
  back = Promise.resolve();
  calls.clear();
  leftOver.clear();
  pressed();
  goingFresh = false;
}
