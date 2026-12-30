import { afterEach, describe, expect, it, vi } from "vitest";
import { Show, createSignal, flush } from "solid-js";
import { query, revalidate } from "@solidjs/router";
import { render, screen, waitFor } from "../testing/render";
import { liveRead } from "./live";
import { keyPrefix, readDefaults, revalidated, retryDelay, setRead, useRead, useReads } from "./read";
import { freezeClock } from "../testing/clock";

// A read that answers after a moment, counting its calls; fail makes the next
// answers reject.
function source(name: string, ms = 20) {
  const s = { calls: 0, fail: 0, status: 500 };
  const get = query(async (id: string) => {
    s.calls++;
    await new Promise((r) => setTimeout(r, ms));
    if (s.fail > 0) {
      s.fail--;
      throw { status: s.status, detail: "boom" };
    }
    return { id, n: s.calls };
  }, name);
  return { s, get };
}

const text = (id: string) => screen.getByTestId(id).textContent;

afterEach(() => {
  readDefaults.retry = false;
  vi.useRealTimers();
});

describe("useRead", () => {
  it("is pending until the first answer, then holds the data", async () => {
    const { get } = source("r1");
    render(() => {
      const r = useRead(get, () => ["a"]);
      return <p data-testid="v">{r.isPending ? "loading" : `${r.data?.id}${r.data?.n}`}</p>;
    });
    expect(text("v")).toBe("loading");
    await waitFor(() => expect(text("v")).toBe("a1"));
  });

  it("reads again when its key is revalidated, keeping the data on screen meanwhile", async () => {
    const { get } = source("r2");
    render(() => {
      const r = useRead(get, () => ["a"]);
      return <p data-testid="v">{`${r.data?.n ?? "-"}${r.isFetching ? "*" : ""}`}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("1"));
    revalidate(get.key);
    await waitFor(() => expect(text("v")).toBe("1*"));
    await waitFor(() => expect(text("v")).toBe("2"));
  });

  it("shares one fetch between every reader of a key", async () => {
    const { s, get } = source("r3");
    render(() => {
      const a = useRead(get, () => ["a"]);
      const b = useRead(get, () => ["a"]);
      return <p data-testid="v">{`${a.data?.n ?? "-"}${b.data?.n ?? "-"}`}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("11"));
    expect(s.calls).toBe(1);
  });

  it("shows the error of a failed read, and the data again once it answers", async () => {
    const { s, get } = source("r4");
    s.fail = 1;
    render(() => {
      const r = useRead(get, () => ["a"]);
      return <p data-testid="v">{r.isError ? `error ${(r.error as { detail: string }).detail}` : r.isPending ? "loading" : `ok ${r.data?.n}`}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("error boom"));
    revalidate(get.key);
    await waitFor(() => expect(text("v")).toBe("ok 2"));
  });

  it("tries a failed read again with backoff before its error shows, but never a refusal", async () => {
    readDefaults.retry = 2;
    const { s, get } = source("r5", 0);
    s.fail = 2;
    render(() => {
      const r = useRead(get, () => ["a"]);
      return <p data-testid="v">{r.isError ? "error" : r.isPending ? "loading" : `ok ${r.data?.n}`}</p>;
    });
    await waitFor(() => expect(s.calls).toBe(1));
    expect(text("v")).toBe("loading");
    await waitFor(() => expect(text("v")).toBe("ok 3"), { timeout: retryDelay(0) + retryDelay(1) + 1000 });

    const denied = source("r5d", 0);
    denied.s.fail = 1;
    denied.s.status = 403;
    readDefaults.retry = true;
    render(() => {
      const r = useRead(denied.get, () => ["a"]);
      return <p data-testid="d">{r.isError ? "refused" : "loading"}</p>;
    });
    await waitFor(() => expect(text("d")).toBe("refused"));
    expect(denied.s.calls).toBe(1);
  }, 10_000);

  // A page often has two readers of one list. The first to give up used to
  // clear the count they share, so the second started it again, and the page
  // read a failing list for good with the second reader loading (#3667).
  it("gives up for every reader of a key at once, and stops reading", async () => {
    readDefaults.retry = 1;
    const { s, get } = source("r5s", 0);
    s.fail = 100;
    render(() => {
      const rs = [useRead(get, () => ["a"]), useRead(get, () => ["a"]), useRead(get, () => ["a"])];
      return <p data-testid="v">{rs.map((r) => (r.isError ? "error" : r.isPending ? "loading" : `ok ${r.data?.n}`)).join(" ")}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("error error error"), { timeout: retryDelay(0) + 1000 });
    expect(s.calls).toBe(2);
    await new Promise((r) => setTimeout(r, retryDelay(0) + 300));
    expect(s.calls).toBe(2);

    // Asked again, it starts over: one retry more, then the answer.
    s.fail = 1;
    revalidate(get.key);
    await waitFor(() => expect(text("v")).toBe("ok 4 ok 4 ok 4"), { timeout: retryDelay(0) + 1000 });
  }, 10_000);

  it("keeps trying for the readers that stay when one leaves during the wait", async () => {
    readDefaults.retry = 1;
    const { s, get } = source("r5l", 0);
    s.fail = 1;
    const [both, setBoth] = createSignal(true);
    const Leaver = () => {
      const r = useRead(get, () => ["a"]);
      return <i>{r.isError ? "error" : ""}</i>;
    };
    render(() => {
      const r = useRead(get, () => ["a"]);
      return <p><b data-testid="v">{r.isPending ? "loading" : `ok ${r.data?.n}`}</b><Show when={both()}><Leaver /></Show></p>;
    });
    await waitFor(() => expect(s.calls).toBe(1));
    await new Promise((r) => setTimeout(r, 50));
    setBoth(false);
    await waitFor(() => expect(text("v")).toBe("ok 2"), { timeout: retryDelay(0) + 1000 });
  }, 10_000);

  // The count of a page that was left midway must not cost the next visit a try.
  it("starts the count over once every reader has left", async () => {
    readDefaults.retry = 1;
    const { s, get } = source("r5g", 0);
    s.fail = 100;
    const [on, setOn] = createSignal(true);
    const Reader = () => {
      const r = useRead(get, () => ["a"]);
      return <b data-testid="v">{r.isError ? "error" : r.isPending ? "loading" : `ok ${r.data?.n}`}</b>;
    };
    render(() => <Show when={on()}><Reader /></Show>);
    await waitFor(() => expect(s.calls).toBe(1));
    await new Promise((r) => setTimeout(r, 50));
    setOn(false);
    await new Promise((r) => setTimeout(r, retryDelay(0) + 200));
    expect(s.calls).toBe(1);

    s.fail = 1;
    setOn(true);
    await waitFor(() => expect(text("v")).toBe("ok 3"), { timeout: retryDelay(0) + 1000 });
  }, 10_000);

  it("a reader that never retries leaves the retries of the others alone", async () => {
    readDefaults.retry = 2;
    const { s, get } = source("r5n", 0);
    s.fail = 2;
    render(() => {
      const once = useRead(get, () => ["a"], { retry: false });
      const more = useRead(get, () => ["a"]);
      return <p data-testid="v">{[once, more].map((r) => (r.isError ? "error" : r.isPending ? "loading" : `ok ${r.data?.n}`)).join(" ")}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("error loading"));
    await waitFor(() => expect(text("v")).toBe("ok 3 ok 3"), { timeout: retryDelay(0) + retryDelay(1) + 1000 });
  }, 10_000);

  it("reads nothing while its arguments are off, and starts once they are on", async () => {
    const { s, get } = source("r6");
    const [on, setOn] = createSignal(false);
    render(() => {
      const r = useRead(get, () => on() && ["a"]);
      return <p data-testid="v">{r.isPending ? (r.isLoading ? "loading" : "off") : `${r.data?.n}`}</p>;
    });
    await new Promise((r) => setTimeout(r, 40));
    expect(text("v")).toBe("off");
    expect(s.calls).toBe(0);
    setOn(true);
    await waitFor(() => expect(text("v")).toBe("1"));
  });

  it("starts a new key from nothing, or from the last answer with keepPrevious", async () => {
    const { get } = source("r7", 60);
    const [id, setId] = createSignal("a");
    render(() => {
      const fresh = useRead(get, () => [id()]);
      const kept = useRead(get, () => [id()], { keepPrevious: true });
      return <p data-testid="v">{`${fresh.data?.id ?? "-"} ${kept.data?.id ?? "-"}`}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("a a"));
    setId("b");
    await waitFor(() => expect(text("v")).toBe("- a"));
    await waitFor(() => expect(text("v")).toBe("b b"));
  });

  // Solid 2's async memo would hold the id's other readers until the fetch
  // lands; the read waits on its own (ADR-3446).
  it("holds nothing: a change that moves the read shows everywhere else at once", async () => {
    const { get } = source("r8", 100);
    const [id, setId] = createSignal("a");
    render(() => {
      const r = useRead(get, () => [id()]);
      return (
        <p>
          <span data-testid="k">{id()}</span>
          <span data-testid="v">{r.data?.id ?? "-"}</span>
        </p>
      );
    });
    await waitFor(() => expect(text("v")).toBe("a"));
    setId("b");
    flush();
    await new Promise((r) => setTimeout(r, 10));
    expect(text("k")).toBe("b");
    expect(text("v")).toBe("-");
    await waitFor(() => expect(text("v")).toBe("b"));
  });

  it("re-reads on its interval while the tab is visible, and not while it is hidden", async () => {
    const { s, get } = source("r9", 0);
    let hidden = false;
    const vis = vi.spyOn(document, "visibilityState", "get").mockImplementation(() => (hidden ? "hidden" : "visible"));
    try {
      render(() => {
        const r = useRead(get, () => ["a"], { refetchInterval: 50 });
        return <p data-testid="v">{r.data?.n ?? "-"}</p>;
      });
      await waitFor(() => expect(s.calls).toBeGreaterThanOrEqual(3));
      hidden = true;
      await new Promise((r) => setTimeout(r, 60));
      const at = s.calls;
      await new Promise((r) => setTimeout(r, 200));
      expect(s.calls).toBe(at);
    } finally {
      vis.mockRestore();
    }
  });

  // The tab coming back into view reads again what it shows, as the console
  // always has: a page left open behind another tab is fresh when you return.
  // staleTime holds that off for an answer younger than it, and a read can opt
  // out.
  it("reads again when the tab comes back into view, unless its answer is fresh or it opts out", async () => {
    const a = source("r11", 0);
    const b = source("r12", 0);
    const c = source("r13", 0);
    let hidden = false;
    const vis = vi.spyOn(document, "visibilityState", "get").mockImplementation(() => (hidden ? "hidden" : "visible"));
    try {
      render(() => {
        const ra = useRead(a.get, () => ["a"]);
        const rb = useRead(b.get, () => ["b"], { staleTime: 60_000 });
        const rc = useRead(c.get, () => ["c"], { refetchOnFocus: false });
        return <p data-testid="v">{`${ra.data?.n ?? "-"}${rb.data?.n ?? "-"}${rc.data?.n ?? "-"}`}</p>;
      });
      await waitFor(() => expect(text("v")).toBe("111"));
      hidden = true;
      document.dispatchEvent(new Event("visibilitychange"));
      await new Promise((r) => setTimeout(r, 10));
      expect([a.s.calls, b.s.calls, c.s.calls]).toEqual([1, 1, 1]);
      hidden = false;
      document.dispatchEvent(new Event("visibilitychange"));
      await waitFor(() => expect(text("v")).toBe("211"));
      expect([a.s.calls, b.s.calls, c.s.calls]).toEqual([2, 1, 1]);
    } finally {
      vis.mockRestore();
    }
  });

  // A reader that mounts after a key has answered starts with that answer, as
  // TanStack's cache gave it: a guard that waited for a read lets the page under
  // it see the same read filled on its first render (#3446).
  it("starts a new reader of a key that has answered from that answer", async () => {
    const { get } = source("r14", 0);
    const [second, setSecond] = createSignal(false);
    const firstRender: unknown[] = [];
    render(() => {
      const a = useRead(get, () => ["a"]);
      return (
        <>
          <p data-testid="v">{a.data?.n ?? "-"}</p>
          {second() &&
            (() => {
              const b = useRead(get, () => ["a"]);
              firstRender.push(b.data?.n, b.isPending);
              return <p data-testid="w">{b.data?.n ?? "-"}</p>;
            })()}
        </>
      );
    });
    await waitFor(() => expect(text("v")).toBe("1"));
    setSecond(true);
    flush();
    expect(firstRender).toEqual([1, false]);
    expect(text("w")).toBe("1");
  });

  it("starts from the held answer when its key moves to one that has answered", async () => {
    const { get } = source("r15", 0);
    const [id, setId] = createSignal("a");
    render(() => {
      useRead(get, () => ["b"]);
      const r = useRead(get, () => [id()]);
      return <p data-testid="v">{r.data?.id ?? "-"}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("a"));
    setId("b");
    flush();
    expect(text("v")).toBe("b");
  });

  it("refetch reads its key again", async () => {
    const { s, get } = source("r10", 0);
    let refetch!: () => void;
    render(() => {
      const r = useRead(get, () => ["a"]);
      refetch = r.refetch;
      return <p data-testid="v">{r.data?.n ?? "-"}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("1"));
    refetch();
    await waitFor(() => expect(text("v")).toBe("2"));
    expect(s.calls).toBe(2);
  });
});

describe("keyPrefix", () => {
  const telemetry = query(async (component: string, metric: string) => `${component}/${metric}`, "telemetry");
  it("matches every read that starts with its arguments, and no other", () => {
    const p = keyPrefix(telemetry, "projector-1");
    expect(telemetry.keyFor("projector-1", "power").startsWith(p)).toBe(true);
    expect(telemetry.keyFor("projector-1", "input").startsWith(p)).toBe(true);
    expect(telemetry.keyFor("projector-10", "power").startsWith(p)).toBe(false);
  });
  it("with no arguments is the source's name", () => {
    expect(keyPrefix(telemetry)).toBe("telemetry");
    expect(keyPrefix(telemetry)).toBe(telemetry.key);
  });
});

describe("useReads", () => {
  it("follows one read per item of a list that can grow and shrink", async () => {
    const { s, get } = source("rs1", 0);
    const [ids, setIds] = createSignal(["a", "b"]);
    render(() => {
      const reads = useReads(get, () => ids().map((id) => [id] as const));
      return <p data-testid="v">{reads().map((r) => r.data?.id ?? "-").join(",")}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("a,b"));
    setIds(["a", "b", "c"]);
    await waitFor(() => expect(text("v")).toBe("a,b,c"));
    setIds(["a"]);
    await waitFor(() => expect(text("v")).toBe("a"));
    expect(s.calls).toBe(3);
  });

  it("keeps each item's last answer while its new arguments load, with keepPrevious", async () => {
    const { get } = source("rs2", 30);
    const [suffix, setSuffix] = createSignal("1");
    render(() => {
      const reads = useReads(get, () => ["a", "b"].map((id) => [id + suffix()] as const), { keepPrevious: true });
      return <p data-testid="v">{reads().map((r) => r.data?.id ?? "-").join(",")}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("a1,b1"));
    setSuffix("2");
    flush();
    expect(text("v")).toBe("a1,b1");
    await waitFor(() => expect(text("v")).toBe("a2,b2"));
  });
});

describe("revalidated", () => {
  // A write that waits on its refresh (to open the new row, say) finds every
  // read on screen under the key already answered again, as awaiting
  // TanStack's invalidateQueries did.
  it("resolves once every read on screen under the key has answered again", async () => {
    const a = source("rf1", 30);
    const b = source("rf2", 30);
    render(() => {
      const ra = useRead(a.get, () => ["x"]);
      const rb = useRead(b.get, () => ["y"]);
      return <p data-testid="v">{`${ra.data?.n ?? "-"}${rb.data?.n ?? "-"}`}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("11"));
    await revalidated(a.get.key);
    flush();
    expect(text("v")).toBe("21");
    expect(b.s.calls).toBe(1);
  });

  it("does not wait on a read whose reader has gone", async () => {
    const never = query(() => new Promise<number>(() => {}), "rf3");
    const r = render(() => {
      useRead(never, () => [] as const);
      return null;
    });
    flush();
    r.unmount();
    await revalidated();
  });
});

describe("setRead", () => {
  // A write that knows the new answer (an inline create knows the row it made)
  // sets it, then reads the key again to agree with the server. Every reader
  // shows the set answer at once, and the server's once it lands, as
  // TanStack's setQueryData then invalidateQueries did.
  const written = async (name: string) => {
    const { s, get } = source(name, 200);
    render(() => {
      const r = useRead(get, () => ["a"]);
      return <p data-testid="v">{`${r.data?.n ?? "-"}${r.isFetching ? "*" : ""}`}</p>;
    });
    await waitFor(() => expect(text("v")).toBe("1"));
    setRead(get, ["a"], { id: "a", n: 99 });
    revalidate(get.key);
    flush();
    expect(text("v")).toBe("99*");
    await waitFor(() => expect(text("v")).toBe("2"));
    expect(s.calls).toBe(2);
  };

  it("shows the set answer at once, then the server's", () => written("sr1"));

  // The router tells readers by moving a stamp taken from the clock. Two moves
  // in one moment must not cancel out when the clock reads the same both times.
  describe("on a clock that stands still", () => {
    freezeClock();
    it("shows the set answer at once, then the server's", () => written("sr2"));
  });
});

// A failed live read ends its stream, so reading its key again has to start a
// new one (#4398): without that the retry, and a Retry button, ask nothing.
describe("useRead, a live read that failed", () => {
  function liveSource(name: string, fail: number) {
    const s = { calls: 0, fail };
    const get = liveRead(name, async (id: string) => {
      s.calls++;
      if (s.fail > 0) {
        s.fail--;
        throw { status: 502, detail: "boom" };
      }
      return { id, n: s.calls };
    }, () => []);
    return { s, get };
  }
  const show = (get: ReturnType<typeof liveSource>["get"], out: { refetch?: () => void }) =>
    render(() => {
      const r = useRead(get, () => ["a"]);
      const other = useRead(get, () => ["a"]);
      out.refetch = () => r.refetch();
      return <p data-testid="v">{[r, other].map((x) => (x.isError ? "error" : x.isPending ? "loading" : `ok ${x.data?.n}`)).join(" ")}</p>;
    });

  it("is tried again after the backoff", async () => {
    readDefaults.retry = 2;
    const { s, get } = liveSource("live-r1", 1);
    show(get, {});
    await waitFor(() => expect(text("v")).toBe("ok 2 ok 2"), { timeout: retryDelay(0) + 1000 });
    expect(s.calls).toBe(2);
  });

  it("is asked again by refetch once its error shows", async () => {
    const { get } = liveSource("live-r2", 1);
    const out: { refetch?: () => void } = {};
    show(get, out);
    await waitFor(() => expect(text("v")).toBe("error error"));
    out.refetch!();
    await waitFor(() => expect(text("v")).toBe("ok 2 ok 2"));
  });
});
