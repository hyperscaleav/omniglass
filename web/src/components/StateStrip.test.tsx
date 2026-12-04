import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render } from "@solidjs/testing-library";
import StateStrip from "./StateStrip";

afterEach(cleanup);

const segments = [
  { value: "on", weight: 0.25 },
  { value: "off", weight: 0.75 },
];
const bar = (c: HTMLElement) => c.querySelector(".og-statestrip > div > *") as HTMLElement;

describe("StateStrip", () => {
  it("draws a segment per stretch on a rounded grey track, weighted by its share", () => {
    const { container } = render(() => <StateStrip segments={segments} tone={(v) => `tone-${v}`} />);
    const b = bar(container);
    expect(b.className).toContain("rounded-full");
    expect(b.className).toContain("bg-base-300");
    const segs = [...b.children] as HTMLElement[];
    expect(segs.map((s) => s.className)).toEqual(["tone-on", "tone-off"]);
    expect(segs[1].style.flex).toContain("0.75");
  });

  it("takes its own track (#3094): a trend's strip sits on no track, a hairline between segments", () => {
    const { container } = render(() => <StateStrip segments={segments} tone={(v) => `tone-${v}`} track="gap-px rounded-sm" />);
    const b = bar(container);
    expect(b.className).toContain("gap-px");
    expect(b.className).not.toContain("bg-base-300");
    expect(b.className).not.toContain("rounded-full");
  });
});
