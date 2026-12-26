import { describe, expect, it } from "vitest";
import type { FleetView } from "./fleet";
import { componentPath, pathCrumbs, pathOf, pathText, systemPath, systemTrail } from "./location_path";
import { uuidFor } from "./testids";

// Where a thing is, as one run of locations from the top (#4029, ADR-3888): the
// ones the reader may open carry an id, and the ones they may not are a name.

const loc = (id: string, label: string, parent = "", above?: object[]) => ({ id, name: id, label, location_type: "room", parent, health: "healthy", above });
const sys = (id: string, location?: string, above?: object[]) => ({ id, name: id, label: id, location, above, health: "healthy", dots: [] });
const view = (locations: object[], systems: object[] = []) => ({ locations, systems }) as unknown as FleetView;

const CAMPUS = uuidFor("campus");
const hq = { name: "hq", label: "Headquarters" };
const tower = { name: "hq-tower", label: "Tower" };
const floor = { name: "hq-floor", label: "Floor 1" };
const hall = { name: "hq-hall" };

describe("the run of locations a thing sits in", () => {
  it("is every location in the tree down to it, for whoever may open them all", () => {
    const v = view([loc("hq", "Headquarters"), loc("tower", "Tower", "hq"), loc("hall", "Hall", "tower")]);
    expect(pathOf(v, { location: "hall" })).toEqual([{ id: "hq", label: "Headquarters" }, { id: "tower", label: "Tower" }, { id: "hall", label: "Hall" }]);
  });

  it("is names alone where the reader may open none, a name standing in for no label", () => {
    expect(pathOf(view([]), { above: [hq, tower, floor, hall] })).toEqual([{ label: "Headquarters" }, { label: "Tower" }, { label: "Floor 1" }, { label: "hq-hall" }]);
  });

  it("starts with the names above the highest location the reader may open", () => {
    const v = view([loc("floor", "Floor 1", "", [hq, tower]), loc("hall", "Hall", "floor")]);
    expect(pathOf(v, { location: "hall" })).toEqual([{ label: "Headquarters" }, { label: "Tower" }, { id: "floor", label: "Floor 1" }, { id: "hall", label: "Hall" }]);
  });

  it("joins a run that starts at a location the reader may open to the ones above that", () => {
    const v = view([loc("top", "Top", "", [hq]), loc(CAMPUS, "Campus", "top")]);
    expect(pathOf(v, { above: [{ id: CAMPUS, name: "campus", label: "Campus" }, tower, hall] })).toEqual([
      { label: "Headquarters" }, { id: "top", label: "Top" }, { id: CAMPUS, label: "Campus" }, { label: "Tower" }, { label: "hq-hall" },
    ]);
  });

  it("is nothing for a thing with no location, and ends on a loop", () => {
    expect(pathOf(view([]), {})).toEqual([]);
    expect(pathOf(undefined, { location: "hall" })).toEqual([]);
    const loop = view([loc("a", "A", "b"), loc("b", "B", "a")]);
    expect(pathOf(loop, { location: "a" }).map((p) => p.label)).toEqual(["B", "A"]);
  });
});

describe("a system's path", () => {
  const v = view(
    [loc("hq", "Headquarters"), loc("room", "Room", "hq"), loc("rack", "Rack Room", "hq")],
    [sys("alone", "room"), sys("one", "rack"), sys("two", "rack"), sys("hidden", undefined, [hq, tower, hall]), sys("loose")],
  );
  it("ends its path at the location's parent only where the system is titled by that location", () => {
    expect(systemPath(v, "alone").map((p) => p.label)).toEqual(["Headquarters", "Room"]);
    expect(systemTrail(v, "alone").map((p) => p.label)).toEqual(["Headquarters"]);
    expect(systemTrail(v, "one").map((p) => p.label)).toEqual(["Headquarters", "Rack Room"]);
  });
  it("keeps a location the reader may not open, which no title names", () => {
    expect(systemTrail(v, "hidden").map((p) => p.label)).toEqual(["Headquarters", "Tower", "hq-hall"]);
  });
  it("is nothing where it is placed nowhere, or not in the view", () => {
    expect(systemTrail(v, "loose")).toEqual([]);
    expect(systemTrail(v, "absent")).toEqual([]);
  });
});

describe("a component's path", () => {
  const v = view([loc("hq", "Headquarters"), loc("room", "Room", "hq")], [sys("s", "room"), sys("closed", undefined, [hq, hall])]);
  it("is its own location, open or closed, before its system's", () => {
    expect(componentPath(v, { location_id: "hq", location: "hq" }, "s").map((p) => p.label)).toEqual(["Headquarters"]);
    expect(componentPath(v, { location_withheld: true, location: "hq-hall", above: [hq, hall] }, "s")).toEqual([{ label: "Headquarters" }, { label: "hq-hall" }]);
    // A server from before the run was sent still names the one location.
    expect(componentPath(v, { location_withheld: true, location: "vault", location_label: "Vault" }, "s")).toEqual([{ label: "Vault" }]);
  });
  it("is that of the component it sits in before its system's, when it has none of its own", () => {
    expect(componentPath(v, { location_inherited: true, above: [hq, hall] }, "s")).toEqual([{ label: "Headquarters" }, { label: "hq-hall" }]);
  });
  it("is its system's when it has none of its own", () => {
    expect(componentPath(v, {}, "s").map((p) => p.label)).toEqual(["Headquarters", "Room"]);
    expect(componentPath(v, {}, "closed")).toEqual([{ label: "Headquarters" }, { label: "hq-hall" }]);
    expect(componentPath(v, {}, undefined)).toEqual([]);
  });
});

describe("a path in the top bar and in words", () => {
  it("links the ones with an id and leaves the rest as text, two of one name told apart", () => {
    const crumbs = pathCrumbs([{ label: "Main" }, { label: "Main" }, { id: "hall", label: "Hall" }]);
    expect(crumbs.map((c) => [c.label, c.href])).toEqual([["Main", undefined], ["Main", undefined], ["Hall", "/locations/hall"]]);
    expect(new Set(crumbs.map((c) => c.key)).size).toBe(3);
  });
  it("reads as one line, outermost first", () => {
    expect(pathText([{ label: "Headquarters" }, { id: "x", label: "Hall" }])).toBe("Headquarters / Hall");
  });
});
