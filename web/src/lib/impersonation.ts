import { createSignal } from "solid-js";
import { query } from "@solidjs/router";
import { api, getToken, setToken, clearToken, throughGate, mayHaveLanded } from "../api/client";
import { NOBODY, closePage, loadFresh, pagePerson, share, signOut } from "./session_gate";

// The impersonation client: an admin views/acts as another user. The server
// mints a bearer token; we swap it in for the current session (remembering the
// real admin token to restore on stop) and drive a persistent acting-as banner.
// The server is the authority: it enforces the escalation guard, view-as
// read-only, and the dual-actor audit; this only manages the token swap and hint.
const REAL_TOKEN_KEY = "og-token-real";
const META_KEY = "og-impersonating";
const REAL_USER_KEY = "og-user-real";
const ENDED_KEY = "og-impersonation-ended";
const DRAWN_KEY = "og-drawn-as";

export type ActingAs = { target: string; mode: "view_as" | "act_as" };

function parseMeta(raw: string | null): ActingAs | null {
  if (!raw) return null;
  try {
    return JSON.parse(raw) as ActingAs;
  } catch {
    return null;
  }
}

const [actingAs, setActingAs] = createSignal<ActingAs | null>(parseMeta(localStorage.getItem(META_KEY)));

// actingAs is the reactive acting-as state (null when not impersonating).
export { actingAs };
// startedBy is the id of who started the session that is on.
export const startedBy = () => localStorage.getItem(REAL_USER_KEY);

// endedAs is the session the server ended under this tab's last page, until
// dismissed. Each tab notes in its own storage whom its page is drawn as, so all
// that were in the session say it, whichever was told, and a refresh does not.
const [endedAs, setEndedAs] = createSignal<ActingAs | null>(takeEnded());
function takeEnded(): ActingAs | null {
  const was = sessionStorage.getItem(DRAWN_KEY);
  const now = localStorage.getItem(META_KEY);
  if (now) sessionStorage.setItem(DRAWN_KEY, now);
  else sessionStorage.removeItem(DRAWN_KEY);
  return !now && was === localStorage.getItem(ENDED_KEY) ? parseMeta(was) : null;
}
export { endedAs };
export const dismissEnded = () => setEndedAs(null);

// impersonate starts a view-as / act-as session as the target user: it mints
// the token, saves the real admin token, swaps to the impersonation token, and
// refetches everything so the app renders as the target.
export const impersonate = async (
  id: string,
  targetName: string,
  mode: "view_as" | "act_as",
): Promise<{ ok: true } | { ok: false; message: string }> => {
  let reply;
  try {
    reply = await api.POST("/users/{id}:impersonate", { params: { path: { id } }, body: { mode } });
  } catch (e) {
    if (!mayHaveLanded(e)) throw e;
    // There is no token to act with, so nothing started for this page.
    return { ok: false, message: `The server could not be reached. ${mode === "view_as" ? "View as" : "Act as"} did not start. Try again.` };
  }
  const { data, error, response } = reply;
  if (error || !data?.token) {
    if (response.status === 403) return { ok: false, message: "You cannot impersonate this user (it exceeds your authority)." };
    if (response.status === 422) return { ok: false, message: "You cannot impersonate yourself." };
    return { ok: false, message: "Could not start impersonation." };
  }
  // This page is the admin's own: it sends nothing as the target.
  closePage();
  localStorage.removeItem(ENDED_KEY);
  localStorage.setItem(REAL_TOKEN_KEY, getToken());
  localStorage.setItem(REAL_USER_KEY, pagePerson()?.id ?? "");
  // This browser's other tabs send the same token from here on, so they hear first.
  share(id);
  setToken(data.token);
  const meta: ActingAs = { target: targetName, mode };
  localStorage.setItem(META_KEY, JSON.stringify(meta));
  setActingAs(meta);
  // Clear, not just revalidate: the user changed, so every cached read is
  // now the wrong user's. Revalidating would keep the stale data visible while
  // reading again (and keep it forever if the read is refused, e.g. impersonating
  // a no-grant user); clearing drops it so nothing cross-user can paint.
  query.clear();
  // The impersonation token is persisted, so a hard reload to Home reboots the app
  // as the target: the permission-driven sidebar rebuilds from the target's grants,
  // and the current route cannot linger on a page the target may not reach. The
  // acting-as banner survives the reload (it rehydrates from localStorage).
  reboot();
  return { ok: true };
};

// stopImpersonating ends the session server-side and restores the real admin
// token, then reboots so the app returns to the admin's own view. When the server
// did not say it ended, nothing changes here: the page stays as the target, and the
// caller tells the person so they can try again.
export async function stopImpersonating(): Promise<{ ok: true } | { ok: false; message: string }> {
  const back = wayBack();
  // Ended on purpose: a read refused meanwhile opens no sign-in box.
  const ended = await signOut(async () => {
    const { response } = await throughGate(() => api.POST("/auth/me:stopImpersonation", {}));
    // 204: ended now. 401: it had ended already. 403: the token names no session.
    return [204, 401, 403].includes(response.status);
  });
  if (!ended) return { ok: false, message: "The session may still be open. Try again." };
  back();
  return { ok: true };
}

// pageOver is the app's answer to a session the server says has ended (api/client.ts):
// it leaves a notice for this browser's next pages and goes back to the admin's own view.
export function pageOver(refused: string): void {
  const was = localStorage.getItem(META_KEY);
  if (was) localStorage.setItem(ENDED_KEY, was);
  wayBack(refused)();
}

// wayBack notes the admin's own token and user, and returns what puts them back in
// place of the session's token and loads the console fresh at Home. The page sends
// nothing in between. When another tab has already swapped the token, its work stands.
function wayBack(token = getToken()): () => void {
  const real = localStorage.getItem(REAL_TOKEN_KEY);
  const admin = localStorage.getItem(REAL_USER_KEY);
  return () => {
    closePage();
    if ([token, ""].includes(getToken())) {
      // The other tabs hear before the token changes under them.
      share(admin || NOBODY);
      if (real) setToken(real);
      else clearToken();
      forgetImpersonation();
    }
    // Same as impersonate(): the user changed back, so drop every cached query
    // rather than show the impersonated user's rows during the re-read.
    query.clear();
    // Reboot to Home so the admin's own sidebar and access rebuild from scratch.
    reboot();
  };
}

// forgetImpersonation drops the acting-as state, with the token it stood on gone.
export function forgetImpersonation(): void {
  localStorage.removeItem(REAL_TOKEN_KEY);
  localStorage.removeItem(META_KEY);
  localStorage.removeItem(REAL_USER_KEY);
  setActingAs(null);
  setEndedAs(null);
}

// reboot does a full page reload to Home, so the whole app re-initializes with the
// current token: the sidebar, route guard, and every query rebuild from the new
// identity. Home is the base route (`/web`). Split out so both starting and stopping
// impersonation reboot identically. The page is over, so nothing asks to stay on it.
function reboot(): void {
  // Back can bring this page out of the browser's memory: it is over, so load it.
  window.addEventListener("pageshow", (e) => e.persisted && void loadFresh());
  void loadFresh("/web");
}
