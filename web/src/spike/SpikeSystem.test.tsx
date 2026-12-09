import { afterEach, describe, expect, it, vi } from "vitest";
import { createRouter, memoryHistory } from "@solidjs/router";
import { render, screen, waitFor } from "../testing/render";
import SpikeSystem from "./SpikeSystem";

// A fake server: the three reads answer from state the test moves, and the
// /views:watch stream is a body the test writes SSE events into.
function fakeServer() {
  const state = { health: "healthy", healthFails: 0, healthStatus: 503 };
  const counts = { health: 0, slots: 0, members: 0, watch: 0 };
  const watches: { url: string; aborted: () => boolean; push: (s: string) => void; end: () => void }[] = [];
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  vi.stubGlobal("fetch", async (req: Request) => {
    const url = new URL(req.url);
    const path = decodeURIComponent(url.pathname);
    if (path.endsWith("/views:watch")) {
      counts.watch++;
      let ctl!: ReadableStreamDefaultController<Uint8Array>;
      const body = new ReadableStream<Uint8Array>({ start: (c) => void (ctl = c) });
      const enc = new TextEncoder();
      req.signal.addEventListener("abort", () => { try { ctl.error(new DOMException("aborted", "AbortError")); } catch { /* closed */ } });
      watches.push({ url: url.search, aborted: () => req.signal.aborted, push: (s) => ctl.enqueue(enc.encode(s)), end: () => ctl.close() });
      return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
    }
    if (/\/systems\/[^/]+\/health$/.test(path)) {
      counts.health++;
      if (state.healthFails > 0) {
        state.healthFails--;
        return json({ status: state.healthStatus, detail: "boom" }, state.healthStatus);
      }
      return json({ health: state.health, owner: "s", owner_kind: "system", members: [], slots: [], systems: [], transitions: [] });
    }
    if (/\/systems\/[^/]+\/slots$/.test(path)) {
      counts.slots++;
      return json({ slots: [{ name: "display" }] });
    }
    if (/\/systems\/[^/]+\/members$/.test(path)) {
      counts.members++;
      return json({ members: [{ component: "proj-1", component_health: "healthy" }] });
    }
    return json({ detail: `no fake for ${path}` }, 404);
  });
  return { state, counts, watches, last: () => watches[watches.length - 1] };
}

function mountAt(name: string) {
  const Router = createRouter({ routes: [{ path: "/system/:name", component: SpikeSystem }], history: memoryHistory(`/system/${name}`) });
  return render(() => <Router>{(props) => <>{props.children}</>}</Router>);
}

const changed = (topic: string, id: string) => `id: ${id}\nevent: changed\ndata: ${JSON.stringify({ topic, kind: "system", id: "x", op: "update", v: 1 })}\n\n`;
const mark = (id: string) => `id: ${id}\nevent: mark\ndata: ${JSON.stringify({ cursor: id })}\n\n`;

afterEach(() => vi.unstubAllGlobals());

describe("router liveQuery on the tab's one hub", () => {
  it("reads once, then refetches each read once on a changed notice", async () => {
    const srv = fakeServer();
    mountAt("a1");
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("healthy"));
    await waitFor(() => expect(srv.watches.length).toBe(1));
    // one stream, carrying the system topic once for all three reads
    expect(srv.last().url).toContain("topics=system%3Aa1");
    // A stream opened with no position refetches what was read before it
    // opened, once (the hub's refresh, as the TanStack wrapper did).
    srv.last().push(mark("b.1"));
    await waitFor(() => expect(srv.counts.health).toBe(2));
    await new Promise((r) => setTimeout(r, 50));
    const before = { ...srv.counts };
    srv.state.health = "degraded";
    srv.last().push(changed("system:a1", "b.2"));
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("degraded"));
    await new Promise((r) => setTimeout(r, 400));
    expect(srv.counts.health - before.health).toBe(1);
    expect(srv.counts.slots - before.slots).toBe(1);
    expect(srv.counts.members - before.members).toBe(1);
    expect(screen.getByTestId("health-status").textContent).toBe("connected");
  });

  it("gathers a burst of notices into one refetch", async () => {
    const srv = fakeServer();
    mountAt("a2");
    await waitFor(() => expect(srv.watches.length).toBe(1));
    srv.last().push(mark("b.1"));
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("healthy"));
    await new Promise((r) => setTimeout(r, 100));
    const before = srv.counts.health;
    for (let i = 2; i < 7; i++) srv.last().push(changed("system:a2", `b.${i}`));
    await new Promise((r) => setTimeout(r, 500));
    expect(srv.counts.health - before).toBe(1);
  });

  it("a stream that ends resumes from its last id, and the reads stay connected", async () => {
    const srv = fakeServer();
    mountAt("a3");
    await waitFor(() => expect(srv.watches.length).toBe(1));
    srv.last().push(mark("b.5"));
    await waitFor(() => expect(screen.getByTestId("health-status").textContent).toBe("connected"));
    const before = srv.counts.health;
    srv.last().end();
    await waitFor(() => expect(srv.watches.length).toBe(2), { timeout: 3000 });
    expect(srv.last().url).toContain("topics_cursor=b.5");
    expect(screen.getByTestId("health-status").textContent).toBe("connected");
    // The hub resumed, so the producer was not restarted and nothing refetched.
    expect(srv.counts.health).toBe(before);
  });

  it("a reset (the server restarted) refetches each read once and follows again from now", async () => {
    const srv = fakeServer();
    mountAt("a7");
    await waitFor(() => expect(srv.watches.length).toBe(1));
    srv.last().push(mark("b.3"));
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("healthy"));
    await new Promise((r) => setTimeout(r, 100));
    const before = { ...srv.counts };
    srv.state.health = "incomplete";
    srv.last().push(`event: reset\ndata: ${JSON.stringify({ topics: true })}\n\n`);
    srv.last().end();
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("incomplete"));
    await waitFor(() => expect(srv.watches.length).toBe(2));
    await new Promise((r) => setTimeout(r, 300));
    expect(srv.counts.health - before.health).toBe(1);
    expect(srv.counts.slots - before.slots).toBe(1);
    expect(srv.counts.members - before.members).toBe(1);
    expect(srv.last().url).not.toContain("topics_cursor");
  });

  it("a transient read failure is retried by the router, keeping the last value", async () => {
    const srv = fakeServer();
    mountAt("a4");
    await waitFor(() => expect(srv.watches.length).toBe(1));
    srv.last().push(mark("b.1"));
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("healthy"));
    const watchesBefore = srv.counts.watch;
    srv.state.healthFails = 1;
    srv.state.health = "outage";
    srv.last().push(changed("system:a4", "b.2"));
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("outage"), { timeout: 3000 });
    expect(screen.queryByRole("alert")).toBeNull();
    // The router restarts the producer; the topic stays held by the other two
    // reads, so the hub's stream does not reconnect.
    expect(srv.counts.watch).toBe(watchesBefore);
  });

  it("a 4xx read shows the error", async () => {
    const srv = fakeServer();
    srv.state.healthFails = 1;
    srv.state.healthStatus = 404;
    mountAt("a5");
    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("boom"));
  });

  it("leaving the page drops the topics and closes the stream", async () => {
    const srv = fakeServer();
    const { unmount } = mountAt("a6");
    await waitFor(() => expect(srv.watches.length).toBe(1));
    srv.last().push(mark("b.1"));
    await waitFor(() => expect(screen.getByTestId("health").textContent).toBe("healthy"));
    unmount();
    await new Promise((r) => setTimeout(r, 300));
    // Every producer unhooked from the hub, so the hub closed its stream and
    // opened no other.
    expect(srv.watches.every((w) => w.aborted())).toBe(true);
    expect(srv.watches.length).toBe(1);
  });
});
