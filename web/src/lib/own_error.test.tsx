import { describe, it, expect, vi, beforeEach } from "vitest";
import { renderHook } from "../testing/render";
import { useGuestLogin, useLogin, useLogout } from "./auth";
import { api, NoAnswerError } from "../api/client";
import { marked } from "../testing/server";

// An error is Omniglass's own only as a JSON problem answer (#4398, #4462).
const bodies = {
  "a problem answer": (status: number) => new Response(JSON.stringify(marked({ status, detail: "no" }, "ErrorModel")), { status, headers: { "Content-Type": "application/problem+json" } }),
  "a web page": (status: number) => new Response("<html>no</html>", { status, headers: { "Content-Type": "text/html" } }),
  "nothing": (status: number) => new Response(null, { status, headers: { "Content-Length": "0" } }),
  "other JSON": (status: number) => new Response(JSON.stringify({ status, message: "no" }), { status, headers: { "Content-Type": "application/json" } }),
} as const;
const STATUSES = [400, 401, 403, 404, 405, 409, 413, 422, 429, 500, 503];

const who = (username: string) => {
  const me = { user: { id: "p1", kind: "person" }, person: { username }, permissions: [], grants: [] };
  return new Response(JSON.stringify(marked(me)), { status: 200, headers: { "Content-Type": "application/json" } });
};
// server answers one path, and names who is signed in on /auth/me.
const server = (path: string, answer: () => Response, signedIn = "dev") =>
  vi.spyOn(globalThis, "fetch").mockImplementation((input) => {
    const url = (input as Request).url;
    return Promise.resolve(url.endsWith(path) ? answer() : who(signedIn));
  });
const sentOn = (r: Response) => {
  Object.defineProperty(r, "redirected", { value: true });
  return r;
};

beforeEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
});

describe.each(STATUSES)("an error answer of %i", (status) => {
  it("is the server's own as a problem answer", async () => {
    server("/vendors", () => bodies["a problem answer"](status));
    expect((await api.GET("/vendors")).response.status).toBe(status);
    server("/auth/me", () => bodies["a problem answer"](status));
    expect((await api.PATCH("/auth/me", { body: {} })).error).toMatchObject({ status });
    server("/auth/login", () => bodies["a problem answer"](status));
    const signIn = await renderHook(useLogin).result("viewer", "wrong");
    const words: Record<number, RegExp> = { 401: /Invalid username or password/, 403: /disabled/ };
    expect(signIn).toMatchObject({ ok: false, message: expect.stringMatching(words[status] ?? /could not (reach|be reached)/i) });
    server("/auth/guest", () => bodies["a problem answer"](status));
    const guest = await renderHook(useGuestLogin).result();
    expect(guest).toMatchObject({ ok: false, message: expect.stringMatching(status === 404 ? /Guest sign-in is off/ : /could not (reach|be reached)/i) });
    server("/auth/logout", () => bodies["a problem answer"](status));
    expect(await renderHook(useLogout).result()).toBe(status === 401);
  });

  it.each(["a web page", "nothing", "other JSON"] as const)("that is %s is a lost answer", async (body) => {
    server("/vendors", () => bodies[body](status));
    await expect(api.GET("/vendors")).rejects.toMatchObject({ mayHaveLanded: false });
    server("/auth/me", () => bodies[body](status));
    await expect(api.PATCH("/auth/me", { body: {} })).rejects.toBeInstanceOf(NoAnswerError);
    server("/auth/me", () => bodies[body](status));
    await expect(api.PATCH("/auth/me", { body: {} })).rejects.toMatchObject({ mayHaveLanded: true });
    // Nothing took them in: both sign-ins fail as a lost answer, and ask nothing.
    server("/auth/login", () => bodies[body](status));
    await expect(renderHook(useLogin).result("dev", "wrong")).rejects.toBeInstanceOf(NoAnswerError);
    server("/auth/guest", () => bodies[body](status));
    await expect(renderHook(useGuestLogin).result()).rejects.toBeInstanceOf(NoAnswerError);
    server("/auth/logout", () => bodies[body](status));
    expect(await renderHook(useLogout).result()).toBe(false);
  });
});

// A browser sent on by a 303 asks with a GET, which the server answers with a
// marked 405, or a 404: neither is its answer to the sign-in.
describe.each([
  ["an empty 405", () => bodies.nothing(405)],
  ["the server's own 405", () => bodies["a problem answer"](405)],
  ["the server's own 404", () => bodies["a problem answer"](404)],
])("a sign-in that was sent on to %s", (_, answer) => {
  it("does not sign dev in for a wrong password", async () => {
    server("/auth/login", () => sentOn(answer()));
    expect((await renderHook(useLogin).result("viewer", "wrong")).ok).toBe(false);
  });

  it("opens for a guest who is in", async () => {
    server("/auth/guest", () => sentOn(answer()), "guest");
    expect((await renderHook(useGuestLogin).result()).ok).toBe(true);
  });
});
