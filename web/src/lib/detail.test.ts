import { describe, expect, it } from "vitest";
import { contentsOf, glanceMembers, memberModel, slotsOf, systemsAtLocation } from "./detail";
import { type FleetView } from "./fleet";
import { uuidFor } from "./testids";

// The detail view's model (#872): systems are the unit Omniglass monitors,
// locations are folders and metadata, components are the pieces of systems. One
// view per system, its location as context; a location always has its own page
// (ADR-4129).

const loc = (h: string, label: string, parent = "") => ({
  id: uuidFor(h), name: h, label, location_type: "room", location_type_id: uuidFor("t-room"), parent: parent ? uuidFor(parent) : undefined, health: "healthy",
});
const sys = (h: string, label: string, at: string) => ({ id: uuidFor(h), name: h, label, location: at ? uuidFor(at) : undefined, health: "healthy", dots: [] });

const view = {
  locations: [
    loc("campus", "East Campus"), loc("hall", "Innovation Hall", "campus"), loc("aud", "Auditorium", "hall"),
    loc("lab", "Media Lab", "hall"), loc("rack", "Rack Room", "hall"),
  ],
  systems: [
    sys("s-aud", "Auditorium", "aud"),
    sys("s-lab-1", "Media Lab", "lab"), sys("s-lab-2", "Media Lab Teaching 2", "lab"),
    sys("s-loose", "Signage", ""),
  ],
} as unknown as FleetView;

describe("the systems at a location", () => {
  it("lists the systems at a location by label", () => {
    expect(systemsAtLocation(view, uuidFor("lab")).map((s) => s.label)).toEqual(["Media Lab", "Media Lab Teaching 2"]);
  });
});

describe("the slots a component fills", () => {
  const declared = [
    { name: "dsp", label: "DSP", assigned_to: ["dsp-1"] },
    { name: "amp", label: "Amplifier", assigned_to: ["amp-1", "dsp-1"] },
    { name: "cam", label: "", assigned_to: [] },
  ];
  it("names every slot the component staffs, by label", () => {
    expect(slotsOf("dsp-1", declared)).toEqual(["DSP", "Amplifier"]);
  });
  it("never reads a child system of the same name as the component", () => {
    expect(slotsOf("dsp-1", [...declared, { name: "half", label: "Half", holds: "systems", assigned_to: ["dsp-1"] }])).toEqual(["DSP", "Amplifier"]);
  });
  it("says nothing for a member filling no slot", () => {
    expect(slotsOf("panel-1", declared)).toEqual([]);
  });
});

describe("a system's components as rows", () => {
  const body = {
    unopened: [] as string[],
    cards: [
      { componentId: "c-bar", name: "videobar-1", down: false, shared: ["Overflow Room"], slots: [{ label: "Conferencing Bar" }], noSlot: false },
      { componentId: "c-pow", name: "device-1", down: false, shared: [], slots: [], noSlot: true },
    ],
    groups: [
      { name: "mic", label: "Room Microphone", quorum: 2, satisfying: 1, healthy: 1, short: 1, spare: 1, empty: 1, members: ["mic-1"], unopened: [], memberCards: [
        { componentId: "c-mic", name: "mic-1", down: true, shared: [], slots: [{ label: "Room Microphone", position: "Left" }], noSlot: false },
        { componentId: "c-bar2", name: "bar-2", down: false, shared: [], slots: [{ label: "Room Microphone" }, { label: "Conferencing Bar" }], noSlot: false },
      ] },
      { name: "disp", label: "Main Display", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0, empty: 1, members: [], unopened: [], memberCards: [] },
    ],
  };
  const ctx = {
    health: (id: string) => (id === "c-mic" ? "outage" as const : "healthy" as const),
    alarm: (id: string) => (id === "c-mic" ? "No route to host" : undefined),
    product: (id: string) => ({ "c-bar": "Lyra Bar 80" } as Record<string, string>)[id] ?? "",
    label: (id: string, name: string) => (id === "c-bar" ? "Video Bar" : name),
    icon: () => "box",
  };

  it("names each ungrouped member's slot, product and the systems it also serves", () => {
    const m = memberModel(body, ctx);
    expect(m.rows.map((r) => [r.label, r.slot, r.product, r.also.join(",")])).toEqual([
      ["Video Bar", "Conferencing Bar", "Lyra Bar 80", "Overflow Room"],
      ["device-1", "", "", ""],
    ]);
    expect(m.rows[1].noSlot).toBe(true);
  });

  // A staffed seat whose occupant is down is a failure the alarms explain,
  // not an empty slot: the live console drew "empty slot" under a slot whose
  // one device had dropped off the network.
  it("draws an empty slot only for a seat nobody staffs, never for a down occupant", () => {
    const m = memberModel({ cards: [], unopened: [], groups: [
      { name: "dsp", label: "DSP", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0, empty: 0, members: ["dsp-1"], unopened: [], memberCards: [
        { componentId: "c-dsp", name: "dsp-1", down: true, shared: [], slots: [{ label: "DSP" }], noSlot: false },
      ] },
    ] }, ctx);
    expect(m.groups[0].empty).toBe(0);
    // No alarm of the system's is open on the slot, so the slot says nothing (#3645).
    expect(m.groups[0].tone).toBeNull();
  });

  // What a short slot does to the system is the shipped rules' to decide (#3645):
  // the group takes its tone from the system's open alarm on that slot.
  it("tones a slot by the system's open alarm on it, never by its impact", () => {
    const group = { name: "dsp", label: "DSP", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0, empty: 0, members: ["dsp-1"], unopened: [], memberCards: [] };
    expect(memberModel({ cards: [], unopened: [], groups: [group] }, { ...ctx, slotEffect: () => "outage" as const }).groups[0].tone).toBe("outage");
  });

  it("an empty seat reads quiet: a slot short of components is a gap the Warning names, never a health", () => {
    const group = { name: "spare", label: "Spare", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0, empty: 1, members: [], unopened: [], memberCards: [] };
    expect(memberModel({ cards: [], unopened: [], groups: [group] }, ctx).groups[0]).toMatchObject({ tone: null, empty: 1 });
  });

  it("reads a slot with a quorum of 0 as Optional, and says how many are healthy where fewer than are working", () => {
    const opt = { name: "monitor", label: "Confidence monitor", quorum: 0, satisfying: 0, healthy: 0, short: 0, spare: 0, empty: 0, members: [], unopened: [], memberCards: [] };
    const two = { name: "mic", label: "Mic", quorum: 2, satisfying: 2, healthy: 1, short: 0, spare: 0, empty: 0, members: [], unopened: [], memberCards: [] };
    const m = memberModel({ cards: [], unopened: [], groups: [opt, two] }, ctx);
    expect(m.groups.map((g) => g.arithmetic)).toEqual(["Optional", "2 of 2, 1 healthy"]);
  });

  it("a child system's row opens a system", () => {
    const m = memberModel({ unopened: [], cards: [{ componentId: "", systemId: "s-a", name: "half-a", down: false, shared: [], slots: [{ label: "Half" }], noSlot: false }], groups: [] }, { ...ctx, system: () => ({ label: "Half A", health: "healthy" as const }) });
    expect(m.rows[0]).toMatchObject({ kind: "system", id: "s-a", label: "Half A", health: "healthy", product: "" });
  });

  it("names a hidden occupant as a held seat, never an empty slot", () => {
    const m = memberModel({ cards: [], unopened: [], groups: [
      { name: "mic", label: "Mic", quorum: 3, satisfying: 3, healthy: 3, short: 0, spare: 0, empty: 0, members: ["mic-1"], unopened: ["Far Mic", "Far Mixer"], memberCards: [
        { componentId: "c-mic", name: "mic-1", down: false, shared: [], slots: [{ label: "Mic" }], noSlot: false },
      ] },
      { name: "disp", label: "Display", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0, empty: 0, members: [], unopened: ["Far Mic"], memberCards: [] },
    ] }, ctx);
    expect(m.groups.map((g) => [g.empty, g.unopened, g.tone])).toEqual([[0, ["Far Mic", "Far Mixer"], null], [0, ["Far Mic"], null]]);
  });

  it("lists a loose member the reader may not open as a name with nothing to press", () => {
    const m = memberModel({ cards: [], groups: [], unopened: ["Far Amplifier"] }, ctx);
    expect(m.rows).toEqual([expect.objectContaining({ id: "", label: "Far Amplifier", health: null, product: "", noSlot: true })]);
    expect(glanceMembers(m)).toEqual([]);
  });

  it("groups a slot only where it says something a column cannot, with its arithmetic and its gap", () => {
    const m = memberModel(body, ctx);
    expect(m.groups.map((g) => [g.label, g.arithmetic, g.tone, g.empty])).toEqual([
      ["Room Microphone", "1 of 2, 1 spare", null, 1],
      ["Main Display", "0 of 1", null, 1],
    ]);
    expect(m.groups[0].members[0]).toMatchObject({ label: "mic-1", slot: "Left", health: "outage", alarm: "No route to host" });
    // A grouped member keeps the other slots it fills: its one home is the
    // group, so the column names what the group's header does not.
    expect(m.groups[0].members[1].slot).toBe("Conferencing Bar");
  });
});

describe("the members At a glance lists (#3163)", () => {
  const ctx = { health: () => "healthy" as const, alarm: () => undefined, product: () => "", label: (_: string, name: string) => name, icon: () => "box" };
  const card = (componentId: string, name: string, slots: string[], noSlot = false) => ({ componentId, name, down: false, shared: [], slots: slots.map((label) => ({ label })), noSlot });

  it("lists each slot-bound member once, in the order the Components section lists them", () => {
    const m = memberModel({
      unopened: [],
      cards: [card("c-bar", "videobar-1", ["Conferencing Bar"]), card("c-loose", "device-1", [], true)],
      groups: [
        { name: "mic", label: "Mic", quorum: 2, satisfying: 2, healthy: 2, short: 0, spare: 0, empty: 0, members: ["mic-1", "videobar-1"], unopened: ["Far Mic"], memberCards: [card("c-mic", "mic-1", ["Mic"]), card("c-bar", "videobar-1", ["Mic", "Conferencing Bar"])] },
      ],
    }, ctx);
    expect(glanceMembers(m).map((r) => r.id)).toEqual(["c-bar", "c-mic"]);
  });

  it("names no hidden occupant: only the rows the reader may see", () => {
    const m = memberModel({ cards: [], unopened: [], groups: [{ name: "d", label: "Display", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0, empty: 0, members: [], unopened: ["Far Mic"], memberCards: [] }] }, ctx);
    expect(glanceMembers(m)).toEqual([]);
  });
});

describe("what a location holds", () => {
  const types = [{ name: "room", label: "Room" }, { name: "floor", label: "Floor" }];
  it("counts the locations directly beneath it by their type's label, as the outline does", () => {
    expect(contentsOf(view, uuidFor("hall"), types)).toBe("3 rooms");
  });
  it("says Empty for a location holding nothing beneath it", () => {
    expect(contentsOf(view, uuidFor("aud"), types)).toBe("Empty");
  });
});
