import { describe, expect, it } from "vitest";
import { wherePath, componentAddress, componentWithAddress, distinctTexts, systemAddress, systemOwnName, systemWithAddress } from "./system_name";
import { uuidFor } from "./testids";

// A system is known by two things (#2757): the name a company gave its room
// ("Curie") and where the room is (its location, "Hq Tower 12 01"). The
// address rides beside the name wherever a system is named, except where it is
// the name already: a system called for its room says it once.
describe("a system's name and its address", () => {
  const curie = { name: "hq-conf-1", label: "Curie" };
  const room = { name: "hq-tower-12-01", label: "Hq Tower 12 01" };

  it("reads the location's label as the address", () => {
    expect(systemAddress(curie, room)).toBe("Hq Tower 12 01");
    expect(systemWithAddress(curie, room)).toBe("Curie · Hq Tower 12 01");
  });

  it("falls back to the location's name when it has no label", () => {
    expect(systemAddress(curie, { name: "hq-tower-12-01" })).toBe("hq-tower-12-01");
  });

  it("has no address for a system with no location", () => {
    expect(systemAddress(curie, undefined)).toBeUndefined();
    expect(systemWithAddress(curie, null)).toBe("Curie");
  });

  it("says it once when the system is named for its room", () => {
    expect(systemAddress({ name: "dev-board", label: "Boardroom A" }, { name: "boardroom-a", label: "Boardroom A" })).toBeUndefined();
    expect(systemWithAddress({ name: "dev-board", label: "Boardroom A" }, { name: "boardroom-a", label: "Boardroom A" })).toBe("Boardroom A");
  });

  it("reads a system's name when it has no label", () => {
    expect(systemWithAddress({ name: "hq-conf-1" }, room)).toBe("hq-conf-1 · Hq Tower 12 01");
  });
});

// A product's generated label repeats across a fleet (five "Conferencing Bar"),
// so a list of components says which system each one is in (#3633).
describe("a component's name and the system it is in", () => {
  const systems = new Map([["s1", { name: "hq-conf-1", label: "Curie" }]]);
  const locations = new Map([["l1", { name: "hq-12", label: "Hq Tower 12" }]]);
  const bar = { name: "bar-1", label: "Conferencing Bar" };

  it("reads the system's label as the address", () => {
    expect(componentAddress({ ...bar, system_id: "s1", location_id: "l1" }, systems, locations)).toBe("Curie");
    expect(componentWithAddress({ ...bar, system_id: "s1" }, systems, locations)).toBe("Conferencing Bar · Curie");
  });

  it("falls back to its place when it is in no system the reader sees", () => {
    expect(componentAddress({ ...bar, location_id: "l1" }, systems, locations)).toBe("Hq Tower 12");
    expect(componentAddress({ ...bar, system_id: "gone", location_id: "l1" }, systems, locations)).toBe("Hq Tower 12");
  });

  it("is the name alone when it is placed nowhere", () => {
    expect(componentWithAddress(bar, systems, locations)).toBe("Conferencing Bar");
  });
});

// Two sites can each have a "Huddle 1" with a "Conferencing Bar" in it, so the
// address alone does not always tell two choices apart (#3633).
describe("choices that would read the same", () => {
  it("adds the name to each one that repeats, and leaves the others alone", () => {
    expect(
      distinctTexts([
        { id: uuidFor("hq-bar-1"), name: "hq-bar-1", text: "Conferencing Bar · Huddle 1" },
        { id: uuidFor("regional-bar-1"), name: "regional-bar-1", text: "Conferencing Bar · Huddle 1" },
        { id: uuidFor("hq-codec-1"), name: "hq-codec-1", text: "Codec · Auditorium" },
      ]).map((c) => c.text),
    ).toEqual(["Conferencing Bar · Huddle 1 (hq-bar-1)", "Conferencing Bar · Huddle 1 (regional-bar-1)", "Codec · Auditorium"]);
  });
});

// Where a thing is, root first, the way the page's breadcrumb reads (#3739).
describe("wherePath", () => {
  const loc = (id: string, label: string, parent?: string) => ({ id, name: id, label, parent_id: parent && uuidFor(parent) });
  const locations = new Map([loc("hq", "Headquarters"), loc("tower", "Tower", "hq"), loc("f12", "Floor 12", "tower")].map((l) => [uuidFor(l.id), { ...l, id: uuidFor(l.id) }]));
  const aud = { id: uuidFor("aud"), name: "aud", label: "Auditorium", location_id: uuidFor("f12") };
  const systems = new Map([[aud.id, aud]]);

  it("walks a system's location up to the root, root first", () => {
    expect(wherePath({ ...aud, label: "Auditorium" }, "system", systems, locations)).toEqual(["Headquarters", "Tower", "Floor 12"]);
  });

  it("ends a component's path with the system it is in", () => {
    const codec = { id: uuidFor("codec"), name: "codec", label: "Codec", system_id: aud.id };
    expect(wherePath(codec, "component", systems, locations)).toEqual(["Headquarters", "Tower", "Floor 12", "Auditorium"]);
  });

  it("uses a component's own location when it is in no system, and leaves out a step that only repeats its own label", () => {
    const loose = { id: uuidFor("loose"), name: "loose", label: "Floor 12", location_id: uuidFor("f12") };
    expect(wherePath(loose, "component", systems, locations)).toEqual(["Headquarters", "Tower"]);
    expect(wherePath({ id: uuidFor("x"), name: "x", label: "X" }, "component", systems, locations)).toEqual([]);
  });
});

describe("a system's own name, when its label is its place (#3314)", () => {
  const place = { name: "floor-13", label: "Floor 13" };
  it("is the name when the label is the place's label", () => {
    expect(systemOwnName({ name: "board-room-13", label: "Floor 13" }, place)).toBe("board-room-13");
  });
  it("is nothing when the address already tells the two apart", () => {
    expect(systemOwnName({ name: "board-room-13", label: "Board Room 13" }, place)).toBeUndefined();
  });
  it("is nothing when the name is the label, or there is no place", () => {
    expect(systemOwnName({ name: "Floor 13" }, place)).toBeUndefined();
    expect(systemOwnName({ name: "board-room-13", label: "Floor 13" }, undefined)).toBeUndefined();
  });
});
