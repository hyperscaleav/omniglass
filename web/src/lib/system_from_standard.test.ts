import { describe, expect, it } from "vitest";
import { pinnedFills, createdNote, systemFromStandardBody, standardSystemNeeds } from "./system_from_standard";

const slot = (name: string, over: Partial<{ label: string; quorum: number; capacity: number; pinned_products: string[]; alternate: string }> = {}) => ({
  name, label: over.label ?? name, quorum: over.quorum ?? 1, capacity: over.capacity, pinned_products: over.pinned_products ?? [], alternate: over.alternate,
});

describe("what a system created from a standard gets", () => {
  it("staffs each slot pinning exactly one product to its quorum, capped by capacity, and leaves the rest empty", () => {
    const fills = pinnedFills([
      slot("main-display", { label: "Main Display", pinned_products: ["boreal-edge-55"] }),
      slot("speakers", { quorum: 4, capacity: 2, pinned_products: ["speaker-1"] }),
      slot("video-bar"),
      slot("panel", { pinned_products: ["a", "b"] }),
    ]);
    expect(fills).toEqual([
      { slot: "main-display", label: "Main Display", count: 1, product: "boreal-edge-55", alternate: undefined },
      { slot: "speakers", label: "speakers", count: 2, product: "speaker-1", alternate: undefined },
      { slot: "video-bar", label: "video-bar", count: 0, product: undefined, alternate: undefined },
      { slot: "panel", label: "panel", count: 0, product: undefined, alternate: undefined },
    ]);
  });

  it("posts the standard, its type and only the addresses given, by slot", () => {
    expect(systemFromStandardBody({ standard: "mr55", systemType: "meeting", location: "hq.f2", name: " ", label: "Room B", outpost: "", addresses: {} })).toEqual({
      standard: "mr55", system_type: "meeting", location: "hq.f2", name: undefined, label: "Room B", outpost: undefined, attach: undefined,
    });
    expect(systemFromStandardBody({ standard: "mr55", systemType: "", location: "", name: "", label: "", outpost: "edge", addresses: { "main-display": ["", "10.0.0.2"], bar: [""] } }).attach).toEqual({
      "main-display": [{}, { host: "10.0.0.2" }],
    });
  });

  it("asks for the system set, and endpoint:create when an address is given", () => {
    const set = [["system", "create"], ["system", "read"], ["system", "update"], ["component", "create"], ["component", "update"]];
    expect(standardSystemNeeds(false)).toEqual(set);
    expect(standardSystemNeeds(true)).toEqual([...set, ["endpoint", "create"]]);
  });

  it("says what landed in plain words", () => {
    expect(createdNote({ components: [{}], empty_slots: ["a", "b", "c"] })).toBe("System created with 1 component. 3 slots have no component yet.");
    expect(createdNote({ components: [{}, {}], empty_slots: [] })).toBe("System created with 2 components.");
    expect(createdNote({ components: [], empty_slots: ["a"] })).toBe("System created. 1 slot has no component yet.");
  });
});
