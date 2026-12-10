import { afterEach, describe, expect, it, vi } from "vitest";
import { createSignal, flush } from "solid-js";
import { query, revalidate } from "@solidjs/router";
import { render, screen, waitFor } from "../testing/render";
import { readDefaults, retryDelay, useRead } from "./read";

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
