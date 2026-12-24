import { describe, it, expect } from "vitest";
import { historyWarning } from "./delete_warning";

// The words a person reads before a delete that takes history from others
// (#3820).
describe("historyWarning", () => {
  const lost = (c: number, s: number) => ({ components_losing_history: c, systems_losing_history: s });
  it("says nothing when nothing loses any", () => {
    expect(historyWarning(lost(0, 0), "component")).toBeNull();
  });
  it("counts who loses history, and says how to keep it", () => {
    expect(historyWarning(lost(1, 0), "component")).toBe(
      "1 other component loses history if you delete this. Everything this component reported about them goes with it. To keep that history, end the relationships and keep this component.",
    );
    expect(historyWarning(lost(3, 1), "outpost")).toBe(
      "3 other components and 1 system lose history if you delete this. Everything this outpost reported about them goes with it. To keep that history, end the relationships and keep this outpost.",
    );
    expect(historyWarning(lost(0, 2), "component")).toMatch(/^2 systems lose history/);
  });
});
