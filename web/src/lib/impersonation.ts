import { createSignal } from "solid-js";
import { query } from "@solidjs/router";
import { api, getToken, setToken, clearToken, setActing, closePage, endingOnPurpose } from "../api/client";

// The impersonation client: an admin views/acts as another user. The server
// mints a bearer token; we swap it in for the current session (remembering the
// real admin token to restore on stop) and drive a persistent acting-as banner.
// The server is the authority: it enforces the escalation guard, view-as
// read-only, and the dual-actor audit; this only manages the token swap and hint.
const REAL_TOKEN_KEY = "og-token-real";
const ENDED_KEY = "og-impersonation-ended";

export type ActingAs = { target: string; mode: "view_as" | "act_as" };

function parseMeta(raw: string | null): ActingAs | null {
  if (!raw) return null;
  try {
    return JSON.parse(raw) as ActingAs;
  } catch {
    return null;
  }
}

const [actingAs, setActingAs] = createSignal<ActingAs | null>(parseMeta(localStorage.getItem("og-impersonating")));

// actingAs is the reactive acting-as state (null when not impersonating).
export { actingAs };

// endedAs is the session the server ended under the last page, until dismissed. It
// is read once, off this tab's own storage, so a refresh does not say it again.
const [endedAs, setEndedAs] = createSignal<ActingAs | null>(takeEnded());
function takeEnded(): ActingAs | null {
  const raw = sessionStorage.getItem(ENDED_KEY);
  sessionStorage.removeItem(ENDED_KEY);
  return parseMeta(raw);
}
export { endedAs };
export const dismissEnded = () => setEndedAs(null);

// impersonate starts a view-as / act-as session as the target user: it mints
// the token, saves the real admin token, swaps to the impersonation token, and
// refetches everything so the app renders as the target.
export async function impersonate(
  id: string,
  targetName: string,
  mode: "view_as" | "act_as",
): Promise<{ ok: true } | { ok: false; message: string }> {
  const { data, error, response } = await api.POST("/users/{id}:impersonate", {
    params: { path: { id } },
    body: { mode },
  });
  if (error || !data?.token) {
    if (response.status === 403) return { ok: false, message: "You cannot impersonate this user (it exceeds your authority)." };
    if (response.status === 422) return { ok: false, message: "You cannot impersonate yourself." };
    return { ok: false, message: "Could not start impersonation." };
  }
  // This page is the admin's own: it sends nothing as the target.
  closePage();
  localStorage.setItem(REAL_TOKEN_KEY, getToken());
  setToken(data.token);
  const meta: ActingAs = { target: targetName, mode };
  setActing(JSON.stringify(meta));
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
}

// stopImpersonating ends the session server-side and restores the real admin
// token, then reboots so the app returns to the admin's own view. When the server
// did not say it ended, nothing changes here: the page stays as the target, and the
// caller tells the person so they can try again.
export async function stopImpersonating(): Promise<{ ok: true } | { ok: false; message: string }> {
  const token = getToken();
  const status = await endingOnPurpose(() => api.POST("/auth/me:stopImpersonation", {})).then(
    ({ response }) => response.status,
    () => 0,
  );
  // 204: ended now. 401: it had ended already. 403: the token names no session.
  if (![204, 401, 403].includes(status)) {
    return { ok: false, message: "The session may still be open. Try again." };
  }
  backToOwnView(token);
  return { ok: true };
}

// backToOwnView puts the admin's own token back in place of the one given and
// loads the console fresh at Home. The page sends nothing in between. When another
// tab has already swapped the token, its work stands.
function backToOwnView(token: string): void {
  closePage();
  if (getToken() === token) {
    const real = localStorage.getItem(REAL_TOKEN_KEY);
    if (real) setToken(real);
    else clearToken();
    forgetImpersonation();
  }
  // Same as impersonate(): the user changed back, so drop every cached query
  // rather than show the impersonated user's rows during the re-read.
  query.clear();
  // Reboot to Home so the admin's own sidebar and access rebuild from scratch.
  reboot();
}

// forgetImpersonation drops the acting-as state, with the token it stood on gone.
export function forgetImpersonation(): void {
  localStorage.removeItem(REAL_TOKEN_KEY);
  setActing(null);
  setActingAs(null);
  setEndedAs(null);
}

// pageOver is the app's answer to a page the client has closed (api/client.ts): a
// session the server says has ended leaves its notice for the next page and goes
// back to the admin's own view; a change another tab made only needs a fresh page.
export function pageOver(refused: string | null): void {
  if (refused === null) return reboot();
  const was = actingAs();
  if (was) sessionStorage.setItem(ENDED_KEY, JSON.stringify(was));
  backToOwnView(refused);
}

// reboot does a full page reload to Home, so the whole app re-initializes with the
// current token: the sidebar, route guard, and every query rebuild from the new
// identity. Home is the base route (`/web`). Split out so both starting and stopping
// impersonation reboot identically.
function reboot(): void {
  window.location.assign("/web");
}
