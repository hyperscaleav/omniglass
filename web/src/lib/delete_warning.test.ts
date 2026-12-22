import { describe, it, expect } from "vitest";
import { historyWarning } from "./delete_warning";

// The words a person reads before a delete that takes other components'
// history (#3820).
describe("historyWarning", () => {
  it("says nothing when no component loses any", () => {
    expect(historyWarning(0, "component")).toBeNull();
  });
  it("names how many, what goes, and how to keep it", () => {
    expect(historyWarning(1, "component")).toBe(
      "1 other component loses history if you delete this. What this component reported about that component is stored on it, so it goes from its page too. To keep that history, end the relationship and keep this component.",
    );
    expect(historyWarning(3, "outpost")).toBe(
      "3 other components lose history if you delete this. What this outpost's platform component reported about them is stored on it, so it goes from their pages too. To keep that history, end the relationships and keep this outpost.",
    );
  });
});
