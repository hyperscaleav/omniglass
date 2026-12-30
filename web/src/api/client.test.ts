import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { uuidFor } from "../lib/testids";
import { api, clearToken, setToken, setUnauthorizedHandler, writesOut, sendRaw } from "./client";
import { getCalcRule, previewDeleteOutpost } from "./api.gen";
import { describeError } from "../lib/format";
import { marked, reply } from "../testing/server";

// The global 401 interceptor: a 401 from a PROTECTED route means a session that was
// valid has ended (expired, reset, locked out), so it fires the registered handler
// (which the app uses to null the user and bounce to /login). A 401 from an
// auth endpoint is that endpoint's own normal outcome and must NOT fire it.
describe("client 401 interceptor", () => {
  let fired: number;

  beforeEach(() => {
    fired = 0;
    setUnauthorizedHandler(() => { fired++; });
  });
  afterEach(() => {
    setUnauthorizedHandler(() => {});
    vi.restoreAllMocks();
  });

  function stub401() {
    vi.stubGlobal("fetch", vi.fn(async () => reply({ status: 401 }, 401)));
  }

  it("fires the handler on a 401 from a protected route", async () => {
    stub401();
    await api.GET("/users");
    expect(fired).toBe(1);
  });

  it("does not fire on a 401 from /auth/me (an anonymous read is normal)", async () => {
    stub401();
    await api.GET("/auth/me");
    expect(fired).toBe(0);
  });

  it("does not fire on a 401 from /auth/login (a bad password is normal)", async () => {
    stub401();
    await api.POST("/auth/login", { body: { username: "x", password: "y" } });
    expect(fired).toBe(0);
  });

  it("does not fire on a successful protected request", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json(marked({ users: [] }))));
    await api.GET("/users");
    expect(fired).toBe(0);
  });
});

// The path-keyed client the data layer calls (ADR-1619): it builds the request the
// way openapi-fetch did, so every caller's { data, error, response } reads the same.
describe("client requests", () => {
  let seen: Request[];

  function stub(response: () => Response) {
    seen = [];
    vi.stubGlobal("fetch", vi.fn(async (req: Request) => { seen.push(req); return response(); }));
  }
  const json = (body: unknown, status = 200) =>
    status >= 400 ? reply(body, status) : new Response(JSON.stringify(status < 300 ? marked(body) : body), { status, headers: { "Content-Type": "application/json" } });

  afterEach(() => {
    clearToken();
    vi.restoreAllMocks();
  });

  it("fills the route's path params, encoded, under the api base", async () => {
    stub(() => json({}));
    await api.GET("/calc-rules/{namespace}/{name}", { params: { path: { namespace: "local", name: "a b/c" } } });
    expect(seen[0].method).toBe("GET");
    expect(seen[0].url).toBe(`${location.origin}/api/v1/calc-rules/local/a%20b%2Fc`);
  });

  it("keeps a custom method's colon after a filled path param", async () => {
    stub(() => json({}));
    await api.POST("/users/{id}:impersonate", { params: { path: { id: "p1" } }, body: { mode: "view_as" } });
    expect(new URL(seen[0].url).pathname).toBe("/api/v1/users/p1:impersonate");
  });

  it("writes the query, skipping an unset param", async () => {
    stub(() => json({}));
    await api.GET("/calc-rules/{namespace}/{name}/state", { params: { path: { namespace: "local", name: "r" }, query: { limit: 5 } } });
    await api.GET("/auth/me/notifications", { params: { query: { unread: undefined, limit: 20 } } });
    expect(new URL(seen[0].url).search).toBe("?limit=5");
    expect(new URL(seen[1].url).search).toBe("?limit=20");
  });

  it("repeats a list param once per value, the form the API reads", async () => {
    stub(() => json({}));
    await api.GET("/alarms", { params: { query: { severity: ["disaster", "high"], limit: 5 } } });
    expect(new URL(seen[0].url).searchParams.getAll("severity")).toEqual(["disaster", "high"]);
    expect(new URL(seen[0].url).search).not.toContain("%2C");
  });

  it("sends no query string when every param is unset", async () => {
    stub(() => json({}));
    await api.GET("/auth/me/notifications", { params: { query: { unread: undefined } } });
    expect(seen[0].url).toBe(`${location.origin}/api/v1/auth/me/notifications`);
  });

  it("sends the body as JSON", async () => {
    stub(() => json({}));
    await api.POST("/auth/login", { body: { username: "x", password: "y" } });
    expect(seen[0].headers.get("Content-Type")).toBe("application/json");
    expect(await seen[0].json()).toEqual({ username: "x", password: "y" });
  });

  it("sends no Content-Type without a body", async () => {
    stub(() => json({}));
    await api.GET("/users");
    expect(seen[0].headers.get("Content-Type")).toBeNull();
  });

  it("includes credentials, and the stored bearer token when there is one", async () => {
    stub(() => json({}));
    await api.GET("/users");
    setToken("ogp_test");
    await api.GET("/users");
    expect(seen[0].credentials).toBe("include");
    expect(seen[0].headers.get("Authorization")).toBeNull();
    expect(seen[1].headers.get("Authorization")).toBe("Bearer ogp_test");
  });

  it("returns a success's parsed body as data", async () => {
    stub(() => json({ users: [] }));
    const { data, error, response } = await api.GET("/users");
    expect(data).toEqual(marked({ users: [] }));
    expect(error).toBeUndefined();
    expect(response.status).toBe(200);
  });

  it("returns a refusal's parsed problem as error", async () => {
    stub(() => json({ title: "Forbidden", status: 403, detail: "no" }, 403));
    const { data, error, response } = await api.GET("/users");
    expect(data).toBeUndefined();
    expect(error).toEqual(marked({ title: "Forbidden", status: 403, detail: "no" }, "ErrorModel"));
    expect(response.status).toBe(403);
  });

  // The server's own refusals are problem answers, so plain text is not one (#4398).
  it("takes a refusal in plain text for a lost answer", async () => {
    stub(() => new Response("bad gateway", { status: 409 }));
    await expect(api.GET("/users")).rejects.toMatchObject({ mayHaveLanded: false });
  });

  it("returns no data for a 204", async () => {
    stub(() => new Response(null, { status: 204 }));
    const { data, error, response } = await api.DELETE("/calc-rules/{namespace}/{name}", { params: { path: { namespace: "local", name: "r" } } });
    expect(data).toBeUndefined();
    expect(error).toBeUndefined();
    expect(response.status).toBe(204);
  });

  it("returns no data for an empty success body", async () => {
    stub(() => new Response(null, { status: 204, headers: { "Content-Length": "0" } }));
    const { data } = await api.GET("/users");
    expect(data).toBeUndefined();
  });
});

// ogFetch is the transport orval's generated operations send through, so one of
// them reaches the same base, credentials and token as the path-keyed client.
describe("ogFetch", () => {
  afterEach(() => {
    clearToken();
    vi.restoreAllMocks();
  });

  it("sends a generated operation under the api base with the token", async () => {
    const seen: Request[] = [];
    vi.stubGlobal("fetch", vi.fn(async (req: Request) => {
      seen.push(req);
      return new Response(JSON.stringify(marked({ name: "r" })), { status: 200, headers: { "Content-Type": "application/json" } });
    }));
    setToken("ogp_test");
    const res = await getCalcRule("local", "r");
    expect(seen[0].url).toBe(`${location.origin}/api/v1/calc-rules/local/r`);
    expect(seen[0].headers.get("Authorization")).toBe("Bearer ogp_test");
    expect(res.status).toBe(200);
    expect(res.data).toEqual(marked({ name: "r" }));
  });
});

// The client keeps openapi-fetch's typing: a route, its params and its body are
// checked against the spec at compile time. `pnpm run typecheck` fails if any
// expected error below stops being one; the calls are never sent.
describe("client typing", () => {
  it("refuses what the spec does not allow", () => {
    const refused = async () => {
      // @ts-expect-error a route the spec does not have
      await api.GET("/no-such-route");
      // @ts-expect-error a route with a path param needs it
      await api.GET("/calc-rules/{namespace}/{name}");
      // @ts-expect-error a path param the route does not have
      await api.GET("/calc-rules/{namespace}/{name}", { params: { path: { nope: "x" } } });
      // @ts-expect-error a required body field missing
      await api.POST("/auth/login", { body: { username: "x" } });
      // @ts-expect-error a required body missing
      await api.POST("/auth/login");
      // @ts-expect-error a query param the route does not take
      await api.GET("/auth/me/notifications", { params: { query: { bogus: 1 } } });
      const { data, error } = await api.GET("/calc-rules/{namespace}/{name}", { params: { path: { namespace: "local", name: "x" } } });
      if (error) throw error;
      // @ts-expect-error data is the route's typed body (name is a string)
      const n: number = data.name;
      return n;
    };
    expect(refused).toBeTypeOf("function");
  });
});

// A lost answer is not a refusal (#4185): the request failed with no reply, so
// a write may have landed. A read saved nothing, so it says less.
describe("client, when the server does not answer", () => {
  const READ = "The server could not be reached.";
  const WRITE = `${READ} This may or may not have been saved. Check before you try again.`;

  afterEach(() => vi.unstubAllGlobals());

  // What the browser does with no network, and with an answer lost on the way.
  const lost = () => vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new TypeError("Failed to fetch"))));
  const words = (p: Promise<unknown>) => p.then(() => "answered", describeError);

  it("says a write may have been saved", async () => {
    lost();
    expect(await words(api.POST("/vendors", { body: { name: "x" } as never }))).toBe(WRITE);
    expect(await words(api.PATCH("/auth/me", { body: {} }))).toBe(WRITE);
    expect(await words(api.DELETE("/components/{name}", { params: { path: { name: "x" } } }))).toBe(WRITE.replace("saved", "removed"));
  });

  it("says the same when the reply is cut off after it started", async () => {
    const cut = new Response("", { status: 201 });
    vi.spyOn(cut, "text").mockRejectedValue(new TypeError("network error"));
    vi.stubGlobal("fetch", vi.fn(async () => cut));
    expect(await words(api.POST("/vendors", { body: { name: "x" } as never }))).toBe(WRITE);
  });

  it("does not say so of a read, by GET or by a POST that saves nothing", async () => {
    lost();
    expect(await words(api.GET("/vendors"))).toBe(READ);
    expect(await words(getCalcRule("local", "x"))).toBe(READ);
    expect(await words(api.POST("/components:renderLabel", { body: { product: "p" } }))).toBe(READ);
    expect(await words(api.POST("/expressions:validate", { body: {} as never }))).toBe(READ);
    expect(await words(api.POST("/event-rules:preview", { body: {} as never }))).toBe(READ);
    expect(await words(previewDeleteOutpost("edge"))).toBe(READ);
    expect(await words(api.POST("/auth/login", { body: { username: "x", password: "y" } }))).toBe(READ);
    expect(await words(api.POST("/components/{name}:rename", { params: { path: { name: "x" } }, body: { name: "y", validate_only: true } }))).toBe(READ);
  });

  it("leaves a read the console called off as it is", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new DOMException("aborted", "AbortError"))));
    await expect(api.GET("/vendors")).rejects.toMatchObject({ name: "AbortError" });
  });

  it("leaves a refusal in the server's own words", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => reply({ title: "Conflict", detail: "vendor name already exists" }, 409)));
    const { error } = await api.POST("/vendors", { body: { name: "x" } as never });
    expect(describeError(error)).toBe("vendor name already exists");
  });
});

// #4212: what else a lost or replaced answer says.
describe("client, a proxy's page and the words for a delete and a send (#4212)", () => {
  const READ = "The server could not be reached.";
  const may = (done: string) => `${READ} This may or may not have been ${done}. Check before you try again.`;

  afterEach(() => vi.unstubAllGlobals());

  const words = (p: Promise<{ error?: unknown }>) => p.then((r) => (r.error === undefined ? "answered" : describeError(r.error)), describeError);
  const answer = (make: () => Response) => vi.stubGlobal("fetch", vi.fn(async () => make()));
  const page = (status: number) => answer(() => new Response("<html><h1>Gateway Time-out</h1></html>", { status, headers: { "Content-Type": "text/html" } }));
  const vendor = () => api.POST("/vendors", { body: { name: "x" } as never });
  // The server's own refusal, as a live one sends it.
  const own = (status: number, detail: string) =>
    new Response(JSON.stringify({ $schema: "http://host/api/v1/schemas/ErrorModel.json", title: "Refused", status, detail }), { status, headers: { "Content-Type": "application/problem+json" } });
  const lost = () => vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new TypeError("Failed to fetch"))));

  it.each([502, 503, 504])("says a write may have been saved when a proxy answers %i with its own page", async (status) => {
    page(status);
    expect(await words(vendor())).toBe(may("saved"));
    expect(await words(api.GET("/vendors"))).toBe(READ);
    expect(await words(getCalcRule("local", "x") as never)).toBe(READ);
  });

  it("counts another program's JSON as a proxy's page too", async () => {
    answer(() => Response.json({ message: "upstream timed out" }, { status: 504 }));
    expect(await words(vendor())).toBe(may("saved"));
  });

  it.each([500, 502, 503, 504, 408])("keeps the server's own words on its own %i", async (status) => {
    answer(() => own(status, "no simulator answered"));
    expect(await words(vendor())).toBe("no simulator answered");
  });

  it.each([500, 408, 520, 524])("says a write may have been saved when a %i is not the server's own", async (status) => {
    page(status);
    expect(await words(vendor())).toBe(may("saved"));
  });

  it.each([
    ["a gateway's JSON that names the status", "application/json", { status: 504, error: "Gateway Timeout", path: "/api/v1/vendors" }],
    ["another program's problem JSON", "application/problem+json", { title: "Gateway Timeout", status: 504 }],
  ])("does not take %s for the server's refusal", async (_, type, body) => {
    answer(() => new Response(JSON.stringify(body), { status: 504, headers: { "Content-Type": type } }));
    expect(await words(vendor())).toBe(may("saved"));
  });

  // A proxy that redirects to its own sign-in page ends in a 200 web page.
  it("does not take a web page answered 200 for a success", async () => {
    answer(() => new Response("<html>Sign in</html>", { status: 200, headers: { "Content-Type": "text/html" } }));
    expect(await words(vendor())).toBe(may("saved"));
    expect(await words(api.DELETE("/components/{name}", { params: { path: { name: "x" } } }))).toBe(may("removed"));
    expect(await words(api.GET("/vendors"))).toBe(READ);
    expect(await words(getCalcRule("local", "x") as never)).toBe(READ);
  });

  it("tells a closed form the same of a 200 web page, not that it went through", async () => {
    answer(() => new Response("<html>Sign in</html>", { status: 200, headers: { "Content-Type": "text/html" } }));
    const sending = vendor().catch(() => {});
    const [write] = writesOut();
    await expect(write.done.then(() => "went through", describeError)).resolves.toBe(may("saved"));
    await sending;
  });

  it("takes a 204 with no body and an event stream for the success they are", async () => {
    answer(() => new Response(null, { status: 204 }));
    expect(await words(api.DELETE("/components/{name}", { params: { path: { name: "x" } } }))).toBe("answered");
    answer(() => new Response("event: done\n\n", { status: 200, headers: { "Content-Type": "text/event-stream" } }));
    await expect(sendRaw("/assistant/conversations/x:run", { method: "POST", headers: { Accept: "text/event-stream" } })).resolves.toMatchObject({ status: 200 });
  });

  // Only the request's own field makes it a dry run, not text inside a value.
  it("keeps the warning for a variable whose value holds validate_only", async () => {
    lost();
    expect(await words(api.PATCH("/variables/{variable}", { params: { path: { variable: "x" } }, body: { value: { validate_only: true } } as never }))).toBe(may("saved"));
  });

  it.each([
    "/auth/me/sessions/{id}:revoke",
    "/auth/me/sessions:revokeAll",
    "/users/{id}/sessions:revokeAll",
    "/auth/me/identity-links/{link}:unlink",
    "/components/{name}:removeTag",
    "/users/{id}:removeAvatar",
  ])("says removed for the POST that takes something away, %s", async (route) => {
    lost();
    const post = api.POST as unknown as (r: string, init: object) => Promise<{ error?: unknown }>;
    expect(await words(post(route, { params: { path: { id: uuidFor("a-thing"), link: uuidFor("a-link"), name: "x" } } }))).toBe(may("removed"));
  });

  it("does not say removed for a DELETE that removes nothing: clearing an alarm, restoring settings", async () => {
    lost();
    await expect(words(api.DELETE("/components/{name}/alarms/{id}", { params: { path: { name: "x", id: uuidFor("an-alarm") } } }))).resolves.toBe(may("saved"));
    await expect(words(api.DELETE("/settings/{namespace}", { params: { path: { namespace: "ui" } } }))).resolves.toBe(may("saved"));
  });

  it("says a delete may or may not have been removed", async () => {
    lost();
    expect(await words(api.DELETE("/components/{name}", { params: { path: { name: "x" } } }))).toBe(may("removed"));
    expect(await words(api.POST("/users/{id}:purge", { params: { path: { id: "x" } }, body: {} as never }))).toBe(may("removed"));
  });

  it("says a send may or may not have been sent", async () => {
    lost();
    expect(await words(api.POST("/notification-targets/{name}:test", { params: { path: { name: "x" } } }))).toBe(may("sent"));
    expect(await words(api.POST("/components/{name}/commands:issue", { params: { path: { name: "x" } }, body: {} as never }))).toBe(may("sent"));
    expect(await words(api.POST("/notifications/{id}:retry", { params: { path: { id: "x" } } }))).toBe(may("sent"));
  });

  it("does not talk about saving for the test of a subscription, which sends nothing", async () => {
    lost();
    expect(await words(api.POST("/auth/me/action-rules/{name}:test", { params: { path: { name: "x" } }, body: {} as never }))).toBe(READ);
  });

  // A form closed on a slow save reads the write's own answer (#4180), not the
  // one the form got, so it needs the same words.
  it("tells a closed form that the session ended, in the words an open one gets", async () => {
    answer(() => Response.json({ title: "Unauthorized", status: 401, detail: "unauthenticated" }, { status: 401 }));
    let release!: (r: Response) => void;
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((r) => (release = r))));
    void vendor().catch(() => {});
    const [write] = writesOut();
    release(reply({ title: "Unauthorized", detail: "unauthenticated" }, 401));
    expect(describeError(await write.done)).toBe("Your session ended, so this was not saved. Try again.");
  });
});

// #4398: a 2xx in JSON is the server's only when it carries the server's mark,
// a $schema under /api/v1/schemas/, as every JSON answer of the server does.
describe("client, a 2xx that is not the server's own (#4398)", () => {
  const READ = "The server could not be reached.";
  const may = (done: string) => `${READ} This may or may not have been ${done}. Check before you try again.`;
  const JSON_TYPE = { "Content-Type": "application/json" };

  afterEach(() => vi.unstubAllGlobals());

  const words = (p: Promise<{ error?: unknown }>) => p.then((r) => (r.error === undefined ? "answered" : describeError(r.error)), describeError);
  const answer = (make: () => Response) => vi.stubGlobal("fetch", vi.fn(async () => make()));
  const vendor = () => api.POST("/vendors", { body: { name: "x" } as never });

  it.each([
    ["another program's object", JSON.stringify({ login: "https://sso.example" })],
    ["a list", "[]"],
    ["an empty object", "{}"],
    ["a bare value", "true"],
    ["null", "null"],
    ["a $schema that is not the API's", JSON.stringify({ $schema: "https://json-schema.org/draft/2020-12/schema" })],
    ["a $schema that is not text", JSON.stringify({ $schema: ["/api/v1/schemas/Vendor.json"] })],
    ["the mark one level down", JSON.stringify({ data: { $schema: "http://host/api/v1/schemas/Vendor.json" } })],
    ["no body", ""],
    ["a cut body", '{"$schema":"http://host/api/v1/schemas/Vendor.json",'],
  ])("does not read %s answered 200 or 201 as saved or as data", async (_, body) => {
    for (const status of [200, 201]) {
      answer(() => new Response(body, { status, headers: JSON_TYPE }));
      expect(await words(vendor())).toBe(may("saved"));
      expect(await words(api.GET("/vendors"))).toBe(READ);
      expect(await words(getCalcRule("local", "x") as never)).toBe(READ);
    }
  });

  it("leaves a request the console called off as it is, even mid-reply", async () => {
    answer(() => new Response(new ReadableStream({ start: (c) => c.error(new DOMException("aborted", "AbortError")) }), { status: 200, headers: JSON_TYPE }));
    await expect(api.GET("/vendors")).rejects.toMatchObject({ name: "AbortError" });
  });

  // A gateway that answers a write with a 302 or 303 sends the browser on with
  // a GET, and the server's answer to that reads like the write's own.
  const redirected = (status: number) => {
    const r = new Response(JSON.stringify({ $schema: "http://host/api/v1/schemas/Vendor.json" }), { status, headers: JSON_TYPE });
    Object.defineProperty(r, "redirected", { value: true });
    return r;
  };

  it.each(["POST", "PATCH", "DELETE"] as const)("does not read a redirected %s as done, whatever answered it", async (method) => {
    for (const status of [200, 201, 404]) {
      answer(() => redirected(status));
      const write = api[method] as unknown as (path: string, init: object) => Promise<{ error?: unknown }>;
      const sent = write("/vendors", { body: {} });
      expect(await words(sent as never)).toBe(may(method === "DELETE" ? "removed" : "saved"));
    }
  });

  it("still takes a redirected read", async () => {
    answer(() => redirected(200));
    expect(await words(api.GET("/vendors"))).toBe("answered");
  });

  it("tells a closed form the same, not that it went through", async () => {
    answer(() => new Response('{"login":"https://sso.example"}', { status: 200, headers: JSON_TYPE }));
    const sending = vendor().catch(() => {});
    const [write] = writesOut();
    await expect(write.done.then(() => "went through", describeError)).resolves.toBe(may("saved"));
    await sending;
  });

  it("does not take an event stream for the answer to a request that asked for none", async () => {
    answer(() => new Response("event: done\n\n", { status: 200, headers: { "Content-Type": "text/event-stream" } }));
    expect(await words(vendor())).toBe(may("saved"));
  });

  // The other side: each kind of good answer the server gives.
  it.each([
    [200, { $schema: "http://localhost:8080/api/v1/schemas/Vendor.json", name: "x" }],
    [201, { $schema: "https://og.example/api/v1/schemas/Vendor.json", name: "x" }],
    [202, { $schema: "http://host/api/v1/schemas/CommandOutputBody.json" }],
  ])("takes the server's own %i", async (status, body) => {
    answer(() => new Response(JSON.stringify(body), { status, headers: JSON_TYPE }));
    const got = await vendor();
    expect(got.error).toBeUndefined();
    expect(got.data).toEqual(body);
  });

  it("takes a 204, and an event stream that was asked for", async () => {
    answer(() => new Response(null, { status: 204 }));
    expect(await words(api.DELETE("/components/{name}", { params: { path: { name: "x" } } }))).toBe("answered");
    answer(() => new Response("event: done\n\n", { status: 200, headers: { "Content-Type": "text/event-stream" } }));
    const stream = { headers: { Accept: "text/event-stream" } };
    await expect(sendRaw("/views:watch", stream)).resolves.toMatchObject({ status: 200 });
    await expect(sendRaw("/assistant/conversations/x:run", { method: "POST", ...stream })).resolves.toMatchObject({ status: 200 });
  });
});
