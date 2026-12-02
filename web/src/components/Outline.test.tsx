import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render } from "@solidjs/testing-library";
import { HealthSlots } from "./Outline";
import { axeViolations } from "../test-axe";

// A place's health counts are glyphs and numbers read as one phrase ("2 healthy,
// 1 degraded"): the wrapper carries that phrase as its name, so it needs a role
// that takes a name (#1970). A span with an aria-label and no role has none.
describe("HealthSlots accessibility (#1970)", () => {
  it("names the counts on an element whose role allows a name", async () => {
    const { container } = render(() => <HealthSlots lights={{ healthy: 2, incomplete: 0, degraded: 1, outage: 0 }} />);
    expect(container.querySelector("[data-testid=health]")).toHaveAttribute("aria-label", "2 healthy, 1 degraded");
    expect(await axeViolations(container, ["aria-prohibited-attr", "aria-allowed-attr", "aria-conditional-attr"])).toEqual([]);
  });
});
