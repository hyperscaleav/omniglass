import { createSignal } from "solid-js";
import { query } from "@solidjs/router";
import { api, getToken, setToken, clearToken, throughGate } from "../api/client";
import { pagePerson, share, signOut } from "./session_gate";

// The impersonation client: an admin views/acts as another user. The server
// mints a bearer token; we swap it in for the current session (remembering the
// real admin token to restore on stop) and drive a persistent acting-as banner.
// The server is the authority: it enforces the escalation guard, view-as
// read-only, and the dual-actor audit; this only manages the token swap and hint.
const REAL_TOKEN_KEY = "og-token-real";
const META_KEY = "og-impersonating";
const REAL_USER_KEY = "og-user-real";

export type ActingAs = { target: string; mode: "view_as" | "act_as" };

function readMeta(): ActingAs | null {
  const raw = localStorage.getItem(META_KEY);
  if (!raw) return null;
  try {
    return JSON.parse(raw) as ActingAs;
  } catch {
    return null;
  }
}

const [actingAs, setActingAs] = createSignal<ActingAs | null>(readMeta());

// actingAs is the reactive acting-as state (null when not impersonating).
export { actingAs };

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
}

// stopImpersonating ends the session server-side and restores the real admin
// token, then reboots so the app returns to the admin's own view.
export async function stopImpersonating(): Promise<void> {
  // Ended on purpose: a read refused meanwhile opens no sign-in box.
  const real = localStorage.getItem(REAL_TOKEN_KEY);
  await signOut(async () => {
    await throughGate(() => api.POST("/auth/me:stopImpersonation", {})).catch(() => undefined);
    return true;
  });
  const admin = localStorage.getItem(REAL_USER_KEY);
  if (admin) share(admin);
  if (real) setToken(real);
  else clearToken();
  forgetImpersonation();
  // Same as impersonate(): the user changed back, so drop every cached query
  // rather than show the impersonated user's rows during the re-read.
  query.clear();
  // Reboot to Home so the admin's own sidebar and access rebuild from scratch.
  reboot();
}

// forgetImpersonation drops the acting-as state, with the token it stood on gone.
export function forgetImpersonation(): void {
  localStorage.removeItem(REAL_TOKEN_KEY);
  localStorage.removeItem(META_KEY);
  localStorage.removeItem(REAL_USER_KEY);
  setActingAs(null);
}

// reboot does a full page reload to Home, so the whole app re-initializes with the
// current token: the sidebar, route guard, and every query rebuild from the new
// identity. Home is the base route (`/web`). Split out so both starting and stopping
// impersonation reboot identically.
function reboot(): void {
  window.location.assign("/web");
}
