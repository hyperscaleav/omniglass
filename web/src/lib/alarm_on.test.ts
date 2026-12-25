import { describe, it, expect } from "vitest";
import { slotWorth } from "./alarm_on";

// What a slot adds to an alarm row's "on" cell (#4050): only what the
// component's label does not already say.
describe("slotWorth", () => {
  it("keeps a slot that says something the label does not", () => {
    expect(slotWorth("UCC Platform", "Meeting service")).toBe("Meeting service");
    expect(slotWorth("hq-mr75-1-main-display-1", "Main Display")).toBe("Main Display");
  });
  it("drops a slot that is the same word as the label, in any case", () => {
    expect(slotWorth("Main Display", "Main Display")).toBe("");
    expect(slotWorth("main  display", "Main Display")).toBe("");
  });
  it("drops a slot that is the label with a number after it", () => {
    expect(slotWorth("Main Display 2", "Main Display")).toBe("");
    expect(slotWorth("Main Display2", "Main Display")).toBe("");
  });
  it("keeps several slots and drops only the ones the label says", () => {
    expect(slotWorth("Main Display 2", "Main Display, Source")).toBe("Source");
  });
  it("says nothing for no slot", () => {
    expect(slotWorth("Main Display", "")).toBe("");
  });
});
