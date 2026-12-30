import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { marked, reply } from "../testing/server";

// A View as or Act as session belongs to the page as much as to the browser
// (#4251). When it ends, the page goes back to the person's own view and sends
// nothing more: not the refused request again, and nothing typed for one person
// under another's name. Each test loads the modules fresh, as a page load does.

const ENDED = { type: "urn:omniglass:impersonation-ended", title: "Impersonation ended", status: 401, detail: "This View as or Act as session has ended." };
const json = (body: unknown, status = 200) =>
  status >= 400 ? reply(body, status) : new Response(JSON.stringify(status < 300 ? marked(body) : body), { status, headers: { "Content-Type": "application/json" } });

let sent: { method: string; path: string; bearer: string | null }[];
let answer: (path: string, method: string) => Response | Promise<Response>;
let went: ReturnType<typeof vi.fn>;

// page loads the console's transport and impersonation as index.tsx wires them.
async function page() {
  vi.resetModules();
  const client = await import("../api/client");
  const imp = await import("./impersonation");
  // What index.tsx does when the person's own sign-in is over.
  const unauthorized = vi.fn(() => {
    client.clearToken();
    imp.forgetImpersonation();
  });
  client.setUnauthorizedHandler(unauthorized);
  client.setPageOverHandler(imp.pageOver);
  return { ...client, ...imp, unauthorized };
}
const as = (mode: "view_as" | "act_as", real = "") => {
  localStorage.setItem("og-token", "imp");
  localStorage.setItem("og-token-real", real);
  localStorage.setItem("og-impersonating", JSON.stringify({ target: "alice", mode }));
};
// settles says whether a call was answered; a page that is over never answers.
const settles = (p: Promise<unknown>) =>
  Promise.race([p.then(() => true, () => true), new Promise<boolean>((r) => setTimeout(() => r(false), 30))]);

beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  sent = [];
  answer = () => json({});
  went = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async (req: Request) => {
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    sent.push({ method: req.method, path, bearer: req.headers.get("Authorization") });
    return answer(path, req.method);
  }));
  const real = window.location;
  vi.stubGlobal("location", { origin: real.origin, href: real.href, pathname: real.pathname, search: "", assign: went });
  if (window.location.assign !== went) vi.spyOn(window, "location", "get").mockReturnValue({ ...real, assign: went } as never);
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
  sessionStorage.clear();
});

describe("a session the server says has ended", () => {
  it.each([
    ["a write", (p: Awaited<ReturnType<typeof page>>) => p.api.PATCH("/auth/me", { body: { label: "x" } })],
    ["a read", (p: Awaited<ReturnType<typeof page>>) => p.api.GET("/users")],
    ["the read of who is signed in", (p: Awaited<ReturnType<typeof page>>) => p.api.GET("/auth/me")],
    ["a stream", (p: Awaited<ReturnType<typeof page>>) => p.sendRaw("/views:watch", {})],
  ])("goes back to the person's own view on %s, once, and sends nothing again", async (_n, ask) => {
    as("act_as", "own");
    answer = () => json(ENDED, 401);
    const p = await page();
    expect(await settles(ask(p))).toBe(false);
    expect(await settles(p.api.POST("/users", { body: { username: "late" } as never }))).toBe(false);
    expect(sent).toHaveLength(1);
    expect(sent[0].bearer).toBe("Bearer imp");
    expect(went).toHaveBeenCalledExactlyOnceWith("/web");
    expect(p.unauthorized).not.toHaveBeenCalled();
    expect(localStorage.getItem("og-token")).toBe("own");
    expect(localStorage.getItem("og-impersonating")).toBeNull();
    expect(localStorage.getItem("og-token-real")).toBeNull();
  });

  it("clears the token of a person who signed in with a password", async () => {
    as("view_as");
    answer = () => json(ENDED, 401);
    const p = await page();
    await settles(p.api.GET("/users"));
    expect(localStorage.getItem("og-token")).toBeNull();
  });

  it("is said on the next page, once", async () => {
    as("view_as");
    answer = () => json(ENDED, 401);
    await settles((await page()).api.GET("/users"));
    const next = await page();
    expect(next.actingAs()).toBeNull();
    expect(next.endedAs()).toEqual({ target: "alice", mode: "view_as" });
    next.dismissEnded();
    (await import("solid-js")).flush();
    expect(next.endedAs()).toBeNull();
    expect((await page()).endedAs()).toBeNull();
  });

  it("is said by every tab that was in it, whichever one the server told", async () => {
    as("view_as");
    // Two tabs share localStorage; each has a sessionStorage of its own.
    const other = await page();
    const itsOwn = { ...sessionStorage };
    sessionStorage.clear();
    answer = () => json(ENDED, 401);
    await settles((await page()).api.GET("/users"));
    expect((await page()).endedAs()).toEqual({ target: "alice", mode: "view_as" });
    sessionStorage.clear();
    expect((await page()).endedAs()).toBeNull();
    Object.entries(itsOwn).forEach(([k, v]) => sessionStorage.setItem(k, v as string));
    expect(other.endedAs()).toBeNull();
    expect((await page()).endedAs()).toEqual({ target: "alice", mode: "view_as" });
  });

  it("is not said of a later one that was stopped", async () => {
    as("view_as");
    answer = () => json(ENDED, 401);
    await settles((await page()).api.GET("/users"));
    answer = (path) => (path.endsWith(":impersonate") ? json({ token: "imp" }, 201) : new Response(null, { status: 204 }));
    await (await page()).impersonate("u1", "alice", "view_as");
    await (await page()).stopImpersonating();
    expect((await page()).endedAs()).toBeNull();
  });

  it("is not what any other 401 is", async () => {
    as("view_as");
    answer = () => json({ status: 401, detail: "unauthenticated" }, 401);
    const p = await page();
    expect((await p.api.GET("/users")).response.status).toBe(401);
    expect(p.unauthorized).toHaveBeenCalledOnce();
    expect(went).not.toHaveBeenCalled();
  });
});

describe("another tab", () => {
  const OWN = "u-admin";
  const ALICE = "u-alice";
  it.each([
    ["ended one", "imp", ALICE, OWN, "own"],
    ["started one", "own", OWN, ALICE, "imp"],
  ])("%s: this page sends nothing under the new token, and loads fresh", async (_n, token, mine, theirs, next) => {
    if (token === "imp") as("act_as", "own");
    else localStorage.setItem("og-token", token);
    const p = await page();
    const gate = await import("./session_gate");
    const fresh = vi.fn();
    const stop = gate.watchOtherTabs({ fresh });
    gate.meet(mine, false);
    await p.api.GET("/users");
    // What the other tab leaves behind, in the order it writes it.
    localStorage.setItem("og-user", theirs);
    localStorage.setItem("og-token", next);
    expect(await settles(p.api.PATCH("/auth/me", { body: { label: "x" } }))).toBe(false);
    expect(sent.map((r) => r.method)).toEqual(["GET"]);
    expect(fresh).toHaveBeenCalled();
    stop();
  });

  it("is told whose page it is before the token goes back", async () => {
    as("view_as", "own");
    localStorage.setItem("og-user-real", OWN);
    localStorage.setItem("og-user", ALICE);
    answer = () => json(ENDED, 401);
    const p = await page();
    const wrote = vi.spyOn(Storage.prototype, "setItem");
    await settles(p.api.GET("/users"));
    const keys = wrote.mock.calls.map(([k]) => k).filter((k) => k !== "og-impersonation-ended");
    expect(keys).toEqual(["og-user", "og-token"]);
    expect(localStorage.getItem("og-user")).toBe(OWN);
  });

  it("already put a newer token back: it is left alone", async () => {
    as("view_as");
    const p = await page();
    answer = () => { localStorage.setItem("og-token", "newer"); return json(ENDED, 401); };
    await settles(p.api.GET("/users"));
    expect(localStorage.getItem("og-token")).toBe("newer");
    expect(went).toHaveBeenCalledOnce();
  });
});

describe("Stop", () => {
  it.each([
    ["ended it", () => new Response(null, { status: 204 })],
    ["says it had ended", () => json(ENDED, 401)],
  ])("goes back to the person's own view when the server %s", async (_n, stop) => {
    as("act_as", "own");
    answer = stop;
    const p = await page();
    expect(await p.stopImpersonating()).toEqual({ ok: true });
    expect(p.unauthorized).not.toHaveBeenCalled();
    expect(localStorage.getItem("og-token")).toBe("own");
    expect(went).toHaveBeenCalledExactlyOnceWith("/web");
    expect((await page()).endedAs()).toBeNull();
  });

  it.each([
    ["answers an error", () => json({ status: 500 }, 500)],
    ["cannot be reached", () => Promise.reject(new TypeError("down"))],
  ])("keeps the session and says so when the server %s", async (_n, stop) => {
    as("view_as", "own");
    answer = stop;
    const p = await page();
    expect(await p.stopImpersonating()).toMatchObject({ ok: false });
    expect(localStorage.getItem("og-token")).toBe("imp");
    expect(p.actingAs()).toEqual({ target: "alice", mode: "view_as" });
    expect(went).not.toHaveBeenCalled();
    // It can be tried again.
    answer = () => new Response(null, { status: 204 });
    expect(await p.stopImpersonating()).toEqual({ ok: true });
  });
});

describe("starting one", () => {
  it("swaps the token and sends nothing more from the person's own page", async () => {
    localStorage.setItem("og-token", "own");
    answer = () => json({ token: "imp" }, 201);
    const p = await page();
    expect(await p.impersonate("u1", "alice", "view_as")).toEqual({ ok: true });
    expect(await settles(p.api.GET("/users"))).toBe(false);
    expect(sent).toHaveLength(1);
    expect(localStorage.getItem("og-token")).toBe("imp");
    expect(localStorage.getItem("og-token-real")).toBe("own");
    expect((await page()).actingAs()).toEqual({ target: "alice", mode: "view_as" });
  });
});

// Another tab loads fresh the moment it hears, so what it says about why must be
// stored before (#4254).
describe("what the other tabs are told first", () => {
  it.each(["view_as", "act_as"] as const)("is stored before they hear of %s", async (mode) => {
    localStorage.setItem("og-token", "own");
    answer = () => json({ token: "imp" }, 201);
    const p = await page();
    const writes: string[] = [];
    const set = Storage.prototype.setItem;
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(function (this: Storage, k: string, v: string) {
      writes.push(k);
      set.call(this, k, v);
    });
    await p.impersonate("u1", "alice", mode);
    expect(writes.indexOf("og-started-as")).toBeGreaterThanOrEqual(0);
    expect(writes.indexOf("og-started-as")).toBeLessThan(writes.indexOf("og-user"));
    expect(JSON.parse(localStorage.getItem("og-started-as")!)).toMatchObject({ as: "u1", mode });
  });

  // A stop is not a place to delete it: tabs are loading then, and Chromium
  // crashed them now and then when it was. A real sign-in is where it goes.
  it.each(["a sign-in", "leaving for single sign-on"])("is forgotten at %s", async (how) => {
    localStorage.setItem("og-token", "own");
    answer = () => json({ token: "imp" }, 201);
    const p = await page();
    await p.impersonate("u1", "alice", "act_as");
    const gate = await import("./session_gate");
    if (how === "a sign-in") gate.startSignIn({ read: () => "", write: () => {} });
    else gate.leavingToSignIn();
    expect(localStorage.getItem("og-started-as")).toBeNull();
  });
});

describe("signing out", () => {
  it("sends the session's token, forgets it, and is not told the session ended", async () => {
    as("view_as", "own");
    const p = await page();
    const { useLogout } = await import("./auth");
    // A read refused while the sign-out is out is the sign-out's own doing.
    let release: () => void = () => {};
    answer = (path) => (path === "/auth/logout" ? new Promise((r) => (release = () => r(new Response(null, { status: 204 })))) : json(ENDED, 401));
    const out = useLogout()();
    expect(await settles(p.api.GET("/users"))).toBe(false);
    release();
    await out;
    expect(sent[0]).toEqual({ method: "POST", path: "/auth/logout", bearer: "Bearer imp" });
    for (const k of ["og-token", "og-token-real", "og-impersonating"]) expect(localStorage.getItem(k)).toBeNull();
    expect(p.actingAs()).toBeNull();
    expect(went).not.toHaveBeenCalled();
  });
});
