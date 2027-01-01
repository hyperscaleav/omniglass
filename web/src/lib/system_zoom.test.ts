import { describe, expect, it } from "vitest";
import { alarmRows, componentCards, sinceOf, slotAlarmEffects, systemZoomVM } from "./system_zoom";
import { glanceMembers, memberModel } from "./detail";
import { severityScale } from "./severity";
import type { FleetView } from "./fleet";
import type { EffectiveSlot, FleetHealth } from "./system_zoom";
import { uuidFor } from "./testids";
import { SEEDED_LEVELS } from "./testseverity";

// The system zoom's view model (#636): the typed slots a system needs filled,
// merged from the two reads that each carry half the story. The health read
// has the figures and the choice grouping (satisfying, short, active, down);
// the slots read has the declaration (accepted types, pinned products,
// positions). Merged by slot name, grouped by choice, and never recomputed:
// every figure on a card is the server's own.

const view: FleetView = {
  locations: [
    {
      id: uuidFor("sz-room"),
      name: "boardroom-a",
      label: "Boardroom A",
      location_type: "room",
      location_type_id: uuidFor("szt-room"),
      parent: "",
      health: "degraded",
    },
  ],
  systems: [
    {
      id: uuidFor("sz-sys"),
      name: "boardroom",
      label: "Boardroom",
      location: uuidFor("sz-room"),
      health: "degraded",
      dots: [
        { component: uuidFor("sz-c-bar"), name: "videobar-1", health: "healthy", primary: true, shared: true },
        { component: uuidFor("sz-c-mic"), name: "mic-1", health: "outage", primary: true, shared: false },
        { component: uuidFor("sz-c-power"), name: "device-1", health: "healthy", primary: true, shared: false },
      ],
    },
    {
      id: uuidFor("sz-other"),
      name: "overflow",
      label: "Overflow Room",
      location: null,
      health: "healthy",
      dots: [{ component: uuidFor("sz-c-bar"), name: "videobar-1", health: "healthy", primary: false, shared: true }],
    },
  ],
} as unknown as FleetView;

const health: FleetHealth = {
  health: "degraded",
  slots: [
    // Unconditional, occupant down: the failure gap.
    {
      name: "room-mic", label: "Room Microphone", quorum: 2, satisfying: 1, healthy: 1, short: 1, spare: 0,
      impaired: true, active: true, assigned_to: ["videobar-1", "mic-1"], down: ["mic-1"],
      alarms: [
        { id: "al-1", component: "mic-1", component_id: uuidFor("sz-c-mic"), severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" },
        { id: "al-2", component: "mic-1", component_id: uuidFor("sz-c-mic"), severity: "warning", message: "Fan speed high", raised_at: "2026-08-15T13:00:00Z" },
      ],
    },
    // Unconditional, nobody staffed: the commissioning gap.
    {
      name: "main-display", label: "Main Display", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
      impaired: true, active: true, assigned_to: [], down: [], alarms: [],
    },
    // A choice answered by all-in-one: the bar staffs it.
    {
      name: "conf-bar", label: "Conferencing Bar", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0,
      impaired: false, active: true, assigned_to: ["videobar-1"], down: [], alarms: [],
      choice: "conferencing", alternate: "all-in-one",
    },
    // The losing alternate's slots: legal build, not outstanding work.
    {
      name: "conf-codec", label: "conf-codec", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
      impaired: true, active: false, assigned_to: [], down: [],
      alarms: [{ id: "al-ghost", component: "ghost-1", component_id: uuidFor("sz-c-ghost"), severity: "high", message: "From the build not in use", raised_at: "2026-08-10T00:00:00Z" }],
      choice: "conferencing", alternate: "component-system",
    },
  ],
  systems: [],
  transitions: [
    { ts: "2026-08-01T09:00:00Z", health: "healthy" },
    { ts: "2026-08-15T14:20:00Z", health: "degraded" },
  ],
} as unknown as FleetHealth;

const declared: EffectiveSlot[] = [
  {
    name: "room-mic", label: "Room Microphone", quorum: 2, assigned: 2, from_standard: true,
    accepted_types: ["microphone", "video-bar"], pinned_products: [], assigned_to: ["videobar-1", "mic-1"],
    positions: [1, 3], position_labels: ["Left", "", "Right"], understaffed: 0,
  },
  {
    name: "main-display", label: "Main Display", quorum: 1, assigned: 0, from_standard: true,
    accepted_types: ["display"], pinned_products: ["samsung-qm55"], assigned_to: [], positions: [], position_labels: [], understaffed: 1,
  },
  {
    name: "conf-bar", label: "Conferencing Bar", quorum: 1, assigned: 1, from_standard: true,
    accepted_types: ["video-bar"], pinned_products: [], assigned_to: ["videobar-1"], alternate: "conferencing/all-in-one",
    positions: [1], position_labels: [],
  },
  {
    name: "conf-codec", label: "conf-codec", quorum: 1, assigned: 0, from_standard: true,
    accepted_types: ["codec"], pinned_products: [], assigned_to: [], alternate: "conferencing/component-system",
    positions: [], position_labels: [],
  },
] as unknown as EffectiveSlot[];

const vm = () => systemZoomVM(health, declared, view, uuidFor("sz-sys"));

describe("systemZoomVM", () => {
  it("merges figures with declarations by slot name, verbatim", () => {
    const mic = vm().unconditional.find((s) => s.name === "room-mic")!;
    expect(mic.satisfying).toBe(1);
    expect(mic.quorum).toBe(2);
    expect(mic.acceptedTypes).toEqual(["microphone", "video-bar"]);
    const display = vm().unconditional.find((s) => s.name === "main-display")!;
    expect(display.pinnedProducts).toEqual(["samsung-qm55"]);
  });

  // The seats nobody fills are the slots read's own count (#3645), never worked
  // out here from the quorum and who is listed.
  it("takes a slot's empty seats from the server", () => {
    const mic = vm().unconditional.find((s) => s.name === "room-mic")!;
    const display = vm().unconditional.find((s) => s.name === "main-display")!;
    expect(mic.empty).toBe(0);
    expect(display.empty).toBe(1);
  });

  it("marks each occupant's own state and position label", () => {
    const mic = vm().unconditional.find((s) => s.name === "room-mic")!;
    expect(mic.occupants.map((o) => o.name)).toEqual(["videobar-1", "mic-1"]);
    // The id rides beside the name so the page can open the leaf: names repeat
    // across rooms, ids do not.
    expect(mic.occupants.map((o) => o.componentId)).toEqual([uuidFor("sz-c-bar"), uuidFor("sz-c-mic")]);
    expect(mic.occupants[1].down).toBe(true);
    expect(mic.occupants[0].down).toBe(false);
    // positions [1, 3] against labels ["Left", "", "Right"]: 1-based, gaps legal.
    expect(mic.occupants[0].positionLabel).toBe("Left");
    expect(mic.occupants[1].positionLabel).toBe("Right");
  });

  // The two reads list occupants independently (each is the reader's own
  // view, #3029 and #3037), so a position belongs to an occupant by its name,
  // never by where it sits in either list (#3033).
  it("matches a position to its occupant by name, never by index, and carries the hidden count", () => {
    const h = {
      ...health,
      slots: [{ name: "room-mic", label: "Room Microphone", quorum: 3, satisfying: 2, healthy: 2, short: 1, spare: 0, impaired: true, active: true, assigned_to: ["mic-1"], hidden: 2, down: [], alarms: [] }],
    } as unknown as FleetHealth;
    const d = [{
      name: "room-mic", label: "Room Microphone", quorum: 3, assigned: 3, from_standard: true,
      accepted_types: ["microphone"], pinned_products: [], assigned_to: ["videobar-1", "mic-1"], positions: [1, 3], position_labels: ["Left", "", "Right"],
    }] as unknown as EffectiveSlot[];
    const mic = systemZoomVM(h, d, view, uuidFor("sz-sys")).unconditional[0];
    expect(mic.occupants.map((o) => [o.name, o.positionLabel, o.position])).toEqual([["mic-1", "Right", 3]]);
    expect(mic.hidden).toBe(2);
    // Hidden occupants hold seats: none is empty.
    expect(mic.empty).toBe(0);
  });

  // A service fills a slot and is no member (#3756): it has no dot in the system,
  // so the slot's own word for it is what the row reads. One the reader may not
  // open has no id and no health, and is still named (ADR-3869).
  it("lists a service in a slot, one the reader can't open too", () => {
    const h = {
      ...health,
      slots: [{
        name: "meetings", label: "Meeting service", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 1, impaired: false, active: true, assigned_to: ["ucc"], hidden: 0, down: [], alarms: [],
        services: [{ component: "ucc", component_label: "UCC Platform", component_id: uuidFor("ucc"), health: "healthy", presence: "missing" }, { component: "ucc-b" }],
      }],
    } as unknown as FleetHealth;
    const vm = systemZoomVM(h, [], view, uuidFor("sz-sys"));
    expect(vm.unconditional[0].occupants.map((o) => [o.name, o.componentId, o.service?.label, o.service?.health, o.down])).toEqual([
      ["ucc", uuidFor("ucc"), "UCC Platform", "healthy", false], ["ucc-b", "", "ucc-b", undefined, false],
    ]);
    const none = { health: () => null, alarm: () => undefined, product: () => "", label: (_: string, n: string) => n, icon: () => "" };
    const rows = memberModel(componentCards(vm), none);
    expect(rows.rows.filter((r) => !r.noSlot).map((r) => [r.id, r.label, r.slot, r.health, r.record])).toEqual([
      [uuidFor("ucc"), "UCC Platform", "Meeting service", "healthy", "missing"], ["", "ucc-b", "Meeting service", null, undefined],
    ]);
    // It is not the system's own to headline.
    expect(glanceMembers(rows)).toEqual([]);
  });

  // One its service has not reported yet fills nothing: the slot is short, and
  // the seat it holds is its own, not an empty one beside it.
  it("draws a service that has not reported yet in the seat it holds", () => {
    const h = {
      ...health,
      slots: [{
        name: "meetings", label: "Meeting service", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0, impaired: true, active: true, assigned_to: [], hidden: 0, down: [], alarms: [],
        services: [{ component: "ucc", health: "healthy", presence: "never_reported" }],
      }],
    } as unknown as FleetHealth;
    const slots = [{ name: "meetings", quorum: 1, understaffed: 1, assigned_to: [], positions: [] }] as unknown as Parameters<typeof systemZoomVM>[1];
    const none = { health: () => null, alarm: () => undefined, product: () => "", label: (_: string, n: string) => n, icon: () => "" };
    const [group] = memberModel(componentCards(systemZoomVM(h, slots, view, uuidFor("sz-sys"))), none).groups;
    expect([group.arithmetic, group.empty, group.members.map((r) => [r.name, r.record])]).toEqual(["0 of 1", 0, [["ucc", "never"]]]);
  });

  it("names the other system a shared occupant serves", () => {
    const bar = vm().choices[0].alternates.find((a) => a.name === "all-in-one")!.slots[0];
    expect(bar.occupants[0].sharedWith).toEqual(["Overflow Room"]);
    const mic = vm().unconditional.find((s) => s.name === "room-mic")!;
    expect(mic.occupants[1].sharedWith).toEqual([]);
  });

  it("carries only the build in use per choice: the alternate a room did not choose is the editor's business", () => {
    const conf = vm().choices.find((c) => c.name === "conferencing")!;
    expect(conf.activeAlternate).toBe("all-in-one");
    expect(conf.alternates.map((a) => a.name)).toEqual(["all-in-one"]);
    expect(conf.alternates[0].slots.map((r) => r.name)).toEqual(["conf-bar"]);
    // The losing build's slot is nowhere on the zoom.
    const all = [...vm().unconditional, ...vm().choices.flatMap((c) => c.alternates.flatMap((a) => a.slots))];
    expect(all.find((r) => r.name === "conf-codec")).toBeUndefined();
  });

  it("puts a member filling no slot in the no-slot strip, no error", () => {
    expect(vm().noSlot.map((m) => m.name)).toEqual(["device-1"]);
    expect(vm().noSlot[0].sharedWith).toEqual([]);
  });
});

describe("alarmRows", () => {
  const now = Date.parse("2026-08-15T17:00:00Z");
  it("flattens the active slots' alarms worst-first, joined to the slot and the component's id", () => {
    const rows = alarmRows(health, SEEDED_LEVELS);
    expect(rows.map((r) => r.severity)).toEqual(["high", "warning"]);
    expect(rows[0]).toMatchObject({
      message: "No route to host",
      component: "mic-1",
      componentId: uuidFor("sz-c-mic"),
      slotLabel: "Room Microphone",
    });
  });

  // #2459: every member's open alarms, slotted or not. A member outside every
  // slot says so; a slotted member whose alarm impairs nothing says which slot
  // it sits in; the build not in use stays out.
  it("lists every member's open alarm, saying where each member sits", () => {
    const withMembers = {
      ...health,
      members: [
        { name: "mic-1", id: uuidFor("sz-c-mic"), health: "outage", outside_slot: false, slot: "room-mic",
          alarms: [{ id: "al-1", component: "mic-1", component_id: uuidFor("sz-c-mic"), severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" }] },
        { name: "videobar-1", id: uuidFor("sz-c-bar"), health: "degraded", outside_slot: false, slot: "room-mic",
          alarms: [{ id: "al-bar", component: "videobar-1", component_id: uuidFor("sz-c-bar"), severity: "warning", message: "Fan", raised_at: "2026-08-15T12:00:00Z" }] },
        { name: "amp-1", id: uuidFor("sz-c-amp"), health: "outage", outside_slot: true,
          alarms: [{ id: "al-amp", component: "amp-1", component_id: uuidFor("sz-c-amp"), severity: "high", message: "Powered off", raised_at: "2026-08-15T15:00:00Z" }] },
        { name: "ghost-1", id: uuidFor("sz-c-ghost"), health: "outage", outside_slot: false, slot: "conf-codec",
          alarms: [{ id: "al-ghost", component: "ghost-1", component_id: uuidFor("sz-c-ghost"), severity: "high", message: "From the build not in use", raised_at: "2026-08-10T00:00:00Z" }] },
      ],
    } as never;
    const rows = alarmRows(withMembers, SEEDED_LEVELS);
    expect(rows.map((r) => r.id).sort()).toEqual(["al-1", "al-2", "al-amp", "al-bar"]);
    expect(rows.find((r) => r.id === "al-amp")).toMatchObject({ outsideSlot: true, where: "not in a slot", componentId: uuidFor("sz-c-amp") });
    expect(rows.find((r) => r.id === "al-1")).toMatchObject({ outsideSlot: false, where: "in Room Microphone, below its quorum" });
    expect(rows.find((r) => r.id === "al-bar")).toMatchObject({ outsideSlot: false, where: "in Room Microphone" });
  });

  // A row says why an alarm that could move the system's health does not: its
  // slot is optional, or the slot still has enough components without it.
  it("says when the slot is optional or a spare covers the fault", () => {
    const row = (slot: Record<string, unknown>, severity: string, levels: typeof SEEDED_LEVELS | null = SEEDED_LEVELS) =>
      alarmRows({
        health: "healthy", systems: [], transitions: [],
        slots: [{ name: "panel", label: "Scheduling Panel", short: 0, spare: 0, active: true, assigned_to: ["panel-1"], down: [], alarms: [], ...slot }],
        members: [{ name: "panel-1", id: uuidFor("sz-c-panel"), health: "outage", outside_slot: false, slot: "panel",
          alarms: [{ id: "al-p", component: "panel-1", component_id: uuidFor("sz-c-panel"), severity, message: "No answer", raised_at: "2026-08-15T14:20:00Z" }] }],
      } as never, levels)[0]!.where;
    const optional = { quorum: 0, satisfying: 0, healthy: 0, impaired: false };
    const spare = { quorum: 1, satisfying: 1, healthy: 1, impaired: false };
    const workingNotHealthy = { quorum: 1, satisfying: 1, healthy: 0, impaired: false };
    expect(row(optional, "high")).toBe("in Scheduling Panel, optional");
    expect(row(spare, "high")).toBe("in Scheduling Panel, covered by a spare");
    expect(row(spare, "average")).toBe("in Scheduling Panel, covered by a spare");
    // Working but not healthy: this alarm is why the system is degraded.
    expect(row(workingNotHealthy, "average")).toBe("in Scheduling Panel");
    // A level that never moves health needs no reason, nor one not read yet.
    expect(row(spare, "info")).toBe("in Scheduling Panel");
    expect(row(spare, "high", null)).toBe("in Scheduling Panel");
  });

  it("never carries an alarm from a build not in use: an inactive slot's alarms did not move the health", () => {
    const rows = alarmRows(health, SEEDED_LEVELS);
    expect(rows.find((r) => r.message === "From the build not in use")).toBeUndefined();
  });

  it("renders one row per alarm even when one down component staffs two active slots (the wire repeats per slot)", () => {
    const doubled = {
      ...health,
      slots: [
        ...(health.slots ?? []),
        {
          name: "spare-mic", label: "Spare Microphone", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
          impaired: true, active: true, assigned_to: ["mic-1"], down: ["mic-1"],
          alarms: [{ id: "al-1", component: "mic-1", component_id: uuidFor("sz-c-mic"), severity: "high", message: "No route to host", raised_at: "2026-08-15T14:20:00Z" }],
        },
      ],
    } as never;
    const rows = alarmRows(doubled, SEEDED_LEVELS);
    expect(rows.filter((r) => r.id === "al-1")).toHaveLength(1);
  });

  // One rule raises one alarm per endpoint, so a display unplugged from both
  // its endpoints carries two alarms that read alike but for their instance.
  it("carries each alarm's instance, so two alarms of one rule on one component tell apart", () => {
    const twoEndpoints = {
      ...health,
      slots: [{
        name: "display", label: "Main Display", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
        impaired: true, active: true, assigned_to: ["display-1"], down: ["display-1"],
        alarms: [
          { id: "al-snmp", component: "display-1", component_id: uuidFor("sz-c-disp"), severity: "high", message: "Reachability lost", instance: "snmp", raised_at: "2026-08-15T14:20:01Z" },
          { id: "al-http", component: "display-1", component_id: uuidFor("sz-c-disp"), severity: "high", message: "Reachability lost", instance: "http", raised_at: "2026-08-15T14:20:00Z" },
          { id: "al-hand", component: "display-1", component_id: uuidFor("sz-c-disp"), severity: "warning", message: "Bezel cracked", raised_at: "2026-08-15T14:00:00Z" },
        ],
      }],
    } as never;
    const rows = alarmRows(twoEndpoints, SEEDED_LEVELS);
    expect(rows.map((r) => [r.message, r.instance])).toEqual([
      ["Reachability lost", "snmp"],
      ["Reachability lost", "http"],
      ["Bezel cracked", ""],
    ]);
  });

  it("names the component by the wire's name and links it by component_id, even off the projection", () => {
    const off = {
      ...health,
      slots: [{
        name: "dsp", label: "DSP", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
        impaired: true, active: true, assigned_to: [], down: [],
        alarms: [{ id: "al-dsp", component: "dsp-1", component_id: uuidFor("sz-c-dsp"), severity: "high", message: "No signal", raised_at: "2026-08-15T14:20:00Z" }],
      }],
    } as never;
    expect(alarmRows(off, SEEDED_LEVELS)[0]).toMatchObject({ component: "dsp-1", componentId: uuidFor("sz-c-dsp") });
  });

  // The health read carries the acknowledgement beside the alarm (#990), so the
  // strip offers and shows it without opening each component.
  it("carries the acknowledgement the health read reports, unacknowledged by default", () => {
    const acked = {
      ...health,
      slots: [{
        name: "dsp", label: "DSP", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
        impaired: true, active: true, assigned_to: [], down: [],
        alarms: [
          { id: "al-seen", component: "dsp-1", component_id: uuidFor("sz-c-dsp"), severity: "high", message: "Seen", raised_at: "2026-08-15T14:20:00Z", acknowledged: true, acknowledged_at: "2026-08-15T15:00:00Z", acknowledged_by: "alice" },
          { id: "al-new", component: "dsp-1", component_id: uuidFor("sz-c-dsp"), severity: "warning", message: "New", raised_at: "2026-08-15T14:30:00Z", acknowledged: false },
        ],
      }],
    } as never;
    const rows = alarmRows(acked, SEEDED_LEVELS);
    expect(rows.find((r) => r.id === "al-seen")).toMatchObject({ acknowledged: true, acknowledgedAt: "2026-08-15T15:00:00Z", acknowledgedBy: "alice" });
    expect(rows.find((r) => r.id === "al-new")).toMatchObject({ acknowledged: false, acknowledgedAt: null, acknowledgedBy: "" });
  });

  // The snooze rides beside the acknowledgement (#2448): without it a strip
  // would offer Snooze on an alarm that is already snoozed.
  it("carries the snooze the health read reports, none by default", () => {
    const h = {
      ...health,
      slots: [{
        name: "dsp", label: "DSP", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0,
        impaired: true, active: true, assigned_to: [], down: [],
        alarms: [
          { id: "al-snz", component: "dsp-1", component_id: uuidFor("sz-c-dsp"), severity: "high", message: "Quiet", raised_at: "2026-08-15T14:20:00Z", snoozed_until: "2026-08-15T16:00:00Z", snoozed_by: "alice" },
          { id: "al-loud", component: "dsp-1", component_id: uuidFor("sz-c-dsp"), severity: "warning", message: "Loud", raised_at: "2026-08-15T14:30:00Z" },
        ],
      }],
    } as never;
    const rows = alarmRows(h, SEEDED_LEVELS);
    expect(rows.find((r) => r.id === "al-snz")).toMatchObject({ snoozedUntil: "2026-08-15T16:00:00Z", snoozedBy: "alice" });
    expect(rows.find((r) => r.id === "al-loud")).toMatchObject({ snoozedUntil: null, snoozedBy: "" });
  });

  it("is empty for a healthy report", () => {
    expect(alarmRows({ ...health, slots: [] } as never)).toEqual([]);
  });
  void now;
});

describe("sinceOf", () => {
  it("names the last recorded transition and its age", () => {
    const now = Date.parse("2026-08-15T17:00:00Z");
    const s = sinceOf(health, now)!;
    expect(s.ts).toBe("2026-08-15T14:20:00Z");
    expect(s.ms).toBe(now - Date.parse("2026-08-15T14:20:00Z"));
  });

  it("is null when nothing was ever recorded", () => {
    expect(sinceOf({ ...health, transitions: [] } as never, Date.now())).toBeNull();
  });

  it("counts from the start of the current health, past a change of cause within it (#3102)", () => {
    const h = { ...health, transitions: [
      { ts: "2026-08-15T13:00:00Z", health: "healthy" },
      { ts: "2026-08-15T14:02:00Z", health: "outage", cause: "own" },
      { ts: "2026-08-15T14:20:00Z", health: "outage", cause: "impacted" },
    ] } as never;
    expect(sinceOf(h, Date.parse("2026-08-15T17:00:00Z"))!.ts).toBe("2026-08-15T14:02:00Z");
  });
});

// The components-first body (#790): a system shows the things in it, one card
// per component with a slot BADGE; slot-level grouping only where it earns it.
describe("componentCards", () => {
  const body = () => componentCards(systemZoomVM(health, declared, view, uuidFor("sz-sys")));

  it("gives every component one card with slot badges; a grouped component's one home is its group", () => {
    const { cards, groups } = body();
    // The bar staffs the grouped mic slot AND answers the choice: it renders
    // inside the group, wearing both badges, and never twice.
    expect(cards.find((c) => c.name === "videobar-1")).toBeUndefined();
    const bar = groups.find((g) => g.label === "Room Microphone")!.memberCards.find((c) => c.name === "videobar-1")!;
    expect(bar.slots.map((r) => r.label).sort()).toEqual(["Conferencing Bar", "Room Microphone"]);
    expect(bar.slots.find((r) => r.label === "Room Microphone")!.position).toBe("Left");
    expect(bar.componentId).toBe(uuidFor("sz-c-bar"));
    const power = cards.find((c) => c.name === "device-1")!;
    expect(power.slots).toEqual([]);
    expect(power.noSlot).toBe(true);
  });

  it("groups only where grouping says something: a quorum>1 or short slot, never the 1:1 case", () => {
    const groups = body().groups;
    // room-mic: quorum 2, short 1 -> grouped with its arithmetic.
    const mic = groups.find((g) => g.label === "Room Microphone")!;
    expect(mic.quorum).toBe(2);
    expect(mic.short).toBe(1);
    expect(mic.members).toEqual(["videobar-1", "mic-1"]);
    // conf-bar: quorum 1, whole -> its occupant renders as a plain card, no group.
    expect(groups.find((g) => g.label === "Conferencing Bar")).toBeUndefined();
  });

  it("an unstaffed slot is an empty group wearing the slot badge, never a card", () => {
    const display = body().groups.find((g) => g.label === "Main Display")!;
    expect(display.members).toEqual([]);
    expect(display.short).toBe(1);
    expect(body().cards.some((c) => c.slots.some((r) => r.label === "Main Display"))).toBe(false);
  });

  it("never surfaces a slot from the build not in use", () => {
    const all = [...body().cards.flatMap((c) => c.slots.map((r) => r.label)), ...body().groups.map((g) => g.label)];
    expect(all).not.toContain("conf-codec");
  });
});

// A system's own alarms (#3200): a standard rule's evaluation over its slots
// together rides the health report's alarms, on the system, not a member.
describe("alarmRows, the system's own alarms", () => {
  const sysAlarm = (over: Record<string, unknown>) => ({
    id: "sa-1", owner_kind: "system", component: "", component_id: "", system: "sz", system_id: "sys-1",
    severity: "high", message: "No picture", dedup_key: "no-picture", raised_at: "2026-08-15T16:30:00Z",
    active: true, acknowledged: false, raised_by_rule: "no-picture", raised_by_rule_kind: "system_event_rule",
    slots: [{ slot: "display", component: "proj-1", component_id: "c-proj" }, { slot: "source" }],
    ...over,
  });
  it("lists them with their rule and slots, owned by the system and with no component", () => {
    const rows = alarmRows({ ...health, alarms: [sysAlarm({})] } as never, SEEDED_LEVELS);
    const row = rows.find((r) => r.id === "sa-1");
    expect(row).toMatchObject({ owner: "system", componentId: null, rule: "no-picture", slots: "display (proj-1), source", members: "proj-1", where: "on the system" });
  });
  it("carries what caused each alarm, for the box to fold it", () => {
    const root = sysAlarm({ id: "sa-root", message: "Routing mismatch", severity: "warning", raised_by_rule: "routing" });
    const kid = sysAlarm({ id: "sa-kid", severity: "high", caused: true, root_alarm: { id: "sa-root", component: "", component_id: "", message: "Routing mismatch" } });
    const rows = alarmRows({ ...health, alarms: [kid, root] } as never, SEEDED_LEVELS);
    expect(rows.find((r) => r.id === "sa-kid")).toMatchObject({ caused: true, root: { id: "sa-root" } });
    expect(rows.find((r) => r.id === "sa-root")).toMatchObject({ caused: false, root: null });
  });
});

// A slot may hold child systems (#3645): the report's members carry each one's
// kind and id, and its alarms name the system they are on.
describe("a slot that holds child systems", () => {
  const A = uuidFor("sz-half-a");
  const childAlarm = {
    id: "al-kid", component: "", component_id: "", system: "half-a", system_id: A, severity: "high", message: "No picture", raised_at: "2026-08-15T16:00:00Z", acknowledged: false,
  };
  const parent = {
    ...health,
    slots: [{ name: "half", label: "Room Half", quorum: 2, satisfying: 1, healthy: 1, short: 1, spare: 0, impaired: true, active: true, assigned_to: ["half-a", "mic-1"], hidden: 0, down: ["half-a"], alarms: [childAlarm] }],
    members: [
      { kind: "system", id: A, name: "half-a", health: "outage", outside_slot: false, slot: "half", alarms: [childAlarm] },
      // A child system may share a component's name; the two stay apart.
      { kind: "system", id: uuidFor("sz-half-mic"), name: "mic-1", health: "healthy", outside_slot: false, slot: "half", alarms: [] },
      { kind: "component", id: uuidFor("sz-c-mic"), name: "mic-1", health: "outage", outside_slot: true, alarms: [] },
    ],
    alarms: [{ id: "sa-half", severity: "high", message: "A slot has fewer working members than it needs", raised_at: "2026-08-15T16:00:00Z", raised_by_rule: "slot-outage", slots: [{ slot: "half", system: "half-a", system_id: A }] }],
  } as unknown as FleetHealth;
  const decl = [{ name: "half", label: "Room Half", quorum: 2, assigned: 2, understaffed: 0, from_standard: true, holds: "systems", accepted_standards: [], accepted_types: [], pinned_products: [], assigned_to: ["half-a", "mic-1"], positions: [1, 2], position_labels: [] }] as unknown as EffectiveSlot[];

  it("carries each child by its system id, never as a component", () => {
    const slot = systemZoomVM(parent, decl, view, uuidFor("sz-sys")).unconditional[0];
    expect(slot.occupants.map((o) => [o.name, o.componentId, o.systemId])).toEqual([["half-a", "", A], ["mic-1", "", uuidFor("sz-half-mic")]]);
    expect(slot.occupants[0].down).toBe(true);
  });

  it("keeps a component beside a child system of the same name", () => {
    const body = componentCards(systemZoomVM(parent, decl, view, uuidFor("sz-sys")));
    expect(body.groups[0].memberCards.map((c) => c.systemId)).toEqual([A, uuidFor("sz-half-mic")]);
    expect(body.cards.map((c) => c.componentId)).toContain(uuidFor("sz-c-mic"));
  });

  it("lists a child's alarm as that system's, once", () => {
    const rows = alarmRows(parent, SEEDED_LEVELS).filter((r) => r.id === "al-kid");
    expect(rows).toHaveLength(1);
    expect(rows[0]).toMatchObject({ owner: "child", systemId: A, component: "half-a", componentId: null, where: "in Room Half, below its quorum" });
  });

  it("names the child in the slots the system's own alarm is about", () => {
    expect(alarmRows(parent, SEEDED_LEVELS).find((r) => r.id === "sa-half")).toMatchObject({ owner: "system", slots: "half (half-a)" });
  });

  it("reads the worst open alarm on each slot", () => {
    expect([...slotAlarmEffects(parent, severityScale(SEEDED_LEVELS))]).toEqual([["half", "outage"]]);
  });

  it("does not say a member's alarm impairs a slot the server calls whole", () => {
    const whole = { ...parent, slots: [{ ...parent.slots![0], impaired: false, short: 0 }] } as FleetHealth;
    expect(alarmRows(whole, SEEDED_LEVELS).find((r) => r.id === "al-kid")!.where).toBe("in Room Half");
  });
});

// A name is unique only within a location, so two systems in one can share it.
describe("two member systems of one name", () => {
  const slotted = uuidFor("sz-av-a");
  const loose = uuidFor("sz-av-b");
  const other = uuidFor("sz-av-c");
  const member = (id: string, slot?: string) => ({ kind: "system", id, name: "av", health: "healthy", outside_slot: !slot, slot, alarms: [] });
  const report = {
    health: "healthy",
    members: [member(slotted, "audio"), member(loose), member(other)],
    slots: [{ name: "audio", label: "Audio", quorum: 1, satisfying: 1, healthy: 1, short: 0, active: true, impaired: false, assigned_to: ["av"] }],
  } as unknown as FleetHealth;
  const decl = [{ name: "audio", quorum: 1, holds: "systems", assigned_to: ["av"], positions: [1], understaffed: 0 }] as unknown as EffectiveSlot[];
  const zoom = () => systemZoomVM(report, decl, view, uuidFor("sz-sys"));

  it("links the slot to the one that fills it", () => {
    expect(zoom().unconditional[0].occupants.map((o) => o.systemId)).toEqual([slotted]);
  });

  it("gives each one with no slot its own row", () => {
    const cards = componentCards(zoom()).cards.filter((c) => c.systemId !== undefined);
    expect(cards.map((c) => [c.systemId, c.noSlot, c.slots.length])).toEqual([[slotted, false, 1], [loose, true, 0], [other, true, 0]]);
  });
});
