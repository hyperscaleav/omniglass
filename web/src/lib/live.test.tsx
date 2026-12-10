import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { For } from "solid-js";
import { render, screen, waitFor } from "../testing/render";
import { useRead } from "./read";
import { LIVE_DEBOUNCE_MS, ViewHub, liveRead, type TopicListener, type Visibility } from "./live";

// A fake stream the hub opens: the test writes the server's events into it.
class FakeStream {
  path: string;
  signal: AbortSignal;
  private ctl!: ReadableStreamDefaultController<Uint8Array>;
  readonly response: Response;
  constructor(path: string, signal: AbortSignal, status = 200) {
    this.path = path;
    this.signal = signal;
    const body = new ReadableStream<Uint8Array>({ start: (c) => (this.ctl = c) });
    signal.addEventListener("abort", () => {
      try {
        this.ctl.close();
      } catch {
        // already closed
      }
    });
    this.response = new Response(status === 200 ? body : null, { status, headers: { "content-type": "text/event-stream" } });
  }
  query(name: string): string | null {
    return new URLSearchParams(this.path.split("?")[1]).get(name);
  }
  send(event: string, data: unknown, id = "") {
    this.ctl.enqueue(new TextEncoder().encode(`${id ? `id: ${id}\n` : ""}event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  }
  end() {
    this.ctl.close();
  }
}

// A tab whose visibility the test flips.
class FakeVisibility extends EventTarget {
  visibilityState: DocumentVisibilityState = "visible";
  set(state: DocumentVisibilityState) {
    this.visibilityState = state;
    this.dispatchEvent(new Event("visibilitychange"));
  }
}

const listener = () => {
  const l = { changed: vi.fn<(t: string) => void>(), refresh: vi.fn<(since?: number) => void>(), gone: vi.fn<(t: string) => void>() };
  return l satisfies TopicListener;
};

describe("ViewHub topics", () => {
  let opened: FakeStream[];
  let status: number;
  let vis: FakeVisibility;
  let random: number;
  const make = (extra: Partial<ConstructorParameters<typeof ViewHub>[0]> = {}) =>
    new ViewHub({
      open: (path, signal) => {
        const s = new FakeStream(path, signal, status);
        opened.push(s);
        return Promise.resolve(s.response);
      },
      settleMs: 10,
      retryMs: 1000,
      maxRetryMs: 8000,
      firstEventMs: 10_000,
      fallbackMs: 30_000,
      hiddenGraceMs: 5000,
      visibility: vis as unknown as Visibility,
      random: () => random,
      ...extra,
    });
  beforeEach(() => {
    vi.useFakeTimers();
    opened = [];
    status = 200;
    random = 1;
    vis = new FakeVisibility();
  });
  afterEach(() => vi.useRealTimers());
  const live = () => opened.filter((s) => !s.signal.aborted);
  const settle = (ms = 10) => vi.advanceTimersByTimeAsync(ms);

  it("follows every topic on the one stream beside the bindings, and hands each changed notice to its topic's listeners", async () => {
    const hub = make();
    const a = listener();
    const b = listener();
    hub.watch(["system:s1"], a);
    hub.watch(["system:s1", "component:c1"], b);
    hub.subscribe({ primitive: "metric", kind: "component", refs: ["c1"], keys: ["k"], window_seconds: 60 }, "boot.1", { rows: () => {}, reset: () => {} });
    await settle();
    expect(live()).toHaveLength(1);
    expect(live()[0].query("topics")).toBe("system:s1,component:c1");
    expect(live()[0].query("bindings")).not.toBeNull();
    live()[0].send("changed", { topic: "component:c1", kind: "component", id: "c1", op: "update", v: 3 }, "boot.3");
    await settle(0);
    expect(a.changed).not.toHaveBeenCalled();
    expect(b.changed).toHaveBeenCalledWith("component:c1");
  });

  it("reconnects only when the set of topics changes, resuming the topics from the last event id", async () => {
    const hub = make();
    const offA = hub.watch(["system:s1"], listener());
    await settle();
    expect(live()[0].query("topics_cursor")).toBeNull();
    live()[0].send("mark", { cursor: "boot.4" }, "boot.4");
    await settle(0);
    hub.watch(["system:s1"], listener());
    await settle();
    expect(opened).toHaveLength(1);
    hub.watch(["system:s2"], listener());
    await settle();
    expect(live()).toHaveLength(1);
    expect(opened).toHaveLength(2);
    expect(live()[0].query("topics")).toBe("system:s1,system:s2");
    expect(live()[0].query("topics_cursor")).toBe("boot.4");
    offA();
    await settle();
    expect(opened).toHaveLength(2);
  });

  it("a topic the stream names gone is told to its listeners once and left off every later connection, the others staying on the stream", async () => {
    const hub = make();
    const a = listener();
    const b = listener();
    hub.watch(["system:s1", "system:s2"], a);
    hub.watch(["system:s2"], b);
    await settle();
    expect(live()[0].query("topics")).toBe("system:s1,system:s2");
    live()[0].send("mark", { cursor: "boot.4" }, "boot.4");
    live()[0].send("gone", { topics: ["system:s2"] });
    await settle(0);
    expect(a.gone).toHaveBeenCalledWith("system:s2");
    expect(b.gone).toHaveBeenCalledWith("system:s2");
    expect(a.gone).toHaveBeenCalledTimes(1);
    expect(opened).toHaveLength(1);
    live()[0].send("changed", { topic: "system:s1", kind: "system", id: "s1", op: "update", v: 5 }, "boot.5");
    await settle(0);
    expect(a.changed).toHaveBeenCalledWith("system:s1");
    hub.watch(["system:s3"], listener());
    await settle();
    expect(live()).toHaveLength(1);
    expect(live()[0].query("topics")).toBe("system:s1,system:s3");
  });

  it("refreshes what was read before a fresh stream opened, once it opens", async () => {
    const hub = make();
    const l = listener();
    hub.watch(["system:s1"], l);
    await settle();
    live()[0].send("mark", { cursor: "boot.1" }, "boot.1");
    live()[0].send("mark", { cursor: "boot.1" }, "boot.1");
    await settle(0);
    expect(l.refresh).toHaveBeenCalledTimes(1);
    expect(typeof l.refresh.mock.calls[0][0]).toBe("number");
  });

  it("on a reset naming the topics, refreshes everything they show and reconnects with no position", async () => {
    const hub = make();
    const l = listener();
    hub.watch(["system:s1"], l);
    await settle();
    live()[0].send("mark", { cursor: "boot.4" }, "boot.4");
    await settle(0);
    hub.watch(["system:s2"], listener());
    await settle();
    l.refresh.mockClear();
    live()[0].send("reset", { bindings: [], topics: true });
    live()[0].end();
    await settle();
    expect(l.refresh).toHaveBeenCalledWith();
    expect(live()[0].query("topics_cursor")).toBeNull();
  });

  it("backs off a refused stream exponentially with jitter, capped, and starts over once one opens", async () => {
    status = 503;
    random = 0;
    const hub = make();
    hub.watch(["system:s1"], listener());
    await settle();
    expect(opened).toHaveLength(1);
    // Jitter at its floor: half of 1s, 2s, 4s, 8s, then the 8s cap.
    for (const wait of [500, 1000, 2000, 4000, 4000]) {
      await settle(wait - 1);
      const before = opened.length;
      await settle(1);
      expect(opened.length).toBe(before + 1);
    }
    status = 200;
    await settle(4000);
    live()[0].send("mark", { cursor: "boot.1" }, "boot.1");
    live()[0].end();
    await settle(0);
    // Ended at once after opening, it backs off again, from the start.
    const before = opened.length;
    await settle(499);
    expect(opened.length).toBe(before);
    await settle(1);
    expect(opened.length).toBe(before + 1);
  });

  it("spreads its reconnects by the jitter, so tabs do not land together", async () => {
    status = 503;
    const at = async (r: number) => {
      opened = [];
      random = r;
      const hub = make();
      hub.watch(["system:s1"], listener());
      await settle();
      let waited = 0;
      while (opened.length < 2) {
        await settle(50);
        waited += 50;
      }
      return waited;
    };
    expect(await at(0)).toBe(500);
    expect(await at(1)).toBe(1000);
  });

  it("closes the stream in a tab hidden past the grace, and on focus resumes from where it was", async () => {
    const hub = make();
    hub.watch(["system:s1"], listener());
    await settle();
    live()[0].send("mark", { cursor: "boot.7" }, "boot.7");
    await settle(0);
    vis.set("hidden");
    await settle(4999);
    expect(live()).toHaveLength(1);
    await settle(1);
    expect(live()).toHaveLength(0);
    // A topic added while hidden opens nothing.
    hub.watch(["system:s2"], listener());
    await settle(60_000);
    expect(live()).toHaveLength(0);
    vis.set("visible");
    await settle(0);
    expect(live()).toHaveLength(1);
    expect(live()[0].query("topics_cursor")).toBe("boot.7");
    expect(live()[0].query("topics")).toBe("system:s1,system:s2");
  });

  it("keeps the stream through a short hide", async () => {
    const hub = make();
    hub.watch(["system:s1"], listener());
    await settle();
    vis.set("hidden");
    await settle(1000);
    vis.set("visible");
    await settle(10_000);
    expect(opened).toHaveLength(1);
    expect(live()).toHaveLength(1);
  });

  it("falls back to a slow refresh while no stream opens, and stops once one delivers", async () => {
    status = 429;
    const hub = make({ maxRetryMs: 60_000, retryMs: 60_000 });
    const l = listener();
    hub.watch(["system:s1"], l);
    await settle();
    expect(hub.degraded()).toBe(true);
    await settle(30_000);
    expect(l.refresh).toHaveBeenCalledTimes(1);
    status = 200;
    await settle(30_000);
    live()[0].send("mark", { cursor: "boot.1" }, "boot.1");
    await settle(0);
    expect(hub.degraded()).toBe(false);
    const n = l.refresh.mock.calls.length;
    await settle(90_000);
    expect(l.refresh.mock.calls.length).toBe(n);
  });

  it("falls back when a stream opens but no event arrives (a buffering proxy)", async () => {
    const hub = make();
    const l = listener();
    hub.watch(["system:s1"], l);
    await settle();
    await settle(9_990);
    expect(hub.degraded()).toBe(false);
    await settle(10);
    expect(hub.degraded()).toBe(true);
    await settle(30_000);
    expect(l.refresh).toHaveBeenCalled();
    live()[0].send("mark", { cursor: "boot.1" }, "boot.1");
    await settle(0);
    expect(hub.degraded()).toBe(false);
  });
});

// A page with three live reads of one system (as the system page holds), each
// on the system's topic, over a hub the test owns.
function livePage(name: string) {
  const opened: FakeStream[] = [];
  const hub = new ViewHub({
    open: (path, signal) => {
      const s = new FakeStream(path, signal);
      opened.push(s);
      return Promise.resolve(s.response);
    },
    settleMs: 0,
    retryMs: 10,
  });
  const state = { health: "healthy", fails: 0, status: 503 };
  const calls = { health: 0, slots: 0, members: 0 };
  const topic = (id: string) => [`system:${id}`];
  const health = liveRead(
    `${name}-health`,
    async (_id: string) => {
      calls.health++;
      if (state.fails > 0) {
        state.fails--;
        throw { status: state.status, detail: "boom" };
      }
      return state.health;
    },
    topic,
    () => hub,
  );
  const slots = liveRead(`${name}-slots`, async (_id: string) => ++calls.slots, topic, () => hub);
  const members = liveRead(`${name}-members`, async (_id: string) => ++calls.members, topic, () => hub);
  const mount = (id: string) =>
    render(() => {
      const h = useRead(health, () => [id]);
      const s = useRead(slots, () => [id]);
      const m = useRead(members, () => [id]);
      return (
        <main>
          <p data-testid="health">{h.isError ? `error ${(h.error as { detail: string }).detail}` : (h.data ?? "-")}</p>
          <p data-testid="status">{health.status(id)}</p>
          <For each={[s.data, m.data]}>{(v) => <span>{v}</span>}</For>
        </main>
      );
    });
  return { opened, hub, state, calls, mount, last: () => opened[opened.length - 1] };
}

const changed = (topic: string, id: string) => ["changed", { topic, kind: "system", id: "x", op: "update", v: 1 }, id] as const;
const text = (id: string) => screen.getByTestId(id).textContent;
const pause = (ms: number) => new Promise((r) => setTimeout(r, ms));

describe("liveRead", () => {
  it("reads once on one stream, never polls, and reads each read once for a burst of notices", async () => {
    const p = livePage("l1");
    p.mount("s1");
    await waitFor(() => expect(text("health")).toBe("healthy"));
    await waitFor(() => expect(p.opened).toHaveLength(1));
    expect(p.last().query("topics")).toBe("system:s1");
    p.last().send("mark", { cursor: "b.1" }, "b.1");
    await pause(LIVE_DEBOUNCE_MS + 50);
    const before = { ...p.calls };
    p.state.health = "degraded";
    for (let v = 2; v < 7; v++) p.last().send(...changed("system:s1", `b.${v}`));
    await waitFor(() => expect(text("health")).toBe("degraded"));
    await pause(LIVE_DEBOUNCE_MS + 100);
    expect(p.calls.health - before.health).toBe(1);
    expect(p.calls.slots - before.slots).toBe(1);
    expect(p.calls.members - before.members).toBe(1);
    expect(text("status")).toBe("connected");
    // A notice for another topic reads nothing.
    p.last().send(...changed("system:s2", "b.9"));
    await pause(LIVE_DEBOUNCE_MS + 50);
    expect(p.calls.health - before.health).toBe(1);
  });

  it("reads once when its topic is named gone", async () => {
    const p = livePage("l2");
    p.mount("s1");
    await waitFor(() => expect(p.opened).toHaveLength(1));
    p.last().send("mark", { cursor: "b.1" }, "b.1");
    await waitFor(() => expect(text("health")).toBe("healthy"));
    await pause(LIVE_DEBOUNCE_MS + 50);
    const before = p.calls.health;
    p.last().send("gone", { topics: ["system:s1"] });
    await waitFor(() => expect(p.calls.health).toBe(before + 1));
    await pause(LIVE_DEBOUNCE_MS + 50);
    expect(p.calls.health).toBe(before + 1);
  });

  it("a stream that ends resumes from its last id, and the reads stay connected and read nothing", async () => {
    const p = livePage("l3");
    p.mount("s1");
    await waitFor(() => expect(p.opened).toHaveLength(1));
    p.last().send("mark", { cursor: "b.5" }, "b.5");
    await waitFor(() => expect(text("status")).toBe("connected"));
    await pause(50);
    const before = p.calls.health;
    p.last().end();
    await waitFor(() => expect(p.opened).toHaveLength(2), { timeout: 3000 });
    expect(p.last().query("topics_cursor")).toBe("b.5");
    expect(text("status")).toBe("connected");
    expect(p.calls.health).toBe(before);
  });

  it("a reset (the server restarted) reads each read again exactly once and follows from now", async () => {
    const p = livePage("l4");
    p.mount("s1");
    await waitFor(() => expect(p.opened).toHaveLength(1));
    p.last().send("mark", { cursor: "b.3" }, "b.3");
    await waitFor(() => expect(text("health")).toBe("healthy"));
    await pause(LIVE_DEBOUNCE_MS + 50);
    const before = { ...p.calls };
    p.state.health = "incomplete";
    p.last().send("reset", { topics: true });
    p.last().end();
    await waitFor(() => expect(text("health")).toBe("incomplete"));
    await waitFor(() => expect(p.opened).toHaveLength(2));
    await pause(LIVE_DEBOUNCE_MS + 100);
    expect(p.calls.health - before.health).toBe(1);
    expect(p.calls.slots - before.slots).toBe(1);
    expect(p.calls.members - before.members).toBe(1);
    expect(p.last().query("topics_cursor")).toBeNull();
  });

  it("a transient read failure is tried again by the router, keeping the last value and the stream", async () => {
    const p = livePage("l5");
    p.mount("s1");
    await waitFor(() => expect(p.opened).toHaveLength(1));
    p.last().send("mark", { cursor: "b.1" }, "b.1");
    await waitFor(() => expect(text("health")).toBe("healthy"));
    await pause(LIVE_DEBOUNCE_MS + 50);
    const streams = p.opened.length;
    p.state.fails = 1;
    p.state.health = "outage";
    p.last().send(...changed("system:s1", "b.2"));
    await waitFor(() => expect(text("health")).toBe("outage"), { timeout: 3000 });
    // The topic stays held by the other two reads, so the stream stays.
    expect(p.opened).toHaveLength(streams);
  });

  it("a refused read (4xx) shows its error", async () => {
    const p = livePage("l6");
    p.state.fails = 1;
    p.state.status = 404;
    p.mount("s1");
    await waitFor(() => expect(text("health")).toBe("error boom"));
  });

  it("leaving the page drops every topic and closes the stream: every watch is aborted", async () => {
    const p = livePage("l7");
    const { unmount } = p.mount("s1");
    await waitFor(() => expect(p.opened).toHaveLength(1));
    p.last().send("mark", { cursor: "b.1" }, "b.1");
    await waitFor(() => expect(text("health")).toBe("healthy"));
    unmount();
    await pause(100);
    expect(p.opened.every((s) => s.signal.aborted)).toBe(true);
    expect(p.opened).toHaveLength(1);
  });

  it("leaving one page of two keeps the topics the other still reads", async () => {
    const p = livePage("l8");
    const a = p.mount("s1");
    p.mount("s1");
    await waitFor(() => expect(p.opened).toHaveLength(1));
    a.unmount();
    await pause(100);
    expect(p.last().signal.aborted).toBe(false);
  });
});
