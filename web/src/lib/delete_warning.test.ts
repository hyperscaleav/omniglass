import { describe, it, expect } from "vitest";
import { historyWarning } from "./delete_warning";

// The words a person reads before a delete that takes history from others
// (#3820).
const lost = (c: number, s: number, empty = 0) => ({ components_losing_history: c, systems_losing_history: s, systems_with_empty_slot: empty });

describe("historyWarning", () => {
  it("says why the server would refuse, and nothing else", () => {
    const why = "1 component outside your access would lose history. Ask someone who can edit it.";
    expect(historyWarning({ ...lost(4, 0), refusal: why }, "component")).toEqual({ text: why, refused: true });
  });
  it("says nothing when nothing loses any", () => {
    expect(historyWarning(lost(0, 0), "component")).toBeNull();
  });
  it("counts who loses history, and says how to keep it", () => {
    expect(historyWarning(lost(1, 0), "component")?.text).toBe(
      "1 other component loses history if you delete this. Everything this component reported about them goes with it. To keep that history, end the relationships and keep this component.",
    );
    expect(historyWarning(lost(3, 1), "outpost")?.text).toBe(
      "3 other components and 1 system lose history if you delete this. Everything this outpost reported about them goes with it. To keep that history, end the relationships and keep this outpost.",
    );
    expect(historyWarning(lost(0, 2), "component")?.text).toMatch(/^2 systems lose history/);
  });
  it("counts the systems a service leaves with an empty slot", () => {
    expect(historyWarning(lost(2, 212, 212), "component")?.text).toBe(
      "2 other components and 212 systems lose history if you delete this. Everything this component reported about them goes with it. To keep that history, end the relationships and keep this component. 212 systems will have an empty slot.",
    );
    expect(historyWarning(lost(0, 0, 1), "component")).toEqual({ text: "1 system will have an empty slot if you delete this." });
  });
});
