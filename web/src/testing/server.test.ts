import { describe, it, expect, afterEach } from "vitest";
import { api } from "../api/client";
import { serve, reply, assertAnswered, marked } from "./server";

// The helper under test is the app's own client reaching a stubbed fetch, so
// each case calls api.GET and friends, the way a page does.

// A read of a path the typed client does not list.
const get = (path: string) => (api.GET as unknown as (p: string) => Promise<{ data?: unknown; error?: unknown; response: Response }>)(path);

describe("serve", () => {
  it("answers a GET route with its value as JSON", async () => {
    serve({ "/locations": { locations: [{ name: "a" }] } });
    const { data, response } = await api.GET("/locations");
    expect(response.status).toBe(200);
    expect(data).toEqual(marked({ locations: [{ name: "a" }] }));
  });

  it("fills a {name} from the path, decoded, and hands it to the answer", async () => {
    serve({ "/components/{name}/metrics": (req) => ({ metrics: [req.params.name] }) });
    const { data } = await api.GET("/components/{name}/metrics", { params: { path: { name: "a b" } } });
    expect(data).toEqual(marked({ metrics: ["a b"] }));
  });

  it("prefers a path with no braces over a pattern, and the longer pattern over the shorter", async () => {
    serve({
      "/components/{name}": { which: "pattern" },
      "/components/panel-1": { which: "exact" },
      "/components/{name}/metrics": { which: "metrics" },
    });
    expect((await api.GET("/components/{name}", { params: { path: { name: "panel-1" } } })).data).toEqual(marked({ which: "exact" }));
    expect((await api.GET("/components/{name}", { params: { path: { name: "other" } } })).data).toEqual(marked({ which: "pattern" }));
    expect((await api.GET("/components/{name}/metrics", { params: { path: { name: "other" } } })).data).toEqual(marked({ which: "metrics" }));
  });

  it("keys a write by its method and gives the answer the parsed body", async () => {
    const server = serve({ "POST /locations": (req) => reply({ echoed: req.body }, 201) });
    const { data, response } = await api.POST("/locations", { body: { name: "hq" } } as never);
    expect(response.status).toBe(201);
    expect(data).toEqual(marked({ echoed: { name: "hq" } }));
    expect(server.callsTo("POST", "/locations")).toEqual([{ method: "POST", path: "/locations", query: "", body: { name: "hq" } }]);
  });

  it("does not answer a GET from a POST route", async () => {
    const server = serve({ "POST /locations": {} });
    const { response } = await api.GET("/locations");
    expect(response.status).toBe(404);
    expect(server.unmatched).toEqual(["GET /locations"]);
    server.unmatched.length = 0; // handled here, so the end-of-test check stays quiet
  });

  it("passes the query string to the answer and records it", async () => {
    const server = serve({ "/audit": (req) => ({ seen: req.query.get("limit") }) });
    const { data } = await api.GET("/audit" as never, { params: { query: { limit: 5 } } } as never);
    expect(data).toEqual(marked({ seen: "5" }));
    expect(server.calls[0].query).toBe("?limit=5");
  });

  it("set changes an answer from then on", async () => {
    const server = serve({ "/systems": { systems: [] } });
    server.set("/systems", { systems: [{ name: "s" }] });
    expect((await api.GET("/systems")).data).toEqual(marked({ systems: [{ name: "s" }] }));
  });

  it("an answer may be async and may return a Response of its own", async () => {
    serve({ "/a": async () => ({ ok: true }), "/b": () => reply({ detail: "no" }, 403) });
    expect((await get("/a")).data).toEqual(marked({ ok: true }));
    const b = await get("/b");
    expect(b.response.status).toBe(403);
    expect(b.error).toEqual(marked({ status: 403, detail: "no" }, "ErrorModel"));
  });

  it("settle waits for a read that starts another read", async () => {
    const server = serve({ "/first": { next: true }, "/second": {} });
    void (async () => {
      await get("/first");
      await get("/second");
    })();
    await server.settle();
    expect(server.calls.map((c) => c.path)).toEqual(["/first", "/second"]);
  });

  it("serving again still fails on a read the first server left unanswered", async () => {
    const first = serve({});
    await get("/missed");
    expect(() => serve({})).toThrow(/did not answer:\n {2}GET \/missed$/);
    first.unmatched.length = 0; // reported above, so the end-of-test check stays quiet
  });

  it("rejects a route key that is not a path", () => {
    expect(() => serve({ locations: {} })).toThrow(/not "\/path"/);
  });
});

describe("a request no route answers", () => {
  let fresh: ReturnType<typeof serve>;
  afterEach(() => {
    // The test below leaves one unanswered read on purpose; clear it so the
    // file's own end-of-test check does not fail this file.
    fresh.unmatched.length = 0;
  });

  it("gets a 404 whose text names the route, and is listed", async () => {
    fresh = serve({});
    const { error, response } = await get("/nothing");
    expect(response.status).toBe(404);
    expect(JSON.stringify(error)).toContain("no answer for GET /nothing");
    expect(fresh.unmatched).toEqual(["GET /nothing"]);
    // ...and the end-of-test check fails on it, once per route.
    await get("/nothing");
    expect(() => assertAnswered(fresh)).toThrow(/did not answer:\n {2}GET \/nothing$/);
  });
});
