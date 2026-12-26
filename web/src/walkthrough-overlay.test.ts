// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";

import { OVERLAY, turnPage } from "../e2e/walkthroughoverlay.mjs";

// The recorder draws its caption into the page, so a reload or a back to another
// document throws it away, and drawing it again made it blink (#4080).

type Overlay = {
  caption: (c: unknown) => void;
  cursor: (c: unknown) => void;
  progress: (p: unknown) => void;
};
const win = window as unknown as { __walkthrough?: Overlay };

const shadow = () => document.querySelector("[data-walkthrough-overlay]")!.shadowRoot!;
const part = (selector: string) => shadow().querySelector<HTMLElement>(selector)!;

// A new document: the old overlay is gone and the init script runs again.
const newDocument = () => {
  document.querySelector("[data-walkthrough-overlay]")?.remove();
  delete win.__walkthrough;
  OVERLAY();
};
const page = { evaluate: async (fn: (a: unknown) => unknown, arg?: unknown) => fn(arg) };
const calls = [
  ["caption", { text: "Reload the page.", n: 2, total: 5 }],
  ["cursor", { x: 40, y: 50, ms: 0 }],
  ["progress", { index: 2, total: 6, frac: 0.5, ms: 1000 }],
];

afterEach(() => {
  document.querySelector("[data-walkthrough-overlay]")?.remove();
  delete win.__walkthrough;
  sessionStorage.clear();
});

describe("a step that leaves the document", () => {
  it("opens the new page with the caption already showing, with no fade", async () => {
    OVERLAY();
    // The style a browser lays the caption out with: no transition in force at
    // the moment it first becomes visible means no fade.
    const laidOut: string[] = [];
    const width = vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) {
      if (this.className === "cap") laidOut.push(`${this.style.opacity} ${this.style.transition}`);
      return 0;
    });
    await turnPage(page, calls, async () => newDocument());
    width.mockRestore();
    expect(part(".cap").style.opacity).toBe("1");
    expect(part(".cap .t").textContent).toBe("Reload the page.");
    expect(laidOut).toEqual(["1 none"]);
    // Later caption changes on this page fade as before.
    expect(part(".cap").style.transition).toBe("");
    expect(part(".cur").style.opacity).toBe("1");
    expect(shadow().querySelectorAll(".bar .seg")).toHaveLength(6);
  });

  // A back inside the app keeps the document, so nothing is left waiting to show
  // on a later page load, which must open with no caption (#4074).
  it("leaves nothing behind for a later page load", async () => {
    OVERLAY();
    await turnPage(page, calls, async () => {});
    newDocument();
    expect(part(".cap").style.opacity).toBe("");
  });

  // The title card's blank document refuses storage; such a step still runs.
  it("runs the step on a page with no storage", async () => {
    OVERLAY();
    const refuse = () => {
      throw new DOMException("no storage here", "SecurityError");
    };
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(refuse);
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(refuse);
    let ran = false;
    await turnPage(page, calls, async () => void (ran = true));
    vi.restoreAllMocks();
    expect(ran).toBe(true);
  });
});
