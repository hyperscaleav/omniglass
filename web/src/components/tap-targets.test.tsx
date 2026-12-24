import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render } from "../testing/render";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import Button from "./Button";
import InfoTip from "./InfoTip";
import { Info } from "./icons";

afterEach(cleanup);

// A small icon needs a tap area of at least 24 by 24 pixels (#3938). The
// primitives carry it, so every place that uses them gets it. jsdom has no
// layout: e2e/phone-tap-targets.spec.ts measures the real thing.
const button = (ui: Parameters<typeof render>[0]) => render(ui).container.querySelector("button")!;

describe("small icon controls carry the og-tap hit area", () => {
  it("InfoTip's (i)", () => {
    expect(button(() => <InfoTip text="help" />).classList).toContain("og-tap");
  });

  it("InfoTip with a trigger of its own, keeping its class", () => {
    const b = button(() => <InfoTip text="help" label="rung" class="badge">r</InfoTip>);
    expect(b.classList).toContain("og-tap");
    expect(b.classList).toContain("badge");
  });

  for (const title of [undefined, "Remove"]) {
    it(`a square Button${title ? " with a tooltip" : ""}`, () => {
      expect(button(() => <Button square icon={Info} label="x" title={title} />).classList).toContain("og-tap");
    });
  }

  it("a labelled Button does not", () => {
    expect(button(() => <Button icon={Info}>Save</Button>).classList).not.toContain("og-tap");
  });

  it("the stylesheet grows the area to 24px and never shrinks a larger one", () => {
    const css = readFileSync(join(__dirname, "..", "app.css"), "utf8");
    expect(css).toMatch(/\.og-tap::after \{[^}]*position: absolute;[^}]*inset: min\(0px, calc\(50% - 12px\)\);[^}]*z-index: 1;/);
  });
});
