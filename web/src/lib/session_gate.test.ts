import { afterEach, describe, expect, it, vi } from "vitest";
import { gateTurn, meet, noQuestion, onHold, pageHeld, refused, reopen, resetGate, signOut, signedOut, watchOtherTabs, welcome } from "./session_gate";
import { ViewHub } from "./live";

// The gate on its own: who it opens for, and what stops while it is shut. What a
// person sees is SignInBox.test.tsx.
afterEach(() => {
  resetGate();
  localStorage.clear();
});

const shut = () => {
  meet("ann", true);
  void refused(gateTurn());
  expect(pageHeld()).toBe(true);
};

describe("welcome", () => {
  it.each([
    ["the same person", { id: "ann", proven: true }, "ann", true, true],
    ["another id", { id: "ann", proven: true }, "bob", true, false],
    ["the same id, the page's owner not proven", { id: "ann", proven: false }, "ann", true, false],
    ["the same id, the sign-in not proven", { id: "ann", proven: true }, "ann", false, false],
  ])("%s", (_n, was, id, proven, kept) => {
    meet(was.id, was.proven);
    void refused(gateTurn());
    expect(welcome(id, proven)).toBe(kept);
    // Shut until the page has been told who it is, and for good for anyone else.
    expect(pageHeld()).toBe(true);
  });

  it("lets anyone in to a page nobody has been on", () => {
    expect(welcome("bob", false)).toBe(true);
  });

  it("remembers who a page belonged to after they signed out", () => {
    meet("ann", true);
    signedOut();
    expect(welcome("bob", true)).toBe(false);
  });
});

describe("a sign-out in flight", () => {
  it("holds a refusal until its answer is in, then takes it as signed out", async () => {
    meet("ann", true);
    let answer!: (over: boolean) => void;
    const out = signOut(() => new Promise((r) => (answer = r)));
    const verdict = refused(gateTurn());
    expect(pageHeld()).toBe(false);
    answer(true);
    expect(await out).toBe(true);
    expect(await verdict).toBe("over");
    expect(pageHeld()).toBe(false);
  });
});

describe("the live stream", () => {
  it("ends as the gate shuts, stays closed, and opens again with it", async () => {
    const opened: AbortSignal[] = [];
    const hub = new ViewHub({
      open: (_p, signal) => {
        opened.push(signal);
        return new Promise(() => {});
      },
      settleMs: 1,
      firstEventMs: 5,
      fallbackMs: 5,
      onHold,
    });
    const refresh = vi.fn();
    const off = hub.watch(["system:1"], { changed: () => {}, refresh });
    await vi.waitFor(() => expect(opened).toHaveLength(1));
    shut();
    expect(opened[0]!.aborted).toBe(true);
    refresh.mockClear();
    const more = hub.watch(["system:2"], { changed: () => {}, refresh });
    await new Promise((r) => setTimeout(r, 40));
    expect(opened).toHaveLength(1);
    expect(refresh).not.toHaveBeenCalled();
    welcome("ann", true);
    reopen();
    await vi.waitFor(() => expect(opened.length).toBeGreaterThan(1));
    off();
    more();
  });
});

describe("the browser's other tabs", () => {
  // As the browser does it: the value is there by the time the event says so.
  const change = (newValue: string | null, key = "og-user") => {
    if (newValue === null) localStorage.removeItem(key);
    else localStorage.setItem(key, newValue);
    window.dispatchEvent(new StorageEvent("storage", { key, newValue }));
  };
  function watch() {
    const fresh = vi.fn();
    const stop = watchOtherTabs({ fresh });
    return { fresh, stop };
  }

  it("load fresh when somebody else signs in in one of them", () => {
    const { fresh, stop } = watch();
    meet("ann", true);
    change("ann");
    change(null);
    change("bob", "og-collapsed");
    expect(fresh).not.toHaveBeenCalled();
    change("bob");
    expect(fresh).toHaveBeenCalledTimes(1);
    stop();
  });

  it("hear of somebody else as soon as they sign in, before this page has gone", () => {
    meet("ann", true);
    expect(welcome("bob", true)).toBe(false);
    expect(localStorage.getItem("og-user")).toBe("bob");
  });

  it("stay on the sign-in page after a sign-out", () => {
    const { fresh, stop } = watch();
    meet("ann", true);
    signedOut();
    change("bob");
    expect(fresh).not.toHaveBeenCalled();
    stop();
  });

  it("are told who is signed in", () => {
    meet("ann", true);
    expect(localStorage.getItem("og-user")).toBe("ann");
  });

  it("a page Back brings out of memory loads fresh if it was shut or is not theirs", () => {
    const { fresh, stop } = watch();
    const show = () => window.dispatchEvent(Object.assign(new Event("pageshow"), { persisted: true }));
    meet("ann", true);
    show();
    expect(fresh).not.toHaveBeenCalled();
    localStorage.setItem("og-user", "bob");
    show();
    expect(fresh).toHaveBeenCalledTimes(1);
    localStorage.setItem("og-user", "ann");
    shut();
    show();
    expect(fresh).toHaveBeenCalledTimes(2);
    stop();
  });
});

it("a page's own leaving question does not stop a fresh load, and stops any other", () => {
  const ask = vi.fn((e: Event) => e.preventDefault());
  window.addEventListener("beforeunload", ask);
  const leaving = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
  expect(leaving()).toBe(false);
  noQuestion();
  expect(leaving()).toBe(true);
  expect(ask).toHaveBeenCalledTimes(1);
  window.removeEventListener("beforeunload", ask);
});
