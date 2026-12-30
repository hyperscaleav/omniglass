import { describe, expect, it } from "vitest";
import { ancestorsOf, buildOutline, entriesOf, rootAt, type OutlineInput, type LocationNode } from "./outline";
import { type FleetView } from "./fleet";
import { uuidFor } from "./testids";

// The outline's model (#866): the location tree, each location wearing its system,
// the components under it, the counts, folding and filter entries. Pure, so
// everything an operator could dispute is tested here without a DOM.

const loc = (h: string, label: string, type: string, parent = "", health = "healthy") => ({
  id: uuidFor(h), name: h, label, location_type: type, location_type_id: uuidFor(`t-${type}`),
  parent: parent ? uuidFor(parent) : undefined, health: health,
});
const dot = (h: string, health = "healthy", shared = false) => ({ component: uuidFor(h), name: h, health: health, primary: true, shared });
const sys = (h: string, label: string, at: string, health: string, dots: ReturnType<typeof dot>[] = []) => ({
  id: uuidFor(h), name: h, label, location: at ? uuidFor(at) : undefined, health: health, dots,
});
const type = (name: string, label: string, parents: string[]) => ({ name, label, icon: name, allowed_parent_types: parents });

const TYPES = [
  type("campus", "Campus", ["root"]), type("building", "Building", ["root", "campus"]),
  type("floor", "Floor", ["building"]), type("room", "Room", ["floor", "building", "campus"]),
];

function input(view: Partial<FleetView>, over: Partial<OutlineInput> = {}): OutlineInput {
  return {
    view: { locations: [], systems: [], ...view } as FleetView,
    components: [],
    systems: [],
    types: TYPES,
    standardLabel: (h) => ({ "divisible-conference": "Divisible Conference", auditorium: "Auditorium" } as Record<string, string>)[h] ?? h,
    productLabel: (h) => h,
    seesEveryComponent: true,
    seesWholeFleet: true,
    seesEveryLocation: true,
    seesEverySystem: true,
    ...over,
  };
}

const roots = (o: { roots: LocationNode[] }) => o.roots.map((r) => r.chain.map((c) => c.label).join(" / "));
const child = (n: LocationNode, label: string) => n.children.find((c) => c.chain.some((x) => x.label === label))!;

describe("the location tree", () => {
  it("nests locations by parent and sorts every level by name", () => {
    const o = buildOutline(input({ locations: [loc("z", "Zeta", "campus"), loc("a", "Alpha", "campus"), loc("a2", "Beta", "building", "a"), loc("a1", "Annex", "building", "a")] }));
    expect(roots(o)).toEqual(["Alpha", "Zeta"]);
    expect(o.roots[0].children.map((c) => c.chain[0].label)).toEqual(["Annex", "Beta"]);
  });

  it("describes a hierarchy that shares no word with the shipped types in its own words", () => {
    const agri = [type("plot", "Plot", ["root"]), type("sector", "Sector", ["plot"]), type("coordinate", "Coordinate", ["sector"])];
    const o = buildOutline(input({
      locations: [loc("p", "North Plot", "plot"), loc("s1", "Sector One", "sector", "p"), loc("s2", "Sector Two", "sector", "p"), loc("c1", "Grid 1-1", "coordinate", "s1"), loc("c2", "Grid 1-2", "coordinate", "s1")],
    }, { types: agri }));
    const plot = o.roots[0];
    expect(plot.type).toBe("Plot");
    expect(plot.contents).toBe("2 sectors");
    expect(child(plot, "Sector One").contents).toBe("2 coordinates");
    expect(child(plot, "Sector Two").contents).toBe("Empty");
  });

  it("keeps an acronym type label as written when it counts it", () => {
    const o = buildOutline(input({ locations: [loc("p", "Plant", "campus"), loc("z1", "Z1", "zone", "p"), loc("z2", "Z2", "zone", "p")] }, {
      types: [...TYPES, type("zone", "HVAC Zone", ["campus"])],
    }));
    expect(o.roots[0].contents).toBe("2 HVAC Zones");
  });

  it("carries each location's name, the reference omnibot is handed (#2122), not only its label", () => {
    const o = buildOutline(input({ locations: [loc("hq", "Headquarters", "campus"), loc("hq.west", "West", "building", "hq")] }));
    expect(o.roots[0].chain.map((c) => c.name)).toEqual(["hq", "hq.west"]);
  });

  it("survives a parent cycle in the data", () => {
    expect(() => buildOutline(input({ locations: [loc("a", "A", "room", "b"), loc("b", "B", "room", "a")] }))).not.toThrow();
  });
});

describe("a location wears its system", () => {
  const view = {
    locations: [loc("hq", "Headquarters", "campus"), loc("w", "West", "building", "hq"), loc("e", "East", "building", "hq"), loc("ba", "Boardroom A", "room", "w"), loc("bb", "Boardroom B", "room", "w")],
    systems: [sys("s-ba", "Boardroom", "ba", "degraded", [dot("bar-1"), dot("mic-1", "outage")])],
  };
  const extra = {
    systems: [{ id: uuidFor("s-ba"), standard: "divisible-conference" }],
    components: [
      { id: uuidFor("bar-1"), name: "bar-1", label: "Video Bar", product: "Lyra Bar 80", system_count: 1, system_id: uuidFor("s-ba"), location_id: uuidFor("ba") },
      { id: uuidFor("mic-1"), name: "mic-1", label: "", product: "Lyra GN-12", system_count: 1, system_id: uuidFor("s-ba"), location_id: uuidFor("ba") },
    ],
  };

  it("puts the system's standard and health on the location's own row", () => {
    const ba = child(child(buildOutline(input(view, extra)).roots[0], "West"), "Boardroom A");
    expect(ba.systems.map((s) => s.standard)).toEqual(["Divisible Conference"]);
    expect(ba.health).toBe("degraded");
  });

  // A room is its name and its address (#2757): the location row reads the
  // address, so the system it wears brings its name, and the matches list the
  // location under the same two. A system named for its room has no second name.
  it("gives the system the address of the room it sits at, and the room's entry its name", () => {
    const o = buildOutline(input(view, extra));
    const ba = child(child(o.roots[0], "West"), "Boardroom A");
    expect(ba.systems.map((s) => [s.label, s.address])).toEqual([["Boardroom", "Boardroom A"]]);
    const entry = entriesOf(o).find((e) => e.kind === "location" && e.label === "Boardroom A")!;
    expect(entry.name).toBe("Boardroom");
  });

  it("carries no second name for a system named for its room", () => {
    const same = { ...view, systems: [sys("s-ba", "Boardroom A", "ba", "healthy", [])] };
    const o = buildOutline(input(same, { systems: [{ id: uuidFor("s-ba") }] }));
    const ba = child(child(o.roots[0], "West"), "Boardroom A");
    expect(ba.systems[0].address).toBeUndefined();
    expect(entriesOf(o).find((e) => e.kind === "location" && e.label === "Boardroom A")!.name).toBeUndefined();
  });

  it("lists the system's components directly beneath the location, by name, with product and health", () => {
    const ba = child(child(buildOutline(input(view, extra)).roots[0], "West"), "Boardroom A");
    expect(ba.groups).toHaveLength(1);
    expect(ba.groups[0].components.map((c) => [c.name, c.label, c.product, c.health])).toEqual([
      ["bar-1", "Video Bar", "Lyra Bar 80", "healthy"],
      ["mic-1", "mic-1", "Lyra GN-12", "outage"],
    ]);
    expect(ba.contents).toBe("2 components");
  });

  it("gives each component its type's icon, resolved from its product", () => {
    const ba = child(child(buildOutline(input(view, { ...extra, componentIcon: (p) => (p === "Lyra Bar 80" ? "video" : "box") })).roots[0], "West"), "Boardroom A");
    expect(ba.groups[0].components.map((c) => c.icon)).toEqual(["video", "box"]);
  });

  it("counts every system beneath a location, inclusively, by health", () => {
    const hq = buildOutline(input(view, extra)).roots[0];
    expect(hq.lights).toEqual({ healthy: 0, degraded: 1, outage: 0 });
    expect(child(hq, "East").lights).toEqual({ healthy: 0, degraded: 0, outage: 0 });
  });

  it("reads Empty for a location that holds nothing", () => {
    expect(child(buildOutline(input(view, extra)).roots[0], "East").contents).toBe("Empty");
  });
});

describe("a system with no components (#2464)", () => {
  const view = {
    locations: [loc("c", "Campus One", "campus"), loc("b", "Hall", "building", "c"), loc("b2", "Annex", "building", "c")],
    systems: [sys("s-empty", "Blank", "b", "healthy"), sys("s-a", "A", "b2", "healthy"), sys("s-b", "B", "b2", "healthy", [dot("x")])],
  };
  it("reads 'no components yet' on the place that wears it, never Empty", () => {
    const o = buildOutline(input(view));
    const hall = child(o.roots[0], "Hall");
    expect(hall.systems.map((s) => s.label)).toEqual(["Blank"]);
    expect(hall.contents).toBe("no components yet");
  });
  it("keeps an empty system in a multi-system place as its own group and entry", () => {
    const annex = child(buildOutline(input(view)).roots[0], "Annex");
    expect(annex.groups.map((g) => g.system?.label)).toEqual(["A", "B"]);
    expect(annex.contents).toBe("2 systems, 1 component");
  });
  it("lists an empty system placed nowhere", () => {
    const o = buildOutline(input({ locations: [], systems: [sys("s-lost", "Lost", "", "healthy")] }));
    expect(o.unplaced?.contents).toBe("1 system, no components yet");
  });
  it("counts the components of a system placed nowhere (#4136)", () => {
    const o = buildOutline(input({ locations: [], systems: [sys("s-lost", "Lost", "", "healthy", [dot("x")])] }));
    expect(o.unplaced?.contents).toBe("1 system, 1 component");
  });
  it("counts a component once beside the loose ones and those two systems share (#4136)", () => {
    const o = buildOutline(input(
      { locations: [], systems: [sys("s-a", "A", "", "healthy", [dot("x", "healthy", true)]), sys("s-b", "B", "", "healthy", [dot("x", "healthy", true)])] },
      { components: [{ id: uuidFor("y"), name: "y" }] },
    ));
    expect(o.unplaced?.contents).toBe("2 systems, 2 components");
  });

  // The fleet view lists only the components a reader may read, so for one who
  // may not read them all, a system with none listed is not known to be empty.
  describe("for a reader who may not read every component (#4031)", () => {
    const scoped = { seesEveryComponent: false };
    it("says nothing on the place that wears it, and never Empty", () => {
      const hall = child(buildOutline(input(view, scoped)).roots[0], "Hall");
      expect(hall.systems.map((s) => s.label)).toEqual(["Blank"]);
      expect(hall.contents).toBe("");
    });
    it("marks no system's own row as empty", () => {
      const annex = child(buildOutline(input(view, scoped)).roots[0], "Annex");
      expect(annex.groups.map((g) => !!g.knownEmpty)).toEqual([false, false]);
      const seen = child(buildOutline(input(view)).roots[0], "Annex");
      expect(seen.groups.map((g) => !!g.knownEmpty)).toEqual([true, false]);
    });
    it("calls systems placed nowhere neither empty nor, without the whole fleet, a number (#4100)", () => {
      const o = buildOutline(input({ locations: [], systems: [sys("s-lost", "Lost", "", "healthy")] }, { ...scoped, seesEverySystem: false, seesWholeFleet: false }));
      expect(o.unplaced?.contents).toBe("");
    });
  });
});

// A place with no system or component listed is Empty only to a reader who may
// read them all (#4087).
describe("a location with nothing listed (#4087)", () => {
  const bare = { locations: [{ id: uuidFor("ol-bare"), name: "bare", label: "Bare", location_type: "room", parent: "" }] } as unknown as FleetView;
  it("is Empty to a reader of the whole fleet", () => {
    expect(buildOutline(input(bare)).roots[0].contents).toBe("Empty");
  });
  it("is not called Empty to a reader who may not read everything in it", () => {
    expect(buildOutline(input(bare, { seesEveryComponent: false, seesWholeFleet: false })).roots[0].contents).toBe("");
  });
});

// The fleet view holds only what the reader may read, so a count over it could
// be too low for one who may not read it all (#4100).
describe("the Detail column's counts", () => {
  const view = {
    locations: [loc("c", "Campus One", "campus"), loc("b", "Hall", "building", "c"), loc("b2", "Annex", "building", "c")],
    systems: [sys("s-a", "A", "b2", "healthy"), sys("s-b", "B", "b2", "healthy", [dot("x")]), sys("s-lost", "Lost", "", "healthy")],
  };
  const loose = [{ id: uuidFor("ol-loose"), name: "loose", label: "Loose" }];
  const of = (over: Partial<OutlineInput>) => {
    const o = buildOutline(input(view, { components: loose, ...over }));
    return [o.roots[0].contents, child(o.roots[0], "Annex").contents, o.unplaced!.contents];
  };
  it("counts for a reader of everything", () => {
    expect(of({})).toEqual(["2 buildings", "2 systems, 1 component", "1 system, 1 component"]);
  });
  it("leaves every count off for a reader of one location", () => {
    expect(of({ seesEveryComponent: false, seesEverySystem: false, seesEveryLocation: false, seesWholeFleet: false })).toEqual(["", "", ""]);
  });
  // Each count waits only on what it counts.
  it("still counts locations and systems for a reader of every one of them", () => {
    expect(of({ seesEveryComponent: false, seesWholeFleet: false })).toEqual(["2 buildings", "2 systems", "1 system"]);
  });
});

describe("two systems, shared components, and components in no system", () => {
  const view = {
    locations: [loc("lab", "Media Lab", "room"), loc("b", "Boardroom B", "room")],
    systems: [
      sys("s-1", "Classroom", "lab", "healthy", [dot("cam-1"), dot("svc-1", "healthy", true)]),
      sys("s-2", "Classroom 2", "lab", "outage", [dot("disp-2", "outage")]),
      sys("s-b", "Boardroom", "b", "healthy", [dot("svc-1", "healthy", true)]),
    ],
  };
  const comps = [
    { id: uuidFor("loose"), name: "loose", label: "Spare Display", product: "Boreal", system_count: 0, location_id: uuidFor("lab") },
  ];

  it("groups a location's components under one header per system when it holds more than one", () => {
    const lab = buildOutline(input(view, { components: comps })).roots.find((r) => r.chain[0].label === "Media Lab")!;
    expect(lab.systems.map((s) => s.label)).toEqual(["Classroom", "Classroom 2"]);
    expect(lab.groups.map((g) => g.system?.label ?? null)).toEqual(["Classroom", "Classroom 2", null]);
    expect(lab.health).toBeNull();
    expect(lab.lights).toEqual({ healthy: 1, degraded: 0, outage: 1 });
  });

  it("lists a shared component under every system it serves, naming the others", () => {
    const o = buildOutline(input(view, { components: comps }));
    const svcInLab = o.roots.find((r) => r.chain[0].label === "Media Lab")!.groups[0].components.find((c) => c.name === "svc-1")!;
    const svcInB = o.roots.find((r) => r.chain[0].label === "Boardroom B")!.groups[0].components.find((c) => c.name === "svc-1")!;
    expect(svcInLab.also).toEqual(["Boardroom"]);
    expect(svcInB.also).toEqual(["Classroom"]);
  });

  it("puts a component in no system under its location, with no system header", () => {
    const lab = buildOutline(input(view, { components: comps })).roots.find((r) => r.chain[0].label === "Media Lab")!;
    expect(lab.groups[2].components.map((c) => c.label)).toEqual(["Spare Display"]);
    expect(lab.contents).toBe("2 systems, 4 components");
  });
});

// A component sits where it is placed, whatever system it is in: without a row
// there the location read Empty (#4115).
describe("a component placed here whose system is elsewhere", () => {
  const view = {
    locations: [loc("hq", "Headquarters", "campus"), loc("store", "Store", "room", "hq"), loc("lab", "Lab", "room", "hq")],
    systems: [sys("s-lab", "Lab AV", "lab", "outage", [dot("amp", "outage")])],
  };
  const amp = { id: uuidFor("amp"), name: "amp", label: "Spare Amp", system_id: uuidFor("s-lab"), system: "s-lab", system_label: "Lab AV", system_count: 1, location_id: uuidFor("store") };
  const at = (o: { roots: LocationNode[] }, label: string) => child(o.roots[0], label);
  const listed = (n: LocationNode) => n.groups.flatMap((g) => g.components.map((c) => [c.label, c.inSystems, c.health]));

  it("lists it under its location, naming its system", () => {
    const store = at(buildOutline(input(view, { components: [amp] })), "Store");
    expect(listed(store)).toEqual([["Spare Amp", ["Lab AV"], "outage"]]);
    expect(store.contents).toBe("1 component");
    expect(store.lights).toEqual({ healthy: 0, degraded: 0, outage: 0 });
  });

  it("is one row to filter and count, found by where it is and where its system is", () => {
    const entries = entriesOf(buildOutline(input(view, { components: [amp] }))).filter((e) => e.label === "Spare Amp");
    expect(entries.map((e) => [e.path.join(" / "), e.otherPaths?.map((p) => p.join(" / ")), e.inSystems])).toEqual([
      ["Headquarters / Store", ["Headquarters / Lab"], ["Lab AV"]],
    ]);
  });

  it("names a system the reader may not open, from the component's own row", () => {
    const hidden = { ...amp, system_id: undefined };
    const store = at(buildOutline(input({ ...view, systems: [] }, { components: [hidden] })), "Store");
    expect(listed(store)).toEqual([["Spare Amp", ["Lab AV"], null]]);
  });

  it("does not list it twice where its system is there too", () => {
    const here = { ...amp, location_id: uuidFor("lab") };
    const o = buildOutline(input(view, { components: [here] }));
    expect(listed(at(o, "Lab"))).toEqual([["Spare Amp", undefined, "outage"]]);
    expect(at(o, "Store").contents).toBe("Empty");
  });

  it("adds no row for one with no location of its own", () => {
    const o = buildOutline(input(view, { components: [{ ...amp, location_id: undefined }] }));
    expect(o.unplaced).toBeNull();
    expect(at(o, "Store").contents).toBe("Empty");
  });
});

describe("folding", () => {
  const view = {
    locations: [loc("hq", "Headquarters", "campus"), loc("w", "West Building", "building", "hq"), loc("l2", "Level 2", "floor", "w"), loc("l3", "Level 3", "floor", "w")],
  };

  it("folds a chain of locations whose only child is another location into one row", () => {
    const hq = buildOutline(input(view)).roots[0];
    expect(hq.chain.map((c) => c.label)).toEqual(["Headquarters", "West Building"]);
    expect(hq.id).toBe(uuidFor("w"));
    expect(hq.type).toBe("Building");
    expect(hq.children.map((c) => c.chain[0].label)).toEqual(["Level 2", "Level 3"]);
  });

  it("counts a folded child by the location it starts at, which is what its parent holds", () => {
    // Level 2 holds one room and nothing else, so it folds into "Level 2 / Huddle".
    // West still holds two FLOORS, not a floor and a room.
    const o = buildOutline(input({
      locations: [loc("w", "West", "building"), loc("l2", "Level 2", "floor", "w"), loc("h", "Huddle", "room", "l2"), loc("l3", "Level 3", "floor", "w")],
    }));
    expect(o.roots[0].contents).toBe("2 floors");
    expect(child(o.roots[0], "Level 2").chain.map((c) => c.label)).toEqual(["Level 2", "Huddle"]);
  });

  it("never folds a location that holds a system or a component of its own", () => {
    const o = buildOutline(input({ ...view, systems: [sys("paging", "Paging", "hq", "healthy")] }));
    expect(o.roots[0].chain.map((c) => c.label)).toEqual(["Headquarters"]);
  });
});

describe("what you can and cannot open", () => {
  // What the fleet view says is above a row whose location the reader may not
  // open (ADR-3888): a name and a label, and an id only on one they may.
  const ref = (name: string, label: string) => ({ name, label });
  const hq = [ref("hq", "Headquarters"), ref("main", "Main")];
  const below = (h: string, label: string, above: { id?: string; name: string; label: string }[], health = "healthy", dots: ReturnType<typeof dot>[] = []) =>
    ({ ...sys(h, label, "", health, dots), above });
  const all = (ns: LocationNode[]): LocationNode[] => ns.flatMap((n) => [n, ...all(n.children)]);

  it("draws a system under every place above it, folded to one plain row", () => {
    const o = buildOutline(input({ systems: [below("s", "Boardroom AV", [...hq, ref("r1", "Room 1")], "outage")] }));
    expect(o.unplaced).toBeNull();
    expect(roots(o)).toEqual(["Headquarters / Main / Room 1"]);
    const place = o.roots[0];
    expect(place).toMatchObject({ plain: true, type: "", typeName: "", icon: "", contents: "", health: null });
    expect(place.groups.map((g) => g.system?.label)).toEqual(["Boardroom AV"]);
    // It is the way to the system, never a thing of its own to find.
    expect(entriesOf(o).map((e) => [e.kind, e.label, e.path.join(" / ")])).toEqual([["system", "Boardroom AV", "Headquarters / Main / Room 1"]]);
    expect(ancestorsOf(o, uuidFor("s"))).toEqual([place.id]);
  });

  it("keeps two places with one label under different parents apart, and one place named twice as one", () => {
    const o = buildOutline(input({
      systems: [
        below("a", "A AV", hq), below("b", "B AV", hq),
        below("c", "C AV", [ref("north", "North Campus"), ref("main", "Main")]),
      ],
    }));
    expect(roots(o)).toEqual(["Headquarters / Main", "North Campus / Main"]);
    expect(o.roots.map((r) => r.systems.map((s) => s.label))).toEqual([["A AV", "B AV"], ["C AV"]]);
    expect(o.roots[0].id).not.toBe(o.roots[1].id);
  });

  it("puts a location you can open under the ones you cannot, as a row of its own", () => {
    const o = buildOutline(input({ locations: [{ ...loc("f", "Floor 3", "floor"), above: hq }, loc("r", "Room 301", "room", "f"), loc("r2", "Room 302", "room", "f")] }));
    expect(roots(o)).toEqual(["Headquarters / Main"]);
    expect(o.roots[0].children.map((c) => [c.chain.map((x) => x.label).join(" / "), !!c.plain, c.contents])).toEqual([["Floor 3", false, "2 rooms"]]);
    expect(entriesOf(o).map((e) => e.label)).toEqual(["Floor 3", "Room 301", "Room 302"]);
  });

  it("joins a place you cannot open to the one above it you can, and counts neither it nor nothing", () => {
    const o = buildOutline(input({ locations: [loc("hq", "Headquarters", "campus")], systems: [below("s", "Boardroom AV", [{ ...ref("hq", "Headquarters"), id: uuidFor("hq") }, ref("main", "Main")], "outage")] }));
    expect(o.roots).toHaveLength(1);
    expect(o.roots[0]).toMatchObject({ id: uuidFor("hq"), contents: "" });
    expect(o.roots[0].lights.outage).toBe(1);
    expect(o.roots[0].children.map((c) => [c.chain[0].label, c.plain])).toEqual([["Main", true]]);
  });

  // The fleet view places it where the outer system is (#4030); its component,
  // with no location of its own, stays beneath it.
  it("draws a system inside another at the outer one's place, whether or not you can open it", () => {
    const loose = { components: [{ id: uuidFor("mic"), name: "mic", label: "Stage Mic", system_count: 1, system_id: uuidFor("stage") }] };
    const rows = (o: ReturnType<typeof buildOutline>) => o.roots.map((r) => r.groups.map((g) => [g.system?.label, g.components.map((c) => c.label)]));
    const owner = buildOutline(input({
      locations: [loc("main", "Main", "building")],
      systems: [sys("hall", "Hall AV", "main", "healthy"), { ...sys("stage", "Stage AV", "main", "healthy", [dot("mic")]), location_inherited: true }],
    }, loose));
    expect(owner.unplaced).toBeNull();
    expect(rows(owner)).toEqual([[["Hall AV", []], ["Stage AV", ["Stage Mic"]]]]);
    const inner = buildOutline(input({ systems: [{ ...below("stage", "Stage AV", hq, "healthy", [dot("mic")]), location_inherited: true }] }, loose));
    expect(inner.unplaced).toBeNull();
    expect(roots(inner)).toEqual(["Headquarters / Main"]);
    expect(rows(inner)).toEqual([[["Stage AV", ["Stage Mic"]]]]);
  });

  it("puts a component whose system you cannot see at its own place", () => {
    const o = buildOutline(input({ components: [{ component: uuidFor("mic"), above: hq }] } as Partial<FleetView>, {
      components: [
        { id: uuidFor("mic"), name: "mic", label: "Table Mic", system_count: 1, location: "main", location_label: "Main" },
        // Read a moment before the fleet view was: its own row still says where it is.
        { id: uuidFor("late"), name: "late", label: "Late Mic", system_count: 0, location: "main", location_label: "Main" },
      ],
    }));
    expect(o.unplaced).toBeNull();
    expect(roots(o)).toEqual(["Headquarters / Main", "Main"]);
    expect(all(o.roots).map((n) => n.groups.flatMap((g) => g.components.map((c) => c.label)))).toEqual([["Table Mic"], ["Late Mic"]]);
  });

  it("puts a component inside another where that one is, whether or not you can open the location", () => {
    const components = [{ id: uuidFor("card"), name: "card", label: "Card", system_count: 0 }];
    const inner = (view: object) => buildOutline(input({ components: [{ component: uuidFor("card"), location_inherited: true, ...view }] } as Partial<FleetView>, { components }));
    const named = inner({ above: hq });
    expect(named.unplaced).toBeNull();
    expect(roots(named)).toEqual(["Headquarters / Main"]);
    const opened = buildOutline(input({ locations: [loc("main", "Main", "building")], components: [{ component: uuidFor("card"), location_inherited: true, location: uuidFor("main") }] } as Partial<FleetView>, { components }));
    expect(opened.unplaced).toBeNull();
    expect(opened.roots.map((r) => [r.id, r.groups.flatMap((g) => g.components.map((c) => c.label))])).toEqual([[uuidFor("main"), ["Card"]]]);
  });

  it("lists a component of the platform system nowhere", () => {
    const o = buildOutline(input({ systems: [sys("platform", "Platform", "", "healthy", [dot("srv")])] }, {
      systems: [{ id: uuidFor("platform"), system_type: "platform" }],
      components: [{ id: uuidFor("srv"), name: "srv", system_count: 1, system_id: uuidFor("platform") }],
    }));
    expect(o.unplaced).toBeNull();
    expect(o.roots).toEqual([]);
  });
});

describe("the platform system", () => {
  // Omniglass's own parts live in the reserved platform system, placed nowhere
  // by design and never movable (#2989): it is not a place an operator has
  // forgotten to fill, so the default lab shows no "Not placed" group.
  const platform = { id: uuidFor("platform"), standard: "", system_type: "platform" };
  it("is not counted as a system placed nowhere", () => {
    const o = buildOutline(input({ locations: [loc("a", "A", "room")], systems: [sys("platform", "Platform", "", "healthy"), sys("s", "Boardroom", "a", "healthy")] },
      { systems: [platform, { id: uuidFor("s"), standard: "", system_type: "av-room" }] }));
    expect(o.unplaced).toBeNull();
    expect(o.systemCount).toBe(1);
  });

  it("leaves a real system placed nowhere in the group beside it", () => {
    const o = buildOutline(input({ locations: [loc("a", "A", "room")], systems: [sys("platform", "Platform", "", "healthy"), sys("n", "Nowhere AV", "", "outage")] },
      { systems: [platform, { id: uuidFor("n"), standard: "", system_type: "av-room" }] }));
    expect(o.unplaced?.systems.map((s) => s.label)).toEqual(["Nowhere AV"]);
    expect(o.systemCount).toBe(1);
  });
});

describe("things with no location", () => {
  it("collects a system and a component with no location under Not placed", () => {
    const o = buildOutline(input({ locations: [loc("a", "A", "room")], systems: [sys("n", "Nowhere AV", "", "outage")] }, {
      components: [{ id: uuidFor("float"), name: "device-1", label: "Device 1", product: "generic", system_count: 0 }],
    }));
    expect(o.unplaced?.chain[0].label).toBe("Not placed");
    expect(o.unplaced?.systems.map((s) => s.label)).toEqual(["Nowhere AV"]);
    expect(o.unplaced?.groups.flatMap((g) => g.components.map((c) => c.label))).toEqual(["Device 1"]);
    expect(o.unplaced?.contents).toBe("1 system, 1 component");
  });
});

describe("filter entries and reveal", () => {
  const view = {
    locations: [loc("hq", "Headquarters", "campus"), loc("w", "West", "building", "hq"), loc("e", "East", "building", "hq"), loc("ba", "Boardroom A", "room", "w"), loc("bb", "Boardroom B", "room", "w")],
    systems: [sys("s-ba", "Boardroom", "ba", "degraded", [dot("mic-1", "outage")])],
  };
  const over = { systems: [{ id: uuidFor("s-ba"), standard: "divisible-conference" }], components: [{ id: uuidFor("mic-1"), name: "mic-1", label: "", product: "Lyra GN-12", system_count: 1, system_id: uuidFor("s-ba"), location_id: uuidFor("ba") }] };

  it("gives every location and component an entry with its path and the facts a filter matches", () => {
    const es = entriesOf(buildOutline(input(view, over)));
    const ba = es.find((e) => e.id === uuidFor("ba"))!;
    expect(ba.path).toEqual(["Headquarters", "West"]);
    expect(ba.standard).toBe("Divisible Conference");
    expect(ba.health).toBe("degraded");
    expect(ba.search).toContain("Boardroom");
    const mic = es.find((e) => e.id === uuidFor("mic-1"))!;
    expect(mic.kind).toBe("component");
    expect(mic.path).toEqual(["Headquarters", "West", "Boardroom A"]);
    expect(mic.product).toBe("Lyra GN-12");
    expect(mic.health).toBe("outage");
  });

  it("gives a place holding several systems no health of its own, and a row per system", () => {
    const multi = { locations: [loc("hq", "Headquarters", "campus"), loc("lab", "Lab", "room", "hq")], systems: [sys("s-a", "Lab A", "lab", "degraded", [dot("shared", "degraded", true)]), sys("s-b", "Lab B", "lab", "healthy", [dot("shared", "degraded", true)])] };
    const es = entriesOf(buildOutline(input(multi)));
    expect(es.find((e) => e.id === uuidFor("lab"))!.health).toBeNull();
    expect(es.filter((e) => e.kind === "system").map((e) => [e.label, e.health, e.path])).toEqual([["Lab A", "degraded", ["Headquarters", "Lab"]], ["Lab B", "healthy", ["Headquarters", "Lab"]]]);
    // A shared component is one row, however many systems serve it.
    expect(es.filter((e) => e.kind === "component")).toHaveLength(1);
  });

  it("carries each entry's effective tags, so a tag filter matches locations and components alike", () => {
    const tags = new Map([[uuidFor("ba"), { environment: "staging" }], [uuidFor("mic-1"), { environment: "prod" }]]);
    const es = entriesOf(buildOutline(input(view, { ...over, tags })));
    expect(es.find((e) => e.id === uuidFor("ba"))!.tags).toEqual({ environment: "staging" });
    expect(es.find((e) => e.id === uuidFor("mic-1"))!.tags).toEqual({ environment: "prod" });
    expect(es.find((e) => e.id === uuidFor("hq"))!.tags).toEqual({});
  });

  it("names the places to expand to reveal a row, top first", () => {
    const o = buildOutline(input(view, over));
    expect(ancestorsOf(o, uuidFor("mic-1"))).toEqual([uuidFor("hq"), uuidFor("w"), uuidFor("ba")]);
    expect(ancestorsOf(o, uuidFor("ba"))).toEqual([uuidFor("hq"), uuidFor("w")]);
    expect(ancestorsOf(o, uuidFor("nope"))).toEqual([]);
    // A system is its location's own row, so only the locations above it open.
    expect(ancestorsOf(o, uuidFor("s-ba"))).toEqual([uuidFor("hq"), uuidFor("w")]);
  });
});

describe("an outline rooted at one location (#872)", () => {
  const view = {
    locations: [
      loc("hq", "Headquarters", "campus"), loc("w", "West", "building", "hq"),
      loc("l2", "Level 2", "floor", "w"), loc("l3", "Level 3", "floor", "w"),
      loc("ba", "Boardroom A", "room", "l2"), loc("lob", "Lobby", "room", "w"),
    ],
    systems: [sys("s-ba", "Boardroom A", "ba", "degraded"), sys("s-lob", "Lobby", "lob", "healthy")],
  };

  it("lists a location's own children, unfolded, so the location itself heads nothing", () => {
    const o = buildOutline(input(view));
    const at = rootAt(o, uuidFor("w"))!;
    expect(at.chain.map((c) => c.label)).toEqual(["West"]);
    expect(at.children.map((c) => c.chain.map((x) => x.label).join(" / "))).toEqual(["Level 2 / Boardroom A", "Level 3", "Lobby"]);
    expect(at.lights).toEqual({ healthy: 1, degraded: 1, outage: 0 });
  });

  it("roots at a place a fold swallowed, keeping the rest of the chain as its child", () => {
    // Headquarters holds only West, so the tree folds them into one row; the
    // campus's own view still shows West beneath it.
    const o = buildOutline(input(view));
    expect(o.roots[0].chain.map((c) => c.label)).toEqual(["Headquarters", "West"]);
    const at = rootAt(o, uuidFor("hq"))!;
    expect(at.chain.map((c) => c.label)).toEqual(["Headquarters"]);
    expect(at.children.map((c) => c.chain.map((x) => x.label).join(" / "))).toEqual(["West"]);
    expect(at.children[0].children.length).toBe(3);
  });

  it("answers nothing for a place the outline does not hold", () => {
    expect(rootAt(buildOutline(input(view)), uuidFor("nowhere"))).toBeNull();
  });

  it("builds filter entries under a rooted subtree, paths starting below the root", () => {
    const o = buildOutline(input(view));
    const es = entriesOf(o, rootAt(o, uuidFor("w"))!.children);
    expect(es.find((e) => e.label === "Boardroom A")!.path).toEqual(["Level 2"]);
    expect(es.some((e) => e.label === "West")).toBe(false);
  });
});
