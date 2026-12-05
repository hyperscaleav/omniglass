import { describe, it, expect } from "vitest";
import {
  type Template,
  componentBody,
  kindChip,
  landingHref,
  needsOutpost,
  ofKinds,
  parseKinds,
  locationRef,
  locationTreeRows,
  locationValue,
  locationsBody,
  quorumText,
  missingNeeds,
  permText,
  splitKindChip,
  standardBody,
  startNeeds,
  systemBody,
  systemSlotFills,
  templateSummary,
  templatesHref,
} from "./templates";
import { uuidFor } from "./testids";

// The template catalog's pure rules (#1329): which kinds an address asks for,
// what each kind's body says it creates, what each start form posts, and where
// a success lands. The page and its forms are thin over these.

const std: Template = {
  kind: "standard_template",
  name: "mr55",
  label: "Meeting Room 55",
  standard: {
    parent: "meeting-room",
    slots: [
      { name: "video-bar", label: "Video bar", quorum: 1, capacity: 1 },
      { name: "main-display", label: "Main display", quorum: 2, accepted_types: ["display"], pinned_products: ["boreal-edge-55"] },
    ],
  },
};
const comp: Template = { kind: "component_template", name: "boreal-edge-55", label: "Boreal Edge 55 display", component: { product: "boreal-edge-55", inputs: { port: "161" } } };
const sys: Template = {
  kind: "system_template",
  name: "staffed-room-system",
  label: "Meeting Room 55, staffed",
  system: { standard: "mr55", slots: { "main-display": { component: "boreal-edge-55" }, "video-bar": { product: "kestrel-vroom" } } },
};
const location: Template = {
  kind: "location_template",
  name: "meeting-floor",
  label: "A floor of meeting rooms",
  location: {
    type: "floor",
    label: "Meeting floor",
    systems: [{ template: "sign-system", label: "Lift lobby sign" }],
    locations: [
      { type: "room", name: "mr-1", label: "Meeting room 1", systems: [{ template: "staffed-room-system" }] },
      { type: "room", name: "mr-2", systems: [{ template: "staffed-room-system" }] },
    ],
  },
};
// A system template leaving its slots empty (#3284): each lands with no
// component, short until the operator fills it.
const emptySys: Template = {
  kind: "system_template",
  name: "meeting-room-system",
  label: "Meeting Room",
  system: { standard: "mr55", slots: { "main-display": {}, "video-bar": {} } },
};
const all = [std, sys, location, comp];

describe("which kinds an address asks for", () => {
  it("reads a comma list in catalog order, dropping unknown words", () => {
    expect(parseKinds("system_template,standard_template,room_template")).toEqual(["standard_template", "system_template"]);
    expect(parseKinds(undefined)).toEqual([]);
    expect(parseKinds(["location_template"])).toEqual(["location_template"]);
  });

  it("builds the filtered address with the place a create flow carried", () => {
    expect(templatesHref(["standard_template", "system_template"])).toBe("/templates?kind=standard_template,system_template");
    expect(templatesHref(["location_template"], "loc-uuid")).toBe("/templates?kind=location_template&location=loc-uuid");
    expect(templatesHref([])).toBe("/templates");
  });

  it("keeps the kind chip in the URL and every other chip on the page", () => {
    expect(kindChip(["system_template"])).toEqual([{ key: "kind", op: "eq", values: ["system_template"] }]);
    expect(kindChip([])).toEqual([]);
    const name = { key: "name", op: "contains" as const, values: ["mr"] };
    const notKind = { key: "kind", op: "neq" as const, values: ["location_template"] };
    expect(splitKindChip([{ key: "kind", op: "eq", values: ["system_template", "standard_template", "bogus"] }, name, notKind])).toEqual({
      kinds: ["standard_template", "system_template"],
      rest: [name, notKind],
    });
  });

  it("filters rows to the kinds asked, every row when none is", () => {
    expect(ofKinds(all, ["component_template"]).map((t) => t.name)).toEqual(["boreal-edge-55"]);
    expect(ofKinds(all, [])).toHaveLength(4);
  });
});

describe("what a template creates", () => {
  it("summarizes each kind from its own body", () => {
    expect(templateSummary(std)).toBe("2 slots, a variant of meeting-room");
    expect(templateSummary(sys)).toBe("built to mr55, 2 components");
    expect(templateSummary(emptySys)).toBe("built to mr55, 2 slots to fill");
    expect(templateSummary({ ...emptySys, system: { standard: "mr55", slots: { "main-display": {}, "video-bar": { product: "kestrel-vroom" } } } })).toBe("built to mr55, 1 component, 1 slot to fill");
    expect(templateSummary(location)).toBe("3 locations, 3 systems");
    expect(templateSummary(comp)).toBe("boreal-edge-55");
  });

  it("flattens a location subtree in pre-order: a location, its systems, then the locations beneath", () => {
    expect(locationTreeRows(location.location!).map((r) => [r.kind, r.depth, r.kind === "location" ? r.type : r.template])).toEqual([
      ["location", 0, "floor"],
      ["system", 1, "sign-system"],
      ["location", 1, "room"],
      ["system", 2, "staffed-room-system"],
      ["location", 1, "room"],
      ["system", 2, "staffed-room-system"],
    ]);
  });

  it("staffs a system template's slots to the quorum its standard template declares, in declared order", () => {
    expect(systemSlotFills(sys, all)).toEqual([
      { slot: "video-bar", label: "Video bar", count: 1, fill: "kestrel-vroom", empty: false },
      { slot: "main-display", label: "Main display", count: 2, fill: "Boreal Edge 55 display", empty: false },
    ]);
    // The fleet's own standard of that name sets the counts when it holds one.
    expect(systemSlotFills(sys, all, [{ name: "main-display", label: "Displays", quorum: 3 }, { name: "video-bar", label: "Bar", quorum: 1 }]).map((s) => [s.slot, s.label, s.count])).toEqual([
      ["main-display", "Displays", 3],
      ["video-bar", "Bar", 1],
    ]);
    // A standard the catalog does not hold staffs one per slot, by its name.
    expect(systemSlotFills({ ...sys, system: { ...sys.system!, standard: "absent" } }, all).map((s) => s.count)).toEqual([1, 1]);
  });

  it("creates no component for a slot the template leaves empty", () => {
    expect(systemSlotFills(emptySys, all)).toEqual([
      { slot: "video-bar", label: "Video bar", count: 0, fill: "", empty: true },
      { slot: "main-display", label: "Main display", count: 0, fill: "", empty: true },
    ]);
  });

  it("reads a slot's quorum as exact, a range, or a floor", () => {
    expect(quorumText({ name: "a", label: "", quorum: 1, capacity: 1 })).toBe("1");
    expect(quorumText({ name: "a", label: "", quorum: 1, capacity: 3 })).toBe("1 to 3");
    expect(quorumText({ name: "a", label: "", quorum: 2 })).toBe("2 or more");
  });
});

describe("what a start needs, mirroring the routes", () => {
  const holds = (...names: string[]) => (n: string) => names.includes(n);
  const ctx = { all, held: holds("mr55", "ds55") };
  const sysSet = [["system", "create"], ["system", "read"], ["system", "update"], ["component", "create"], ["component", "update"]];

  it("asks a standard for standard:create alone", () => {
    expect(startNeeds(std, ctx)).toEqual([["standard", "create"]]);
  });

  it("asks a component for update when it declares values, and endpoint:create when it attaches", () => {
    expect(startNeeds(comp, ctx)).toEqual([["component", "create"]]);
    const valued = { ...comp, component: { ...comp.component!, properties: { mounting: "wall" } } };
    expect(startNeeds(valued, { ...ctx, address: true })).toEqual([["component", "create"], ["component", "update"], ["endpoint", "create"]]);
  });

  it("asks a system for the system set, standard:create only when its standard would be created from its template", () => {
    expect(startNeeds(sys, ctx)).toEqual(sysSet);
    expect(startNeeds(sys, { ...ctx, held: holds() })).toEqual([...sysSet, ["standard", "create"]]);
    // The form's own choice of a held standard creates none.
    expect(startNeeds(sys, { ...ctx, held: holds("mine"), standard: "mine" })).toEqual(sysSet);
    expect(startNeeds(sys, { ...ctx, address: true })).toEqual([...sysSet, ["endpoint", "create"]]);
  });

  it("asks places for location:create, and the system set when the subtree carries systems", () => {
    // meeting-floor's systems are sign-system (not in this catalog) and staffed-room-system (built to mr55, held).
    expect(startNeeds(location, ctx)).toEqual([["location", "create"], ...sysSet]);
    expect(startNeeds(location, { ...ctx, held: holds() })).toEqual([["location", "create"], ...sysSet, ["standard", "create"]]);
    const bare: Template = { kind: "location_template", name: "f", label: "F", location: { type: "floor" } };
    expect(startNeeds(bare, ctx)).toEqual([["location", "create"]]);
  });

  it("names what a deploy-shaped caller lacks", () => {
    const deploy = new Set(["location:create", "location:update", "system:create", "system:update", "component:create", "component:update", "system:read", "component:read"]);
    const allow = (r: string, a: string) => deploy.has(`${r}:${a}`);
    expect(missingNeeds(startNeeds(sys, ctx), allow)).toEqual([]);
    expect(permText(missingNeeds(startNeeds(sys, { ...ctx, held: holds(), address: true }), allow))).toBe("standard:create, endpoint:create");
    expect(permText(missingNeeds(startNeeds(std, ctx), allow))).toBe("standard:create");
  });
});

describe("what each start form posts", () => {
  it("creates a standard with only what the operator gave", () => {
    expect(standardBody("mr55", { name: " ", label: "", parent: "" })).toEqual({ template: "mr55", name: undefined, label: undefined, parent: undefined });
    expect(standardBody("mr55", { name: "mr55-east", label: "East rooms", parent: "meeting-room" })).toEqual({ template: "mr55", name: "mr55-east", label: "East rooms", parent: "meeting-room" });
  });

  it("puts the address on the host input and a secret by its input name", () => {
    expect(componentBody("boreal-edge-55", { location: "p1", name: "", label: "Lobby", outpost: "n1", address: " 10.0.0.9 ", secrets: { community: "snmp-ro", other: "" } })).toEqual({
      template: "boreal-edge-55", location: "p1", name: undefined, label: "Lobby", outpost: "n1", inputs: { host: "10.0.0.9", community: "snmp-ro" },
    });
    expect(componentBody("x", { location: "", name: "", label: "", outpost: "", address: "", secrets: {} }).inputs).toBeUndefined();
  });

  it("attaches a system's slots in slot order up to the last address given", () => {
    const body = systemBody("staffed-room-system", {
      location: "p1", name: "", label: "", standard: "", outpost: "n1",
      addresses: { "main-display": ["", "10.0.0.2"], "video-bar": [""] },
    });
    expect(body.attach).toEqual({ "main-display": [{}, { host: "10.0.0.2" }] });
    expect(body.standard).toBeUndefined();
    expect(systemBody("s", { location: "", name: "", label: "", standard: "mine", outpost: "", addresses: {} })).toMatchObject({ standard: "mine", attach: undefined });
  });

  it("starts locations under a parent, or as a new top", () => {
    expect(locationsBody("meeting-floor", { parent: "", name: "level-9", label: "" })).toEqual({ template: "meeting-floor", parent: undefined, name: "level-9", label: undefined });
  });

  it("asks for an outpost exactly when an address is given", () => {
    expect(needsOutpost({ outpost: "", address: "10.0.0.1" })).toBe(true);
    expect(needsOutpost({ outpost: "n1", address: "10.0.0.1" })).toBe(false);
    expect(needsOutpost({ outpost: "", addresses: { a: ["", " "] } })).toBe(false);
    expect(needsOutpost({ outpost: "", addresses: { a: ["", "h"] } })).toBe(true);
  });
});

describe("which place", () => {
  const rows = [
    { id: uuidFor("l-hq"), name: "hq", path: "hq" },
    { id: uuidFor("l-west"), name: "west", path: "hq.west" },
    { id: uuidFor("l-new"), name: "fresh" },
  ];

  it("offers a location by its dotted path, a row not yet pathed by its uuid", () => {
    expect(locationValue(rows[1])).toBe("hq.west");
    expect(locationValue(rows[2])).toBe(uuidFor("l-new"));
  });

  it("resolves a carried uuid, path or unique name to the offered value", () => {
    expect(locationRef(rows, uuidFor("l-west"))).toBe("hq.west");
    expect(locationRef(rows, "hq.west")).toBe("hq.west");
    expect(locationRef(rows, "west")).toBe("hq.west");
    expect(locationRef(rows, undefined)).toBe("");
  });

});

describe("where a success lands", () => {
  it("carries the template's name as ?from= beside any other param", () => {
    expect(landingHref("/systems/abc", "staffed-room-system")).toBe("/systems/abc?from=staffed-room-system");
    expect(landingHref("/standards", "mr55", { open: "mr55-2" })).toBe("/standards?open=mr55-2&from=mr55");
  });
});
