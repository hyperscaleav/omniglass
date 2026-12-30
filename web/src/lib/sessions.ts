import { query } from "@solidjs/router";
import { api, throughGate, orMessage, NoAnswerError } from "../api/client";
import { leave } from "./auth";
import { signOut } from "./session_gate";
import { keyPrefix, revalidated, useRead } from "./read";
import { describeError } from "./format";

// Self-service sessions for the SPA (issue #172). A session or token is a bearer
// credential the caller owns; the server returns only non-secret metadata (never the
// token). A bounded expiry is a web-login "session", a null expiry a non-expiring
// CLI/API "token"; exactly one row is the current request's own credential.

export type Session = {
  id: string;
  kind: "session" | "token";
  prefix: string;
  description?: string;
  user_agent?: string;
  client_ip?: string;
  created_at: string;
  last_used_at?: string;
  expires_at?: string;
  current: boolean;
};

async function listSessions(): Promise<Session[]> {
  const { data, error } = await api.GET("/auth/me/sessions");
  if (error) throw error;
  return (data?.sessions ?? []) as Session[];
}

export const sessionsQuery = query(listSessions, "auth/me/sessions");

// createSelfToken mints one of the caller's own API tokens (a required description, an
// optional ttl in days) and returns the secret ONCE. The caller shows it (copyable) and
// revalidates sessionsQuery.key so the new token appears in the list.
export async function createSelfToken(
  description: string,
  ttlDays?: number,
): Promise<{ ok: true; token: string; prefix: string; expires_at: string } | { ok: false; message: string }> {
  const body: { description: string; ttl_days?: number } = { description };
  if (ttlDays) body.ttl_days = ttlDays;
  const { data, error } = await api.POST("/auth/me/tokens", { body });
  if (error || !data) return { ok: false, message: describeError(error) };
  return { ok: true, token: data.token, prefix: data.prefix, expires_at: data.expires_at };
}

// useSessions lists the caller's own active sessions and tokens, newest first.
export function useSessions() {
  return useRead(sessionsQuery);
}

// useRevokeSession revokes one of the caller's own sessions, then invalidates the
// list. Revoking the CURRENT one is signing out on purpose, so it goes to the
// sign-in page; revoking another leaves the current user untouched. A 404 means
// the row was already gone (revoked elsewhere), which is not an error to the user.
export function useRevokeSession() {
  return orMessage(async (s: Pick<Session, "id" | "current">): Promise<{ ok: true } | { ok: false; message: string }> => {
    const revoke = async () => {
      const { error, response } = await api.POST("/auth/me/sessions/{id}:revoke", { params: { path: { id: s.id } } });
      return !error || response.status === 404 || (s.current && response.status === 401);
    };
    // signOut reads a lost answer as "not signed out" and drops why, so it is
    // kept here: the revoke may have worked (#4436).
    let lost: NoAnswerError | undefined;
    const ask = () =>
      throughGate(revoke).catch((e: unknown) => {
        if (e instanceof NoAnswerError) lost = e;
        throw e;
      });
    const done = s.current ? await signOut(ask) : await revoke();
    if (!done) return { ok: false, message: lost?.detail ?? "Could not revoke that session." };
    if (s.current) await leave();
    else await revalidated(sessionsQuery.key);
    return { ok: true };
  });
}

// useRevokeAllSelfSessions bulk-revokes all of the caller's own sessions OR all its
// tokens (by purpose), then invalidates the list. The server always keeps the credential
// making the request, so this never signs the caller out; the two purposes never cross.
// Returns the count ended so the caller can report it.
export function useRevokeAllSelfSessions() {
  return orMessage(async (purpose: "session" | "token"): Promise<{ ok: true; revoked: number } | { ok: false; message: string }> => {
    const { data, error } = await api.POST("/auth/me/sessions:revokeAll", { body: { purpose } });
    if (error) {
      return { ok: false, message: purpose === "session" ? "Could not revoke your sessions." : "Could not revoke your tokens." };
    }
    await revalidated(sessionsQuery.key);
    return { ok: true, revoked: data?.revoked ?? 0 };
  });
}

// The admin session surface (issue #172, slice 2): view and revoke ANOTHER
// user's sessions from the Users blade. Gated by user:revoke-session; the
// server bounds every read and revoke to the target user and never leaks the
// secret. current is always false in this view (there is no "this request's own
// session" when looking at someone else), so every row reads as "Revoke".

async function listUserSessions(id: string): Promise<Session[]> {
  const { data, error } = await api.GET("/users/{id}/sessions", { params: { path: { id } } });
  if (error) throw error;
  return (data?.sessions ?? []) as Session[];
}

// Named under "users", the same prefix as lib/users.ts's USERS_KEY (not imported
// from there: users.ts reads this file).
export const userSessionsQuery = query(listUserSessions, "users/sessions");

// useUserSessions lists a target user's active sessions and tokens, newest
// first. The `enabled` guard lets the caller withhold the fetch until it holds the
// capability, so a viewer never fires a request the server would 403.
export function useUserSessions(id: string, enabled: () => boolean = () => true) {
  return useRead(userSessionsQuery, () => enabled() && ([id] as const));
}

// useRevokeUserSession revokes one of a target user's sessions by id, then
// invalidates that user's session list. A 404 means the row was already gone
// (revoked elsewhere), which is not an error to the operator.
export function useRevokeUserSession(id: string) {
  return orMessage(async (sid: string): Promise<{ ok: true } | { ok: false; message: string }> => {
    const { error, response } = await api.POST("/users/{id}/sessions/{sid}:revoke", { params: { path: { id, sid } } });
    if (error && response.status !== 404) {
      return { ok: false, message: "Could not revoke that session." };
    }
    await revalidated(keyPrefix(userSessionsQuery, id));
    return { ok: true };
  });
}

// useRevokeAllUserSessions bulk-revokes every one of a target's sessions OR every
// one of its tokens (by purpose) in a single admin action, then invalidates that
// user's session list. Returns the count ended so the caller can report it. The
// server bounds the revoke to the target and never crosses purpose.
export function useRevokeAllUserSessions(id: string) {
  return orMessage(async (purpose: "session" | "token"): Promise<{ ok: true; revoked: number } | { ok: false; message: string }> => {
    const { data, error } = await api.POST("/users/{id}/sessions:revokeAll", { params: { path: { id } }, body: { purpose } });
    if (error) {
      return { ok: false, message: purpose === "session" ? "Could not revoke the sessions." : "Could not revoke the tokens." };
    }
    await revalidated(keyPrefix(userSessionsQuery, id));
    return { ok: true, revoked: data?.revoked ?? 0 };
  });
}
