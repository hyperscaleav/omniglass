import { describe, it, expect } from "vitest";
import { fireEvent, render, screen } from "../testing/render";
import Freshness from "./Freshness";
import { ago as agoMs, FROZEN_NOW, freezeClock } from "../testing/clock";
import { fmtTime } from "../lib/format";

// How fresh a thing is, the same on every surface (#3633): nothing while it is
// fresh, and a mark that says how long only when it is not.
freezeClock();
const ago = (s: number) => agoMs(s * 1000);

const tipOf = async (el: HTMLElement) => {
  fireEvent.keyDown(document.body, { key: "Tab" });
  el.focus();
  return (await screen.findByRole("tooltip")).textContent!;
};

describe("Freshness", () => {
  it("shows nothing while it is fresh", () => {
    const q = render(() => <Freshness state="fresh" at={ago(13)} now={FROZEN_NOW} />);
    expect(q.container.textContent).toBe("");
    expect(q.container.querySelector("svg")).toBeNull();
  });

  it("shows a clock and a short age once late, in words for a screen reader, with why and when on focus", async () => {
    const q = render(() => <Freshness state="late" at={ago(240)} now={FROZEN_NOW} why="UCC Platform has gone quiet." />);
    const mark = q.getByTestId("freshness");
    expect(mark.textContent).toBe("4m");
    expect(mark.querySelector("svg")).not.toBeNull();
    expect(mark.className).toContain("text-warning");
    expect(mark.getAttribute("aria-label")).toBe("Last reported 4m ago. UCC Platform has gone quiet.");
    const tip = await tipOf(mark);
    expect(tip).toContain("UCC Platform has gone quiet.");
    expect(tip).toContain("Last reported 4m ago");
    expect(tip).toContain(fmtTime(ago(240)));
  });

  it("says missing and for how long, with the last report on focus", async () => {
    const q = render(() => <Freshness state="missing" at={ago(900)} since={ago(300)} now={FROZEN_NOW} />);
    const mark = q.getByTestId("freshness");
    expect(mark.textContent).toBe("missing 5m");
    expect(mark.className).toContain("text-warning");
    expect(await tipOf(mark)).toContain("Last reported 15m ago");
  });

  it("says missing alone when it does not know since when", () => {
    const q = render(() => <Freshness state="missing" now={FROZEN_NOW} />);
    expect(q.getByTestId("freshness").textContent).toBe("missing");
  });

  it("says in grey that it was never reported, in the surface's own word", () => {
    const q = render(() => <Freshness state="never" word="observed" now={FROZEN_NOW} />);
    const mark = q.getByTestId("freshness");
    expect(mark.textContent).toBe("not observed yet");
    expect(mark.className).toContain("text-faint");
  });
});
