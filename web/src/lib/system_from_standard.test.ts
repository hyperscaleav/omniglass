import { describe, expect, it } from "vitest";
import { createdNote, pick, pickingNote, preselect, slotCount, slotProducts, standardSystemNeeds, systemFromStandardBody, takesProducts } from "./system_from_standard";

// Creating a system from a standard walks its slots (#3289, ruled 2026-12-05):
// each slot offers the products it takes, a single pin comes pre-selected, and
// the operator may leave any slot empty.

const slot = (name: string, over: Partial<{ quorum: number; capacity: number; accepted_types: string[]; pinned_products: string[]; alternate: string }> = {}) => ({
  name, label: name, quorum: over.quorum ?? 1, capacity: over.capacity, accepted_types: over.accepted_types ?? [], pinned_products: over.pinned_products ?? [], alternate: over.alternate,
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
    expect(slotProducts(slot("b", { pinned_products: ["edge-65", "edge-55"] }), products, types).map((p) => p.name)).toEqual(["edge-65", "edge-55"]);
    expect(preselect([slot("a", { pinned_products: ["edge-55"] }), slot("b", { pinned_products: ["edge-65", "edge-55"] })])).toEqual({ a: "edge-55" });
    // A pin is offered by name before the product list answers.
    expect(slotProducts(slot("a", { pinned_products: ["edge-55"] }), [], types).map((p) => p.name)).toEqual(["edge-55"]);
  });

  it("pre-selects one alternate per choice, a complete one first", () => {
    const kiosk = [
      slot("screen", { pinned_products: ["edge-55"], alternate: "face/panel" }),
      slot("tile-a", { pinned_products: ["edge-65"], alternate: "face/wall" }),
      slot("tile-b", { pinned_products: ["edge-65"], alternate: "face/wall" }),
      slot("tile-c", { alternate: "face/wall" }),
    ];
    expect(preselect(kiosk)).toEqual({ screen: "edge-55" });
    // Choosing in the wall alternate answers it: the screen clears, the wall's single pins come chosen.
    expect(pick(kiosk, { screen: "edge-55", "tile-a": "", "tile-b": "", "tile-c": "" }, "tile-c", "edge-55")).toEqual({ screen: "", "tile-a": "edge-65", "tile-b": "edge-65", "tile-c": "edge-55" });
    const lobby = [slot("screen", { pinned_products: ["edge-55"], alternate: "sign/panel" }), slot("tiles", { pinned_products: ["edge-65"], alternate: "sign/wall" })];
    expect(preselect(lobby)).toEqual({ screen: "edge-55" });
    // Choosing in the other alternate clears the first.
    expect(pick(lobby, { screen: "edge-55", tiles: "" }, "tiles", "edge-65")).toEqual({ screen: "", tiles: "edge-65" });
    expect(pick(lobby, { screen: "edge-55" }, "screen", "")).toEqual({ screen: "" });
  });

  it("offers every product of an accepted type or a subtype of one, and every product when it accepts any", () => {
    expect(slotProducts(slot("c", { accepted_types: ["display"] }), products, types).map((p) => p.name)).toEqual(["edge-55", "edge-65", "wall-1"]);
    expect(slotProducts(slot("d", { accepted_types: ["video-bar"] }), products, types).map((p) => p.name)).toEqual(["bar-1"]);
    expect(slotProducts(slot("e"), products, types)).toHaveLength(4);
  });

  it("offers no service, and leaves out a slot only a service fits: it fills when the service is linked", () => {
    const withCloud = [...products, { name: "cloud", component_type: "ucc-service", kind: "service" }];
    const t = [...types, { name: "service" }, { name: "ucc-service", parent: "service" }];
    expect(slotProducts(slot("any"), withCloud, t).map((p) => p.name)).not.toContain("cloud");
    const takes = (over: Parameters<typeof slot>[1]) => takesProducts(slot("s", over), withCloud, t);
    expect(takes({ accepted_types: ["service"] })).toBe(false);
    expect(takes({ pinned_products: ["cloud"] })).toBe(false);
    expect(takes({ accepted_types: ["ucc-service", "display"] })).toBe(true);
    expect(takes({ accepted_types: ["projector"] })).toBe(true);
    expect(takes({})).toBe(true);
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
      standard_id: "mr55", system_type_id: "meeting", location: "hq.f2", name: undefined, label: "Room B", outpost: undefined, slots: { "main-display": { product: "edge-55" } },
    });
    expect(systemFromStandardBody({ standard: "mr55", systemType: "", location: "", name: "", label: "", outpost: "edge", products: { "main-display": "edge-55" }, addresses: { "main-display": ["", "10.0.0.2"], "video-bar": ["10.0.0.3"] } }).slots).toEqual({
      "main-display": { product: "edge-55", attach: [{}, { host: "10.0.0.2" }] },
    });
    expect(systemFromStandardBody({ standard: "mr55", systemType: "", location: "", name: "", label: "", outpost: "", products: {}, addresses: {} }).slots).toBeUndefined();
  });

  it("asks the component set only when a slot is given a product, and endpoint:create when an address is given", () => {
    const set = [["system", "create"], ["system", "read"], ["system", "update"], ["component", "create"], ["component", "read"], ["component", "update"]];
    expect(standardSystemNeeds({ chosen: false, address: false })).toEqual([["system", "create"]]);
    expect(standardSystemNeeds({ chosen: true, address: false })).toEqual(set);
    expect(standardSystemNeeds({ chosen: true, address: true })).toEqual([...set, ["endpoint", "create"]]);
  });

  it("names the reads picking products needs, without blocking the create", () => {
    expect(pickingNote(true, true)).toBe("");
    expect(pickingNote(false, true)).toBe("Picking products needs product:read.");
    expect(pickingNote(true, false)).toBe("Picking products needs component_type:read.");
    expect(pickingNote(false, false)).toBe("Picking products needs product:read and component_type:read.");
  });

  it("says what landed in plain words", () => {
    expect(createdNote({ components: [{}], empty_slots: ["a", "b", "c"] })).toBe("System created with 1 component. 3 slots are still empty.");
    expect(createdNote({ components: [{}, {}], empty_slots: [] })).toBe("System created with 2 components.");
    expect(createdNote({ components: [], empty_slots: ["a"] })).toBe("System created. 1 slot is still empty.");
    // A create given no slots answers no empty_slots; the walk knows every slot is empty.
    expect(createdNote({}, 4)).toBe("System created. 4 slots are still empty.");
  });
});
