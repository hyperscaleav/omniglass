import { query } from "@solidjs/router";
import { api, sendRaw, getToken, setToken, clearToken, throughGate, orMessage, NoAnswerError, RedirectedAnswer } from "../api/client";
import { actingAs, dismissEnded, forgetImpersonation } from "./impersonation";
import { noteTyping } from "./lost_typing";
import { noteReadOnly } from "./read_only";
import { gateTurn, loadFresh, meet, onHold, pageHeld, pagePerson, reopen, sharedUser, signOut, signedOut, startSignIn, welcome } from "./session_gate";
import { listOf } from "./format";
import { revalidated, setRead, useRead } from "./read";
import { SHARED_LISTS, SHARED_LIST_READS } from "./shared_lists.gen";

// Auth for the SPA. Authentication is an httpOnly session cookie set by
// POST /auth/login; GET /auth/me resolves the user (200) or rejects (401).
// The SPA never sees the token: it logs in with a username and password, and the
// cookie rides on every request (the client sends credentials).

export type Me = {
  user: { id: string; kind: string };
  person?: { username: string; email?: string; label?: string; must_change_password?: boolean; has_avatar?: boolean };
  machine?: { name: string };
  permissions: string[];
  // The permissions held on an all-scope grant: what reaches fleet-wide config
  // (event rules), which a grant bounded to a location or system never does.
  fleet_permissions?: string[];
  grants: { role: string; scope_kind: string; scope_id?: string }[];
  // True when the session can change nothing, its own profile included: the
  // guest login, or a View as session. The server refuses each write; the console
  // greys the buttons that would send one (lib/read_only).
  read_only?: boolean;
  // Set when an agent's token is acting for the user.
  agent?: string;
};

// namesOne says whether this answer's user id names one human: not a machine user,
// whose token several people may hold, nor the guest, who is every visitor at once,
// nor an agent, nor somebody being impersonated.
const namesOne = (me: Me) => me.user.kind === "person" && !me.read_only && !me.agent && !actingAs();

// ownToken says whether the stored token is the user's own. An impersonation
// token answers /auth/me with the same id as its target's own token, but no list
// of the target's credentials holds it, so no row there is the current one. Each
// token is asked about once.
let asked: { token: string; own: Promise<boolean> } | undefined;
function ownToken(ask: <T>(f: () => Promise<T>) => Promise<T> = (f) => f()): Promise<boolean> {
  const token = getToken();
  if (!token) return Promise.resolve(true);
  if (asked?.token !== token) {
    const own = ask(() => api.GET("/auth/me/sessions")).then(
      ({ data }) => (data?.sessions ?? []).some((s) => s.current),
      () => {
        asked = undefined;
        return false;
      },
    );
    asked = { token, own };
  }
  return asked.own;
}

// settled keeps the answer the page already has when a new one says the same, so
// a refresh, or signing in again, redraws nothing built from who is signed in.
// Every answer passes here, so this is where the read-only rule hears of it.
let known: Me | undefined;
function settled(me: Me): Me {
  noteReadOnly(!!me.read_only);
  if (!known || JSON.stringify(known) !== JSON.stringify(me)) known = me;
  return known;
}

async function readMe(): Promise<Me | null> {
  const at = gateTurn();
  const { data, error, response } = await api.GET("/auth/me");
  // Who was signed in changed while this was out: ask again.
  if (at !== gateTurn()) return readMe();
  if (response.status === 401) {
    noteReadOnly(false);
    return null;
  }
  if (error) throw error;
  const me = data as Me;
  const proven = namesOne(me);
  if (!meet(me.user.id, proven && !getToken())) {
    noteTyping();
    return loadFresh();
  }
  if (proven && getToken()) void ownToken().then((own) => own && gateTurn() === at && meet(me.user.id, true));
  return settled(me);
}

// The impersonation ends with its token, which the refused request cleared. A check
// of a token that is waiting at the gate is asked again by whoever signs in.
onHold((held) => {
  if (held) asked = undefined;
  if (held && !getToken()) forgetImpersonation();
});

// The "auth/me" name is a prefix of the person's other reads (sessions, rules,
// notifications), so a revalidate of meQuery.key reads them again too.
export const meQuery = query(readMe, "auth/me");

// useMe is the source of truth for "am I authenticated". A 401 resolves to null
// (a normal anonymous outcome, not a retry target).
export function useMe() {
  return useRead(meQuery, undefined, { staleTime: 30_000, retry: false });
}

// refused: the server said no, so whoever was signed in before still is.
export type SignInResult = { ok: true } | { ok: false; message: string; refused?: boolean };
export const NOT_REACHED = "Could not reach the server.";

// arrive settles a sign-in the server accepted: it reads who that was, and only
// then lets the page go on. The page the first person left (or is still open
// under the sign-in box) is kept only for that same person, by user id; anyone
// else, and anyone who cannot be shown to be them, gets it loaded fresh, at
// `next` when the sign-in page names one. The answer is in the cache BEFORE the
// caller navigates, so the auth guard sees the user on the first attempt.
async function arrive(next?: string): Promise<SignInResult> {
  const { data, response } = await throughGate(() => api.GET("/auth/me"));
  // Whose token is stored by now is the caller's to say: it may be another tab's.
  if (response.status === 401 && getToken()) {
    return { ok: false, message: "That token is not valid.", refused: true };
  }
  if (!data) return { ok: false, message: NOT_REACHED };
  const me = data as Me;
  const proven = namesOne(me) && (await ownToken(throughGate));
  await settle(me, proven, next);
  return { ok: true };
}

// settle lets the page go on as me, or loads it fresh for anyone else.
async function settle(me: Me, proven: boolean, next?: string): Promise<void> {
  if (!welcome(me.user.id, proven)) return loadFresh(next);
  setRead(meQuery, [], settled(me));
  reopen();
  await revalidated(meQuery.key);
}

// signingIn stops this browser's other tabs before a sign-in goes out. They hear
// who it was from arrive, and go on if it was refused or got no answer. Once the
// server has set a new cookie (accepted) and who it is cannot be read, they stay
// stopped.
async function signingIn(attempt: (accepted: () => void) => Promise<SignInResult>, offered?: string): Promise<SignInResult> {
  const others = startSignIn({ read: getToken, write: (t) => (t ? setToken(t) : clearToken()) }, offered);
  dismissEnded();
  let cookie = false;
  const accepted = () => {
    cookie = true;
    others.accepted();
  };
  try {
    const r = await attempt(accepted);
    if (r.ok) others.accepted();
    else if (r.refused) others.refused();
    else if (!cookie) others.unanswered();
    return r;
  } catch (e) {
    if (!cookie) others.unanswered();
    throw e;
  }
}

// rejoin gives a stopped page back when another tab says its own person is signed
// in, if the server says so too. Nobody else is signing in here meanwhile: that
// would have taken the news back. No answer leaves the page stopped.
let rejoining: Promise<void> | undefined;
export function rejoin(): Promise<void> {
  return (rejoining ??= comeBack().catch(() => {}).finally(() => (rejoining = undefined)));
}
async function comeBack(): Promise<void> {
  const { data } = await throughGate(() => api.GET("/auth/me"));
  if (!data) return;
  const me = data as Me;
  const proven = namesOne(me) && (await ownToken(throughGate));
  if (!pageHeld() || sharedUser() !== pagePerson()?.id) return;
  await settle(me, proven);
}

// A redirected answer to a sign-in or a sign-out says nothing sure about who is
// signed in (#4398). redirected picks out that loss; unsure ones are asked.
const redirected = (e: unknown) => e instanceof NoAnswerError && e.cause instanceof RedirectedAnswer;
const unlessRedirected = (e: unknown) => {
  if (redirected(e)) return null;
  throw e;
};

// Only the token that was there as the sign-in went out: one stored since is
// another tab's.
function dropToken(stale: string) {
  if (getToken() !== stale) return;
  clearToken();
  forgetImpersonation();
}

// afterRedirect asks by the cookie alone who is signed in: a stored token would
// answer for itself. A redirect may hide a refusal, so only the person who tried
// counts: somebody else's cookie was there before.
async function afterRedirect(accepted: () => void, stale: string, tried: string, next?: string): Promise<SignInResult> {
  const who = await throughGate(() => sendRaw("/auth/me", { method: "GET", cookieOnly: true }));
  const named = who.ok ? ((await who.json()) as Me).person?.username : undefined;
  if (named !== tried) return { ok: false, message: NOT_REACHED };
  accepted();
  dropToken(stale);
  return arrive(next);
}

// useLogin posts a username and password to /auth/login. On success the server
// sets the session cookie; arrive then settles who that is.
export function useLogin() {
  return (username: string, password: string, next?: string): Promise<SignInResult> => signingIn(async (accepted) => {
    const stale = getToken();
    const sent = await throughGate(() => api.POST("/auth/login", { body: { username, password } })).catch(unlessRedirected);
    if (!sent) return afterRedirect(accepted, stale, username, next);
    const { error, response } = sent;
    if (response.status === 403) {
      // The password was correct but the account is disabled (a distinct 403).
      return { ok: false, message: "This account is disabled. Contact your administrator.", refused: true };
    }
    if (response.status === 401) {
      return { ok: false, message: "Invalid username or password.", refused: true };
    }
    if (error) {
      return { ok: false, message: NOT_REACHED };
    }
    accepted();
    // A stale bearer token would shadow the new session cookie. Only now: a
    // sign-in that failed leaves the other tabs' token where it was. A View as
    // or Act as ends with its token.
    dropToken(stale);
    return arrive(next);
  });
}

// The one account every guest signs in as (platformGuestUsername, iam.go).
const GUEST_USERNAME = "guest";

// useGuestLogin starts a guest session (#3226): POST /auth/guest, which the
// server answers only while guest sign-in is on, setting the session cookie
// as a password sign-in does.
export function useGuestLogin() {
  return (next?: string): Promise<SignInResult> => signingIn(async (accepted) => {
    const stale = getToken();
    // Only the answer's head is read: the cookie comes with it, so a sign-in
    // that gets no head has changed nothing.
    const response = await throughGate(() => sendRaw("/auth/guest", { method: "POST" })).catch(unlessRedirected);
    if (!response) return afterRedirect(accepted, stale, GUEST_USERNAME, next);
    if (response.status === 404) {
      return { ok: false, message: "Guest sign-in is off.", refused: true };
    }
    if (!response.ok) {
      return { ok: false, message: NOT_REACHED };
    }
    accepted();
    dropToken(stale);
    return arrive(next);
  });
}

// useTokenLogin stores a pasted bearer token (the optional token path) and
// validates it by reading /auth/me; a token that did not get in is not left behind.
export function useTokenLogin() {
  return (pasted: string, next?: string): Promise<SignInResult> => {
    const token = pasted.trim();
    // Only its own: one stored since is another tab's.
    const drop = () => {
      if (getToken() === token) clearToken();
    };
    return signingIn(async () => {
      setToken(token);
      try {
        const r = await arrive(next);
        if (!r.ok) drop();
        return r;
      } catch (e) {
        drop();
        throw e;
      }
    }, token);
  };
}

// dropUser forgets who was signed in, so the auth guard goes to the sign-in page.
export function dropUser(): void {
  if (!getToken()) forgetImpersonation();
  noteReadOnly(false);
  setRead(meQuery, [], null);
}

// leave takes the page to the sign-in page, for a person who is signed out.
export async function leave(): Promise<void> {
  signedOut();
  clearToken();
  dropUser();
  await revalidated(meQuery.key);
}

// The words for a sign-out the server did not confirm.
export const SIGN_OUT_UNFINISHED = { title: "Sign-out did not finish", body: "You may still be signed in. Try again." };

// useLogout posts /auth/logout (revoking the session, and any View as or Act as
// session the person started, and clearing the cookie).
// It answers true, with the cached user gone, only when the server said the
// session is over: its 204, or a 401 for one that already was. Anything else (no
// answer, an error) answers false and leaves the page as it is, to try again.
export function useLogout() {
  return async (): Promise<boolean> => {
    const over = await signOut(async () => {
      const sent = await throughGate(() => api.POST("/auth/logout")).catch((e: unknown) => {
        if (redirected(e)) return null;
        throw e;
      });
      if (sent && !sent.response.redirected) return sent.response.status === 204 || sent.response.status === 401;
      // Redirected: signed out only if the server says the cookie names nobody.
      // A logout never ends a stored token, so it is not asked with one.
      const response = await throughGate(() => sendRaw("/auth/me", { method: "GET", cookieOnly: true }));
      return response.status === 401;
    });
    if (over) await leave();
    return over;
  };
}

// useUpdateProfile patches the caller's own label (email is set by an
// administrator, not here), then invalidates /auth/me so the console reflects the
// change everywhere it is shown.
export function useUpdateProfile() {
  return orMessage(async (patch: { label?: string }): Promise<{ ok: true } | { ok: false; message: string }> => {
    const { error } = await api.PATCH("/auth/me", { body: patch });
    if (error) {
      return { ok: false, message: "Could not save your profile." };
    }
    await revalidated(meQuery.key);
    return { ok: true };
  });
}

// useChangePassword verifies the current password and sets a new one. A wrong
// current password is a 403, a too-short new one a 422; both map to a clear
// message.
export function useChangePassword() {
  return orMessage(async (current: string, next: string): Promise<{ ok: true } | { ok: false; message: string }> => {
    const { error, response } = await api.POST("/auth/me:changePassword", {
      body: { current_password: current, new_password: next },
    });
    if (response.status === 403) {
      return { ok: false, message: "Your current password is incorrect." };
    }
    if (response.status === 422) {
      return { ok: false, message: "New password must be at least 8 characters." };
    }
    if (error) {
      return { ok: false, message: "Could not change your password." };
    }
    // Refresh /auth/me so a cleared must_change_password flag releases the
    // force-change gate (and any other user state stays fresh).
    await revalidated(meQuery.key);
    return { ok: true };
  });
}

// Read a File as a base64 string (no data: prefix).
export function fileToBase64(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => {
      const s = String(reader.result);
      resolve(s.slice(s.indexOf(",") + 1));
    };
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(file);
  });
}

// setMyAvatar uploads a chosen image file as the caller's profile picture. The
// server normalizes it to a 256x256 JPEG; a bad or oversize image is a 422 whose
// detail surfaces to the operator.
export const setMyAvatar = orMessage(async (file: File): Promise<{ ok: boolean; message: string }> => {
  const image_base64 = await fileToBase64(file);
  const { error } = await api.POST("/auth/me:setAvatar", { body: { image_base64 } });
  return error ? { ok: false, message: (error as { detail?: string }).detail ?? "Upload failed." } : { ok: true, message: "" };
});

// removeMyAvatar clears the caller's profile picture (a no-op if none is set).
export const removeMyAvatar = orMessage(async (): Promise<{ ok: boolean; message: string }> => {
  const { error } = await api.POST("/auth/me:removeAvatar", {});
  return error ? { ok: false, message: "Remove failed." } : { ok: true, message: "" };
});

// fetchMyAvatar reads the caller's profile picture and returns it as a data URL,
// or null when there is no picture (a 404).
export async function fetchMyAvatar(): Promise<string | null> {
  const { data, error } = await api.GET("/auth/me/avatar", {});
  if (error || !data) return null;
  return `data:image/jpeg;base64,${data.image_base64}`;
}
export const myAvatarQuery = query(fetchMyAvatar, "auth/me/avatar");

// sensitiveResources mirror the server's set (internal/rbac/rbac.go): resources a
// bare single-token `*` wildcard does not reach, in both the direct match and the
// `:read` floor, so the viewer floor (`*:read`) cannot enumerate them. A literal
// grant, a `<resource>:*`, and owner's `>` still name them. `secret` is here so a
// field tech does not see the platform-credential directory (per-secret
// admin_sensitivity, enforced server-side, then fences individual rows).
// `platform` is here for a different reason: it is not a resource anyone reads, it
// is install-wide AUTHORITY (the right to write at the cascade's least-specific
// tier), and full-fleet reach must not confer it. `settings` is install
// configuration, and `notification_target` an egress destination holding a
// credential (#618). Keep this in sync with the Go set: the server's copy is what
// admits the request, and a console that disagrees either hides a control that
// works or offers one the server refuses.
const SENSITIVE_RESOURCES = new Set(["secret", "settings", "platform", "notification_target"]);

// A permission is a colon-delimited topic pattern, matched exactly like the server
// rbac core that authorizes the request: a literal matches itself, `*` matches
// exactly one token, and `>` matches one or more trailing tokens (and is last). A
// two-token pattern therefore cannot reach a three-token `:admin` permission, so
// sensitivity is a deeper token, not a special case. The action token may be a
// comma list ("create,update,delete"), which expands to one pattern per action; a
// malformed permission (an empty token) is dropped so it cannot widen access.
function permPatterns(perms: string[]): string[][] {
  const out: string[][] = [];
  for (const perm of perms) {
    const segs = perm.split(":");
    if (segs.some((s) => s === "")) continue; // malformed: grants nothing
    if (segs.length === 1) {
      if (segs[0] === ">") out.push([">"]);
      continue; // a bare resource has no action; it grants nothing
    }
    for (const raw of segs[1].split(",")) {
      const act = raw.trim();
      if (act) out.push([segs[0], act, ...segs.slice(2)]);
    }
  }
  return out;
}

// matchTopic mirrors the server's match: `>` covers the non-empty remainder, `*`
// covers a single token, a literal covers itself, and both must exhaust together.
// A bare `*` at the resource position does not reach a sensitive resource (the
// viewer floor cannot enumerate secrets).
function matchTopic(pat: string[], path: string[]): boolean {
  let i = 0;
  for (; i < pat.length; i++) {
    if (pat[i] === ">") return path.length - i >= 1;
    if (i >= path.length) return false;
    if (pat[i] === "*") {
      if (i === 0 && SENSITIVE_RESOURCES.has(path[0])) return false;
      continue;
    }
    if (pat[i] !== path[i]) return false;
  }
  return i === path.length;
}

// can reports whether the user's flattened permissions allow a permission,
// given as its tokens (e.g. can(me, "location", "read") or, for a sensitive tier,
// can(me, "audit", "read", "admin")). It mirrors the server's Allows, including
// the :read floor (holding any permission on a resource implies read on it, but
// only for a two-token read query, so the floor never reaches a `:admin` tier) and
// the sensitive-resource set (a bare `*` does not floor a sensitive resource, so a
// `*:read`-only viewer cannot read secrets), so the console hides exactly what the
// server would deny. A change to a shared list (a vendor, a product, a rule) counts
// only from a grant over everything (#4229), so it is judged on fleet_permissions.
// A UI hint only; the server is the authority.
export function can(me: Me | null | undefined, ...tokens: string[]): boolean {
  if (!me) return false;
  const wholeInstall = SHARED_LISTS.has(tokens[0]) && !SHARED_LIST_READS.has(tokens[1]);
  const pats = permPatterns(wholeInstall ? (me.fleet_permissions ?? []) : me.permissions);
  for (const pat of pats) if (matchTopic(pat, tokens)) return true;
  if (tokens.length === 2 && tokens[1] === "read") {
    const sensitive = SENSITIVE_RESOURCES.has(tokens[0]);
    for (const pat of pats) {
      if (pat.length > 0 && (pat[0] === ">" || pat[0] === tokens[0] || (pat[0] === "*" && !sensitive))) return true;
    }
  }
  return false;
}

// fleetView is the user as fleet-wide config sees it: only the
// permissions its all-scope grants carry. Pass it wherever a check takes a Me
// (can) to judge a fleet-wide resource on what the server will
// actually admit, since the gateway refuses such a write without an all-scope
// grant even when a bounded grant carries the permission.
export function fleetView(me: Me | null | undefined): Me | null {
  return me ? { ...me, permissions: me.fleet_permissions ?? [] } : null;
}

// canFleet is can() over fleetView: may the user do this to fleet-wide
// config (an event rule)?
export function canFleet(me: Me | null | undefined, ...tokens: string[]): boolean {
  return can(fleetView(me), ...tokens);
}

// A write at the `platform` tier, the cascade's least-specific rung, applies to the
// whole install, so the server gates it on `platform:<action>` on top of the
// resource permission: full-fleet SCOPE is reach, not install-wide authority.
// That right counts only from a grant over the whole install (ADR-4209), which is
// what canChangePlatform asks. It is the one check for it in the console.
export function canChangePlatform(me: Me | null | undefined, action: string): boolean {
  return canFleet(me, "platform", action);
}

// canAtPlatform is the pair for a platform variable or secret, whose resource
// permission must reach the whole install too: the check a console control writing
// at the tier gates on, so the console never offers a control the server refuses.
export function canAtPlatform(me: Me | null | undefined, resource: string, action: string): boolean {
  return canFleet(me, resource, action) && canChangePlatform(me, action);
}

// platformTierGap lists the permissions a user would need over the whole install
// for the given actions but does not hold there, counting only the actions it holds
// the resource permission for somewhere. Empty means nothing to explain: either it
// may do them all, or it holds no such permission and the control is absent for the
// ordinary reason.
export function platformTierGap(me: Me | null | undefined, resource: string, actions: string[]): string[] {
  const held = actions.filter((a) => can(me, resource, a));
  return [
    ...held.filter((a) => !canFleet(me, resource, a)).map((a) => `${resource}:${a}`),
    ...held.filter((a) => !canChangePlatform(me, a)).map((a) => `platform:${a}`),
  ];
}

// platformAuthorityHint is what a half-held user reads instead of meeting a
// 403: the tier's blast radius, then the permissions it is missing by name. `what`
// names the thing being written ("A variable"), `missing` comes from
// platformTierGap.
export function platformAuthorityHint(what: string, missing: string[]): string {
  return `${what} at the platform tier applies to the whole install, so writing one needs ${listOf(missing)} from a grant over the whole install.`;
}
