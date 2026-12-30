// A test's fake API server. A test says what each API route answers, as a
// table, and the app's own fetches (api/client.ts) get those answers. This
// replaces seeding the query cache with setQueryData: the data comes in the way
// it does in the app, through fetch, so the test keeps working when the cache
// library changes.
//
//   const server = serve({
//     "/auth/me": me,
//     "/locations": { locations: [room] },
//     "/components/{name}/metrics": (req) => ({ metrics: metricsFor(req.params.name) }),
//     "POST /locations": (req) => reply({ id: "x", ...(req.body as object) }, 201),
//   });
//   render(...);
//   await server.settle();
//
// A route is "/path" (a GET) or "METHOD /path". A "{name}" in the path matches
// one segment; a path with no braces matches only itself and wins over a
// pattern. An answer is a value (sent as JSON, status 200), a function of the
// request that returns a value, or reply(value, status) for another status.
// A request no route answers gets a 404 and fails the test when it ends, so a
// test never passes on a read it forgot to answer.
import { afterEach, vi } from "vitest";

export type Req = {
  method: string;
  /** The path under /api/v1, decoded, with no query string. */
  path: string;
  /** The values the route's {braces} matched. */
  params: Record<string, string>;
  query: URLSearchParams;
  /** The parsed JSON body of a write; undefined when there is none. */
  body: unknown;
  signal: AbortSignal;
};

export type Answer = string | number | boolean | null | object | ((req: Req) => unknown | Promise<unknown>);
export type Table = Record<string, Answer>;

export type Call = { method: string; path: string; query: string; body: unknown };


/** marked is a JSON body as the live server sends it: an object that names one
 * of the API's schemas, which the client takes as the server's own. A stub of
 * fetch written by hand sends its bodies through this. */
export function marked<T>(body: T, schema = "Body"): T {
  if (typeof body !== "object" || body === null || Array.isArray(body)) return body;
  return { $schema: `http://localhost/api/v1/schemas/${schema}.json`, ...body };
}

/** reply is an answer with a status other than 200. */
export function reply(body: unknown, status = 200): Response {
  // A success or an error goes out as the live server sends its own: JSON naming
  // one of the API's schemas, which the client takes as the server's.
  const error = status >= 400 && typeof body === "object" && body !== null;
  const sent = error ? marked({ status, ...(body as object) }, "ErrorModel") : status < 300 ? marked(body) : body;
  return new Response(status === 204 ? null : JSON.stringify(sent), { status, headers: { "Content-Type": error ? "application/problem+json" : "application/json" } });
}

const API = "/api/v1";
// The real timer, taken at load, so settle() still waits under fake timers.
const realSetTimeout = globalThis.setTimeout.bind(globalThis);
const tick = () => new Promise<void>((r) => realSetTimeout(r, 0));

type Route = { method: string; path: string; re: RegExp; names: string[]; literal: number; answer: Answer };

function compile(key: string, answer: Answer): Route {
  const m = /^(?:([A-Z]+)\s+)?(\/.*)$/.exec(key);
  if (!m) throw new Error(`testing/server: route "${key}" is not "/path" or "METHOD /path"`);
  const names: string[] = [];
  const src = m[2]
    .split(/(\{[^}]+\})/)
    .map((part) => {
      const p = /^\{([^}]+)\}$/.exec(part);
      if (p) {
        names.push(p[1]);
        return "([^/]+)";
      }
      return part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    })
    .join("");
  return { method: m[1] ?? "GET", path: m[2], re: new RegExp(`^${src}$`), names, literal: m[2].replace(/\{[^}]+\}/g, "").length, answer };
}

export type Server = {
  /** Every request the app made, in order. */
  calls: Call[];
  /** The calls to one route: server.callsTo("POST", "/locations"). */
  callsTo(method: string, path: string): Call[];
  /** Change what a route answers from now on (adds it if new). */
  set(key: string, answer: Answer): void;
  set(key: string, answer: unknown): void;
  /** Wait until the app has stopped asking: no read in flight, none new after a pause. */
  settle(): Promise<void>;
  /** Requests no route answered (these fail the test when it ends). */
  unmatched: string[];
};

let active: { restore: () => void; server: Server } | null = null;

/** serve installs the fake server as the global fetch for the rest of the test. */
export function serve(table?: Table): Server;
// A table built elsewhere (typed Record<string, unknown>) is taken as it is.
export function serve(table: Record<string, unknown>): Server;
export function serve(table: Record<string, unknown> = {}): Server {
  if (active) {
    // A test that serves twice still hears about what the first server missed.
    active.restore();
    assertAnswered(active.server);
  }
  const routes = new Map<string, Route>();
  for (const [key, answer] of Object.entries(table)) {
    const r = compile(key, answer as Answer);
    routes.set(`${r.method} ${r.path}`, r);
  }
  const calls: Call[] = [];
  const unmatched: string[] = [];
  let inflight = 0;

  const find = (method: string, path: string): { route: Route; params: Record<string, string> } | null => {
    let best: { route: Route; params: Record<string, string> } | null = null;
    for (const route of routes.values()) {
      if (route.method !== method) continue;
      const m = route.re.exec(path);
      if (!m) continue;
      const params: Record<string, string> = {};
      route.names.forEach((n, i) => (params[n] = decodeURIComponent(m[i + 1])));
      if (route.names.length === 0) return { route, params };
      if (!best || route.literal > best.route.literal) best = { route, params };
    }
    return best;
  };

  const handle = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const request = input instanceof Request ? input : new Request(input, init);
    const url = new URL(request.url);
    const full = decodeURIComponent(url.pathname);
    const path = full.startsWith(API) ? full.slice(API.length) : full;
    const method = request.method.toUpperCase();
    const text = method === "GET" || method === "HEAD" ? "" : await request.clone().text();
    let body: unknown;
    if (text) {
      try {
        body = JSON.parse(text);
      } catch {
        body = text;
      }
    }
    calls.push({ method, path, query: url.search, body });
    const hit = find(method, path);
    if (!hit) {
      unmatched.push(`${method} ${path}`);
      return reply({ status: 404, title: "Not Found", detail: `testing/server: no answer for ${method} ${path}` }, 404);
    }
    inflight++;
    try {
      const a = hit.route.answer;
      const out = typeof a === "function" ? await (a as (r: Req) => unknown)({ method, path, params: hit.params, query: url.searchParams, body, signal: request.signal }) : a;
      if (out instanceof Response) return out;
      return reply(out === undefined ? {} : out, 200);
    } finally {
      inflight--;
    }
  };

  // vi.stubGlobal remembers the real fetch itself, so the restore below
  // puts back what was there before the first stub, not what this call saw.
  vi.stubGlobal("fetch", ((input: RequestInfo | URL, init?: RequestInit) => handle(input, init)) as typeof fetch);

  const server: Server = {
    calls,
    callsTo: (method, path) => calls.filter((c) => c.method === method.toUpperCase() && c.path === path),
    set(key, answer) {
      const r = compile(key, answer as Answer);
      routes.set(`${r.method} ${r.path}`, r);
    },
    async settle() {
      // Quiet means two pauses in a row with nothing in flight and no new call:
      // a read's answer can start the next read (a query that waits on another).
      let quiet = 0;
      let seen = -1;
      for (let i = 0; i < 400 && quiet < 3; i++) {
        await tick();
        if (inflight === 0 && calls.length === seen) quiet++;
        else quiet = 0;
        seen = calls.length;
      }
    },
    unmatched,
  };
  active = {
    server,
    restore: () => {
      vi.unstubAllGlobals();
    },
  };
  return server;
}

/** assertAnswered throws if the app asked for a route the test did not answer. */
export function assertAnswered(server: Pick<Server, "unmatched">): void {
  if (server.unmatched.length > 0) {
    throw new Error(`testing/server: the app asked for routes the test did not answer:\n  ${[...new Set(server.unmatched)].join("\n  ")}`);
  }
}

afterEach(() => {
  const a = active;
  active = null;
  if (!a) return;
  a.restore();
  assertAnswered(a.server);
});
