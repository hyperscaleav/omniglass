import { describe, it, expect } from "vitest";
import { overrideBody, overrideValue, quorumText, staffingLabel, standardSlotsQuery, swapPath, systemSlotsQuery, type EffectiveSlot } from "./system_slots";

// The staffing line every slots surface reads a quorum through. It is pure, so it
// is tested without a server.
describe("staffingLabel", () => {
  it("reads the quorum against the fill count", () => {
    expect(staffingLabel({ quorum: 2, assigned: 1 })).toBe("Quorum 2, 1 assigned");
  });

  it("says so when a slot wants one and has none", () => {
    expect(staffingLabel({ quorum: 1, assigned: 0 })).toBe("Quorum 1, 0 assigned");
  });

  // Over-staffing is reported, not hidden: a slot with more than its quorum still
  // reads what it wanted beside what it got.
  it("reports a slot filled past its quorum as it stands", () => {
    expect(staffingLabel({ quorum: 1, assigned: 3 })).toBe("Quorum 1, 3 assigned");
  });
});

// One cache namespace per arc, so a standard and a system that share an address
// never collide.
describe("a slot with a quorum of 0 is optional (#3697)", () => {
  it("reads Optional, in the staffing line and as a quorum", () => {
    expect(staffingLabel({ quorum: 0, assigned: 0 })).toBe("Optional, 0 assigned");
    expect(quorumText(0)).toBe("Optional");
    expect(quorumText(2)).toBe("2");
  });

  it("accepts 0 as an override, up to the capacity, and refuses what is not a whole number from 0 to it", () => {
    expect(overrideBody("quorum", "0", 3)).toEqual({ quorum: 0 });
    expect(overrideBody("quorum", " 3 ", 3)).toEqual({ quorum: 3 });
    expect(overrideBody("quorum", "4", 3)).toBe("Quorum is a whole number from 0 to 3. Use 0 to make the slot optional.");
    expect(overrideBody("quorum", "-1", 3)).toContain("from 0 to 3");
    expect(overrideBody("quorum", "", null)).toBe("Quorum is a whole number, 0 or more. Use 0 to make the slot optional.");
    expect(overrideBody("quorum", "2")).toEqual({ quorum: 2 });
  });

  it("keeps the quorum and expected input overrides separate, and draws a quorum of 0 as Optional", () => {
    const r = { quorum: 0, quorum_default: 2, quorum_overridden: true, expected_input: "hdmi1", expected_input_default: "hdmi1" } as EffectiveSlot;
    expect(overrideValue(r, "quorum")).toMatchObject({ value: "0", shown: "Optional", declared: "2", declaredShown: "2", overridden: true });
    expect(overrideValue(r, "expected_input")).toMatchObject({ value: "hdmi1", shown: "hdmi1", overridden: false });
    expect(overrideBody("expected_input", "hdmi3")).toEqual({ expected_input: "hdmi3" });
  });
});

describe("slot cache keys", () => {
  it("keeps the system arc and the standard arc apart", () => {
    expect(systemSlotsQuery.keyFor("meeting-room")).not.toEqual(standardSlotsQuery.keyFor("meeting-room", "local"));
  });
});

// swapPath is the bridge between the console's generic drag-reorder primitive
// (moveItem, listmodel.ts) and the server's only reorder route, a pairwise
// swap of REAL positions. Every "reproduces moveItem" case replays swapPath's
// swaps against a (real position -> occupant) map, then reads the result back
// out in ascending-position order (exactly how the server serves assigned_to,
// #626), so the check is end to end: did the sequence of position swaps this
// function hands to the wire produce the same on-screen order moveItem would
// have, not merely "did some bookkeeping array end up looking right".
function applyByPosition<T>(byPosition: Map<number, T>, path: [number, number][]): T[] {
  const m = new Map(byPosition);
  for (const [a, b] of path) {
    const tmp = m.get(a)!;
    m.set(a, m.get(b)!);
    m.set(b, tmp);
  }
  return [...m.keys()].sort((x, y) => x - y).map((p) => m.get(p)!);
}

describe("swapPath", () => {
  it("is empty when from equals to", () => {
    expect(swapPath([1, 2, 3], 2, 2)).toEqual([]);
  });

  it("returns real position pairs, stepping toward the target", () => {
    expect(swapPath([1, 2, 3], 0, 2)).toEqual([
      [1, 2],
      [2, 3],
    ]);
  });

  it("reproduces moveItem's reorder moving right, on a dense (gap-free) slot", async () => {
    const { moveItem } = await import("./listmodel");
    const list = ["a", "b", "c", "d"];
    const positions = [1, 2, 3, 4];
    const byPosition = new Map(list.map((name, i) => [positions[i], name]));
    expect(applyByPosition(byPosition, swapPath(positions, 0, 3))).toEqual(moveItem(list, 0, 3));
  });

  it("reproduces moveItem's reorder moving left, on a dense (gap-free) slot", async () => {
    const { moveItem } = await import("./listmodel");
    const list = ["a", "b", "c", "d"];
    const positions = [1, 2, 3, 4];
    const byPosition = new Map(list.map((name, i) => [positions[i], name]));
    expect(applyByPosition(byPosition, swapPath(positions, 3, 1))).toEqual(moveItem(list, 3, 1));
  });

  // The real case (#626): an unassign leaves a gap rather than compacting, so
  // a slot's occupied positions are not 1..N. Task 9 review, finding C3: the
  // prior version assumed index i held position i+1, which either swapped an
  // unoccupied position (a 404 against a reorder the operator just
  // performed) or silently reordered the wrong pair.
  it("swaps real positions across a gap, not index-plus-one", () => {
    // Occupants hold positions [1, 3] (position 2 is vacant). Dragging index
    // 0 onto index 1 must swap the REAL positions 1 and 3, never 1 and 2:
    // position 2 holds nobody, and swapping into it 404s.
    expect(swapPath([1, 3], 0, 1)).toEqual([[1, 3]]);
  });

  it("never mentions a vacant position across a multi-step gapped drag", () => {
    // Occupants hold positions [1, 2, 4] (position 3 is vacant).
    const path = swapPath([1, 2, 4], 0, 2);
    for (const [a, b] of path) {
      expect(a).not.toBe(3);
      expect(b).not.toBe(3);
    }
  });

  it("reproduces moveItem's reorder even when positions are gapped", async () => {
    const { moveItem } = await import("./listmodel");
    // Occupants at real positions [1, 2, 4] (position 3 vacant).
    const list = ["one", "two", "four"];
    const positions = [1, 2, 4];
    const byPosition = new Map(list.map((name, i) => [positions[i], name]));
    expect(applyByPosition(byPosition, swapPath(positions, 0, 2))).toEqual(moveItem(list, 0, 2));
  });
});
