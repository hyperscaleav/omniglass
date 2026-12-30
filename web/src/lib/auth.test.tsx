import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook } from "../testing/render";
import { useLogin, useTokenLogin, useLogout, useUpdateProfile, useChangePassword, can, dropUser, type Me, useGuestLogin } from "./auth";
import { noteReadOnly, readOnly } from "./read_only";
import { getToken, setToken } from "../api/client";
import { marked, reply } from "../testing/server";

// can() is a pure UI hint over the flattened permissions. The server joins a
// resource's actions into one string ("create,update,delete"), so can() must
// split the list, not compare it whole.
describe("can", () => {
  const me = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, permissions, grants: [] });
  it("matches an action inside a comma-joined permission", () => {
    expect(can(me(["location:create,update,delete"]), "location", "update")).toBe(true);
    expect(can(me(["location:create,update,delete"]), "location", "delete")).toBe(true);
    expect(can(me(["location:create"]), "location", "update")).toBe(false);
  });
  it("honors the wildcard and the read floor", () => {
    expect(can(me(["*:*"]), "location", "delete")).toBe(true);
    expect(can(me(["location:create"]), "location", "read")).toBe(true);
    expect(can(me(["alarm:ack,snooze"]), "location", "update")).toBe(false);
  });
  // Topic-pattern parity with the server rbac core: `>` is the whole-fleet tail
  // (owner), `*` matches exactly one token, and a two-token pattern cannot reach a
  // three-token `:admin` permission. Regression: owner's only grant is `>`, and a
  // splitting matcher left every gated nav tab hidden for the owner.
  it("treats `>` as the whole-fleet superuser (owner)", () => {
    expect(can(me([">"]), "user", "read")).toBe(true);
    expect(can(me([">"]), "role", "read")).toBe(true);
    expect(can(me([">"]), "audit", "read", "admin")).toBe(true);
    expect(can(me([">"]), "anything", "delete")).toBe(true);
  });
  it("matches `*` as exactly one token, so a 2-token pattern misses a 3-token :admin", () => {
    // A resource:action holder can read that resource (floor) but not reach an :admin tier.
    expect(can(me(["*:read"]), "location", "read")).toBe(true);
    expect(can(me(["*:read"]), "audit", "read", "admin")).toBe(false);
    expect(can(me(["user:*"]), "user", "delete")).toBe(true);
    expect(can(me(["user:*"]), "user", "delete", "admin")).toBe(false);
  });
  it("resolves an explicit :admin tier and its read floor", () => {
    expect(can(me(["audit:read:admin"]), "audit", "read", "admin")).toBe(true);
    expect(can(me(["audit:read:admin"]), "audit", "read")).toBe(true); // via the read floor
    expect(can(me(["audit:read:admin"]), "audit", "delete", "admin")).toBe(false);
  });
  it("drops a malformed permission (grants nothing)", () => {
    expect(can(me([":read"]), "location", "read")).toBe(false);
    expect(can(me(["location:"]), "location", "read")).toBe(false);
  });
  // `platform` is in the sensitive set on the server (internal/rbac/rbac.go): it is
  // install-wide AUTHORITY, not fleet reach, so a bare resource wildcard must not
  // name it. The console mirrors that set, or it would offer the tier controls to a
  // user the server refuses.
  it("keeps a bare resource wildcard away from the install-wide platform permission", () => {
    expect(can(me(["*:update"]), "platform", "update")).toBe(false);
    expect(can(me(["*:*"]), "platform", "create")).toBe(false);
    expect(can(me(["*:read"]), "platform", "read")).toBe(false);
    expect(can(me(["platform:update"]), "platform", "update")).toBe(true);
    expect(can(me(["platform:*"]), "platform", "delete")).toBe(true);
    expect(can(me([">"]), "platform", "update")).toBe(true);
  });
});

// The auth hooks are the unit under test; fetch is the seam we fake, so these
// assert the request shape (no stale bearer rides along) and the localStorage
// side effects without a server.
function jsonResponse(body: unknown, status = 200): Response {
  const payload = body === null ? null : JSON.stringify(status < 300 ? marked(body) : body);
  return status >= 400 ? reply(body, status) : new Response(payload, { status, headers: { "Content-Type": "application/json" } });
}

const me = { user: { id: "p1", kind: "person" }, permissions: [], grants: [] };

// A gateway may answer a sign-in or a sign-out with a redirect (#4398). A 307
// carries the write through; a 303 asks something else in its place. Neither
// says who is signed in, so the console asks.
describe("a redirected sign-in or sign-out", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
  });
  const sentOn = (body: unknown, status: number) => {
    const r = jsonResponse(body, status);
    Object.defineProperty(r, "redirected", { value: true });
    return r;
  };
  const named = (username: string, read_only?: boolean) => ({ ...me, person: { username }, read_only });
  const server = (path: string, answer: () => Response, signedIn: boolean, who: object = named("dev")) =>
    vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
      const url = (input as Request).url;
      if (url.endsWith(path)) return Promise.resolve(answer());
      if (url.endsWith("/auth/me")) return Promise.resolve(signedIn ? jsonResponse(who, 200) : jsonResponse({ status: 401 }, 401));
      return Promise.resolve(jsonResponse({}, 404));
    });

  for (const [how, answer] of [["a 307 to the real 204", () => sentOn(null, 204)], ["a 303 to some other answer", () => sentOn({ ok: true }, 200)]] as const) {
    it(`signs in after ${how} when the server says who`, async () => {
      server("/auth/login", answer, true);
      expect((await renderHook(useLogin).result("dev", "dev")).ok).toBe(true);
    });

    it(`does not sign in after ${how} when the server names nobody`, async () => {
      server("/auth/login", answer, false);
      expect((await renderHook(useLogin).result("dev", "dev")).ok).toBe(false);
    });

    it(`says signed out after ${how} only when the server does`, async () => {
      server("/auth/logout", answer, false);
      expect(await renderHook(useLogout).result()).toBe(true);
      vi.restoreAllMocks();
      server("/auth/logout", answer, true);
      expect(await renderHook(useLogout).result()).toBe(false);
    });
  }

  it("asks by the cookie alone, and keeps the stored token when the server names nobody", async () => {
    setToken("ogp_another_tabs");
    const sent: (string | null)[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
      const req = input as Request;
      if (req.url.endsWith("/auth/login")) return Promise.resolve(sentOn({ ok: true }, 200));
      sent.push(req.headers.get("Authorization"));
      // The token is good; there is no cookie.
      return Promise.resolve(req.headers.get("Authorization") ? jsonResponse(me, 200) : jsonResponse({ status: 401 }, 401));
    });
    expect((await renderHook(useLogin).result("dev", "dev")).ok).toBe(false);
    expect(sent).toEqual([null]);
    expect(getToken()).toBe("ogp_another_tabs");
  });

  // A logout ends the cookie's session, never a stored token, so only the
  // cookie says whether it went through.
  it("asks by the cookie alone after a redirected sign-out", async () => {
    for (const cookie of [false, true]) {
      setToken("ogp_mine");
      vi.restoreAllMocks();
      vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
        const req = input as Request;
        if (req.url.endsWith("/auth/logout")) return Promise.resolve(sentOn(null, 204));
        // The token outlives a logout; a dead one says nothing of the cookie.
        const byToken = !!req.headers.get("Authorization");
        return Promise.resolve(byToken !== cookie ? jsonResponse(me, 200) : jsonResponse({ status: 401 }, 401));
      });
      expect(await renderHook(useLogout).result()).toBe(!cookie);
    }
  });

  // A redirect may hide a refusal: only the person who tried counts.
  it("does not sign in as somebody else the cookie names", async () => {
    server("/auth/login", () => sentOn({ ok: true }, 200), true);
    expect(await renderHook(useLogin).result("viewer", "wrong")).toMatchObject({ ok: false, message: "Could not reach the server." });
  });

  it("signs a guest in after a redirect only when the cookie names the guest", async () => {
    server("/auth/guest", () => sentOn(null, 204), true);
    expect((await renderHook(useGuestLogin).result()).ok).toBe(false);
    vi.restoreAllMocks();
    server("/auth/guest", () => sentOn(null, 204), true, named("guest", true));
    expect((await renderHook(useGuestLogin).result()).ok).toBe(true);
  });

  it("still hears a wrong password through a 307", async () => {
    server("/auth/login", () => sentOn({ status: 401 }, 401), false);
    expect(await renderHook(useLogin).result("dev", "no")).toMatchObject({ ok: false, message: "Invalid username or password." });
  });
});

describe("auth hooks", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    localStorage.clear();
  });

  // The double-login regression: a stale token left in localStorage must be
  // dropped before the login POST, or it shadows the session cookie the server
  // is about to set and the first attempt 401s.
  it("useLogin drops a stale token before posting so it cannot shadow the cookie", async () => {
    setToken("ogp_stale_donotuse");
    const calls: { url: string; method: string; auth: string | null }[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
      const req = input as Request;
      calls.push({ url: req.url, method: req.method, auth: req.headers.get("Authorization") });
      if (req.url.endsWith("/auth/login")) return Promise.resolve(jsonResponse(null, 204));
      if (req.url.endsWith("/auth/me")) return Promise.resolve(jsonResponse(me, 200));
      return Promise.resolve(jsonResponse({}, 404));
    });

    const { result } = renderHook(useLogin);
    const res = await result("dev", "dev");

    expect(res.ok).toBe(true);
    expect(getToken()).toBe(""); // the stale token was cleared
    const login = calls.find((c) => c.url.endsWith("/auth/login"));
    expect(login?.auth).toBeNull(); // no stale bearer rode along to shadow the cookie
  });

  // The one place the console learns a session is read-only (#4252).
  it.each([true, false])("takes read_only %s from /auth/me, and forgets it with the session", async (is) => {
    noteReadOnly(!is);
    vi.spyOn(globalThis, "fetch").mockImplementation((input) =>
      Promise.resolve((input as Request).url.endsWith("/auth/me") ? jsonResponse({ ...me, read_only: is }, 200) : jsonResponse(null, 204)));
    await renderHook(useLogin).result("dev", "dev");
    expect(readOnly()).toBe(is);
    dropUser();
    expect(readOnly()).toBe(false);
  });

  it("useLogin reports a 401 as invalid credentials", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ detail: "bad" }, 401));
    const { result } = renderHook(useLogin);
    const res = await result("dev", "nope");
    expect(res).toMatchObject({ ok: false });
    expect((res as { message: string }).message).toMatch(/invalid/i);
  });

  // A disabled account (correct password) comes back as a distinct 403 so the
  // screen can explain it, rather than the generic "invalid credentials".
  it("useLogin reports a 403 as an explicitly disabled account", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ detail: "account disabled" }, 403));
    const { result } = renderHook(useLogin);
    const res = await result("dev", "correct-but-disabled");
    expect(res).toMatchObject({ ok: false });
    expect((res as { message: string }).message).toMatch(/disabled/i);
  });

  it("useTokenLogin stores a valid token and clears a rejected one", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse(me, 200));
    const ok = await renderHook(useTokenLogin).result("ogp_good_token");
    expect(ok.ok).toBe(true);
    expect(getToken()).toBe("ogp_good_token");

    vi.restoreAllMocks();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({}, 401));
    const bad = await renderHook(useTokenLogin).result("ogp_bad_token");
    expect(bad.ok).toBe(false);
    // Somebody is signed in by the first token: a refusal leaves it where it was.
    expect(getToken()).toBe("ogp_good_token");

    localStorage.clear();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({}, 401));
    await renderHook(useTokenLogin).result("ogp_bad_token");
    expect(getToken()).toBe(""); // a rejected token is not left behind
  });

  it("useLogout posts logout, drops the stored token", async () => {
    setToken("ogp_session_token");
    const calls: { url: string; method: string }[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
      const req = input as Request;
      calls.push({ url: req.url, method: req.method });
      return Promise.resolve(jsonResponse(null, 204));
    });

    await renderHook(useLogout).result();

    expect(calls.some((c) => c.url.endsWith("/auth/logout") && c.method === "POST")).toBe(true);
    expect(getToken()).toBe("");
  });

  it("useUpdateProfile PATCHes the label", async () => {
    let sent: { url: string; method: string; body: unknown } | null = null;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "PATCH") sent = { url: req.url, method: req.method, body: await req.clone().json() };
      return jsonResponse({ username: "ops", label: "Ops Lead", email: "ops@old.example" }, 200);
    });

    const res = await renderHook(useUpdateProfile).result({ label: "Ops Lead" });

    expect(res.ok).toBe(true);
    expect(sent!.url.endsWith("/auth/me")).toBe(true);
    expect(sent!.method).toBe("PATCH");
    expect(sent!.body).toMatchObject({ label: "Ops Lead" });
  });

  it("useUpdateProfile reports a server error", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ detail: "boom" }, 500));
    const res = await renderHook(useUpdateProfile).result({ label: "x" });
    expect(res).toMatchObject({ ok: false });
  });

  it("useChangePassword maps 204, 403, and 422 to clear outcomes", async () => {
    // Success.
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse(null, 204));
    expect((await renderHook(useChangePassword).result("old", "new-strong-pw")).ok).toBe(true);

    // Wrong current password.
    vi.restoreAllMocks();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ detail: "current password is incorrect" }, 403));
    const wrong = await renderHook(useChangePassword).result("bad", "new-strong-pw");
    expect(wrong).toMatchObject({ ok: false });
    expect((wrong as { message: string }).message).toMatch(/current password/i);

    // Too-short new password.
    vi.restoreAllMocks();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ detail: "validation" }, 422));
    const short = await renderHook(useChangePassword).result("old", "short");
    expect(short).toMatchObject({ ok: false });
    expect((short as { message: string }).message).toMatch(/8 characters/i);
  });
});
