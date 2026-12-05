import { describe, expect, it } from "vitest";
import { createdNote, preselected, slotCount, slotProducts, standardSystemNeeds, systemFromStandardBody } from "./system_from_standard";

// Creating a system from a standard walks its slots (#3289, ruled 2026-12-05):
// each slot offers the products it takes, a single pin comes pre-selected, and
// the operator may leave any slot empty.

const slot = (name: string, over: Partial<{ quorum: number; capacity: number; accepted_types: string[]; pinned_products: string[] }> = {}) => ({
  name, label: name, quorum: over.quorum ?? 1, capacity: over.capacity, accepted_types: over.accepted_types ?? [], pinned_products: over.pinned_products ?? [],
});
const products = [
  { name: "edge-55", component_type: "display" },
  { name: "edge-65", component_type: "display" },
  { name: "wall-1", component_type: "video-wall" },
  { name: "bar-1", component_type: "video-bar" },
];
const types = [{ name: "display" }, { name: "video-wall", parent: "display" }, { name: "video-bar" }];

describe("what a slot offers", () => {
  it("offers its pins when it pins any, pre-selecting a single one", () => {
    expect(slotProducts(slot("a", { pinned_products: ["edge-55"] }), products, types).map((p) => p.name)).toEqual(["edge-55"]);
    expect(preselected(slot("a", { pinned_products: ["edge-55"] }))).toBe("edge-55");
    expect(slotProducts(slot("b", { pinned_products: ["edge-65", "edge-55"] }), products, types).map((p) => p.name)).toEqual(["edge-65", "edge-55"]);
    expect(preselected(slot("b", { pinned_products: ["edge-65", "edge-55"] }))).toBe("");
  });

  it("offers every product of an accepted type or a subtype of one, and every product when it accepts any", () => {
    expect(slotProducts(slot("c", { accepted_types: ["display"] }), products, types).map((p) => p.name)).toEqual(["edge-55", "edge-65", "wall-1"]);
    expect(slotProducts(slot("d", { accepted_types: ["video-bar"] }), products, types).map((p) => p.name)).toEqual(["bar-1"]);
    expect(slotProducts(slot("e"), products, types)).toHaveLength(4);
  });

  it("gets its quorum of components, at least one, capped by its capacity", () => {
    expect(slotCount(slot("a"))).toBe(1);
    expect(slotCount(slot("a", { quorum: 4, capacity: 2 }))).toBe(2);
    expect(slotCount(slot("a", { quorum: 0 }))).toBe(1);
  });
});

describe("what the create posts", () => {
  it("posts the product per slot chosen, and only the addresses given", () => {
    expect(systemFromStandardBody({ standard: "mr55", systemType: "meeting", location: "hq.f2", name: " ", label: "Room B", outpost: "", products: { "main-display": "edge-55", "video-bar": "" }, addresses: {} })).toEqual({
      standard: "mr55", system_type: "meeting", location: "hq.f2", name: undefined, label: "Room B", outpost: undefined, slots: { "main-display": { product: "edge-55" } },
    });
    expect(systemFromStandardBody({ standard: "mr55", systemType: "", location: "", name: "", label: "", outpost: "edge", products: { "main-display": "edge-55" }, addresses: { "main-display": ["", "10.0.0.2"], "video-bar": ["10.0.0.3"] } }).slots).toEqual({
      "main-display": { product: "edge-55", attach: [{}, { host: "10.0.0.2" }] },
    });
    expect(systemFromStandardBody({ standard: "mr55", systemType: "", location: "", name: "", label: "", outpost: "", products: {}, addresses: {} }).slots).toBeUndefined();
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
