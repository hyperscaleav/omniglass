import { revalidated } from "../lib/read";
import { staffingLabel } from "../lib/system_slots";
import { createSignal } from "solid-js";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor, within } from "../testing/render";
import SlotsPanel from "./SlotsPanel";
import { type EffectiveSlot } from "../lib/system_slots";
import { type Component as Comp } from "../lib/components";
import { type System } from "../lib/systems";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { type FleetHealth } from "../lib/health";
import { answerConfirms } from "../lib/confirm.testkit";
import { tipOf } from "../test-tip";
import { reply, serve, type Server, type Table } from "../testing/server";
import { pickInPicker, typeInPicker } from "./ui/Picker.testkit";

// The panel resolves a system's slots: what its standard declares plus what the
// system declares of its own, each with the typed-slot guard (#626) it enforces
// at assignment, its quorum, and who fills it. The fake server answers the reads
// and the assign / unassign writes.
const slots: EffectiveSlot[] = [
  // Inherited and short a component: the standard wants two, one is in place.
  {
    name: "table-mic",
    label: "Table microphone",
    quorum: 2,
    quorum_default: 2,
    accepted_types: ["video-bar"],
    pinned_products: [],
    holds: "components",
    accepted_standards: [],
    accepted_standard_ids: [], accepted_type_ids: [], pinned_product_ids: [],
    position_labels: [],
    route_instances: [],
    from_standard: true,
    assigned_to: ["mic-1"],
    positions: [1],
    assigned: 1,
    understaffed: 1,
  },
  // Inherited and staffed: no marker, nothing wanted.
  {
    name: "main-display",
    label: "Main display",
    quorum: 1,
    quorum_default: 1,
    accepted_types: ["display"],
    pinned_products: [],
    holds: "components",
    accepted_standards: [],
    accepted_standard_ids: [], accepted_type_ids: [], pinned_product_ids: [],
    position_labels: [],
    route_instances: [],
    from_standard: true,
    assigned_to: ["disp-1"],
    positions: [1],
    assigned: 1,
    understaffed: 0,
  },
  // Declared on this system, not by its standard.
  {
    name: "spare-panel",
    label: "Spare panel",
    quorum: 1,
    quorum_default: 1,
    accepted_types: ["touch-panel"],
    pinned_products: [],
    holds: "components",
    accepted_standards: [],
    accepted_standard_ids: [], accepted_type_ids: [], pinned_product_ids: [],
    position_labels: [],
    route_instances: [],
    from_standard: false,
    assigned_to: [],
    positions: [],
    assigned: 0,
    understaffed: 1,
  },
];

const system: System = { id: uuidFor("s-1"), name: "boardroom", label: "Boardroom", member_count: 3 };
const components: Comp[] = [
  { id: uuidFor("c-1"), name: "mic-1", label: "Ceiling Mic 1", system: "boardroom", system_count: 1 },
  { id: uuidFor("c-2"), name: "panel-1", label: "Touch Panel 1", system: "boardroom", system_count: 1 },
  { id: uuidFor("c-3"), name: "disp-1", label: "Display 1", system: "boardroom", system_count: 1 },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

// The health read's own arithmetic for the same three slots above, the
// occupancy-aware counterpart of the slots read's understaffed: satisfying,
// short, and spare replace assigned/understaffed once health has loaded (#626
// Task 9). table-mic is short one occupant beyond its assignment count would
// suggest, which is the case understaffed alone cannot express.
const health: FleetHealth = {
  owner_kind: "system",
  owner: "boardroom",
  health: "degraded",
  members: [],
      transitions: [],
  systems: [],
  slots: [
    {
      name: "table-mic", label: "Table microphone", quorum: 2, satisfying: 1, healthy: 1, short: 1, spare: 0, impaired: true, active: true,
      assigned_to: ["mic-1"], hidden: 0, down: [], alarms: [],
    },
    {
      name: "main-display", label: "Main display", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0, impaired: false, active: true,
      assigned_to: ["disp-1"], hidden: 0, down: [], alarms: [],
    },
    {
      name: "spare-panel", label: "Spare panel", quorum: 1, satisfying: 0, healthy: 0, short: 1, spare: 0, impaired: true, active: true,
      assigned_to: [], hidden: 0, down: [], alarms: [],
    },
  ],
};

// A read that never answers: the health read "has not loaded yet".
const never = () => new Promise<never>(() => {});

async function mount(opts: { rows?: EffectiveSlot[]; canUpdate?: boolean; health?: FleetHealth | null; routes?: Table; parts?: Comp[] } = {}) {
  const server = serve({
    "/auth/me": owner,
    "/systems/{name}/slots": { system: "boardroom", slots: opts.rows ?? slots },
    "/components": { components: opts.parts ?? components },
    "/systems": { systems: [system] },
    // The declare and edit forms offer these catalogs for the typed-slot guard.
    "/component-types": { component_types: [] },
    "/products": { products: [] },
    "/standards": { standards: [] },
    "/systems/{name}/relationships": { system: "boardroom", relationships: [] },
    "/systems/{name}/health": opts.health === null ? never : (opts.health ?? health),
    "PUT /systems/{name}/slots/{slot}/assignments/{component}": () => reply(null, 204),
    "DELETE /systems/{name}/slots/{slot}/assignments/{component}": () => reply(null, 204),
    "DELETE /systems/{name}/slots/{slot}": () => reply(null, 204),
    "POST /systems/{name}/slots/{slot}:swapPositions": () => reply(null, 204),
    ...opts.routes,
  });
  const result = render(() => <SlotsPanel system="boardroom" canUpdate={opts.canUpdate ?? true} />);
  await server.settle();
  return { ...result, server };
}

// How many times the panel has read the system's slots or its health.
const readsOf = (server: Server, what: "slots" | "health") => server.callsTo("GET", `/systems/boardroom/${what}`).length;

// A slot's row is the block its label sits in.
const slotRow = (label: HTMLElement) => label.closest("div.flex-col") as HTMLElement;

describe("SlotsPanel", () => {
  afterEach(() => vi.restoreAllMocks());

  it("shows a slot's typed-slot guard, its staffing, and who fills it", async () => {
    const { getByText } = await mount();
    const row = slotRow(getByText("Table microphone"));
    expect(within(row).getByText("table-mic")).toBeTruthy(); // the address, beside the label
    expect(within(row).getByText("video-bar")).toBeTruthy();
    // The health read's arithmetic (1 of 2 working), not the slots read's
    // assignment count: see the divergence test below for why they can differ.
    expect(within(row).getByText("1 of 2 working")).toBeTruthy();
    expect(within(row).getByText("mic-1")).toBeTruthy();
  });

  it("marks a short slot from the health read, and leaves a satisfied one unmarked", async () => {
    const { getByText } = await mount();
    expect(within(slotRow(getByText("Table microphone"))).getByText("short 1")).toBeTruthy();
    const staffed = slotRow(getByText("Main display"));
    expect(within(staffed).queryByText(/short/)).toBeNull();
    expect(within(staffed).getByText("1 of 1 working")).toBeTruthy();
  });

  // The shipped rules decide what a short slot does to its system (#3645), so the
  // panel says how many are short and never that the system is degraded by it.
  it("makes no health claim of its own for a short slot", async () => {
    const { getByText } = await mount();
    expect(slotRow(getByText("Table microphone")).querySelector(".badge.badge-warning:not(:empty)")?.textContent).toBe("short 1");
    expect(slotRow(getByText("Table microphone")).querySelectorAll(".badge-warning, .badge-error")).toHaveLength(1);
  });

  it("names an occupant the reader may not open instead of calling the slot empty", async () => {
    const hiddenOne: FleetHealth = { ...health, slots: health.slots!.map((r) => (r.name === "spare-panel" ? { ...r, hidden: 1, satisfying: 1, healthy: 1, short: 0 } : r)) };
    const rows = slots.map((r) => (r.name === "spare-panel" ? { ...r, assigned_to: [], unopened_occupants: [{ name: "disp-9", label: "Lobby Display" }] } : r));
    const { getByText } = await mount({ health: hiddenOne, rows });
    const row = slotRow(getByText("Spare panel"));
    const named = within(row).getByText("Lobby Display");
    expect(named.closest("a")).toBeNull();
    expect(within(row).queryByText("none yet")).toBeNull();
  });

  it("falls back to the slots read's assignment arithmetic while health has not loaded yet", async () => {
    const { getByText } = await mount({ health: null });
    // No health seeded: the lens must not render undefined, so it falls back
    // to the health-blind figures the slots read already carries.
    expect(within(slotRow(getByText("Table microphone"))).getByText("understaffed")).toBeTruthy();
    expect(within(slotRow(getByText("Table microphone"))).getByText("Quorum 2, 1 assigned")).toBeTruthy();
    const staffed = slotRow(getByText("Main display"));
    expect(within(staffed).queryByText("understaffed")).toBeNull();
    expect(within(staffed).getByText("Quorum 1, 1 assigned")).toBeTruthy();
  });

  it("reads short from health, not assignment count: a down occupant still counts as assigned", async () => {
    // main-display's sole assignee carries a high alarm: the slots read
    // would still call it fully staffed (understaffed 0), but health's
    // satisfying/short is occupancy-aware and must win on screen.
    const degradedMainDisplay: FleetHealth = {
      ...health,
      slots: health.slots!.map((r) =>
        r.name === "main-display"
          ? { ...r, satisfying: 0, healthy: 0, short: 1, impaired: true, down: ["disp-1"], alarms: [{ id: "a-1", severity: "high", message: "HDMI failed", component: "disp-1", component_id: uuidFor("disp-1"), raised_at: new Date().toISOString(), acknowledged: false }] }
          : r,
      ),
    };
    const { getByText } = await mount({ health: degradedMainDisplay });
    const row = slotRow(getByText("Main display"));
    expect(within(row).getByText("short 1")).toBeTruthy();
    expect(within(row).getByText("0 of 1 working")).toBeTruthy();
    // The occupant is marked down, not silently dropped from "filled by".
    const downBadge = within(row).getByText(/disp-1/, { selector: "[tabindex]" });
    expect(await tipOf(downBadge)).toBe("An open alarm has put this component in outage");
    expect(downBadge.textContent).toContain("disp-1");
    expect(downBadge.textContent).toContain("outage");
  });

  // #626 choices: a slot belonging to a choice's losing alternate can read
  // impaired on its own terms, but its own figures never counted toward the
  // health. Rendering short/spare for it anyway is the exact
  // contradiction commit 5472723 fixed on HealthPanel; task 9 review, finding
  // C5, caught it reintroduced here.
  it("does not render short/spare for a slot whose alternate lost its choice", async () => {
    const withInactiveChoice: FleetHealth = {
      ...health,
      slots: health.slots!.map((r) =>
        r.name === "table-mic"
          ? { ...r, active: false, choice: "conferencing", alternate: "component-built" }
          : r,
      ),
    };
    const { getByText } = await mount({ health: withInactiveChoice });
    const row = slotRow(getByText("Table microphone"));
    expect(within(row).queryByText("short 1")).toBeNull();
    expect(within(row).getByText("not counted")).toBeTruthy();
    // Only table-mic is inactive; main-display's own active figures still render.
    const mainDisplayRow = slotRow(getByText("Main display"));
    expect(within(mainDisplayRow).queryByText("not counted")).toBeNull();
    expect(within(mainDisplayRow).getByText("1 of 1 working")).toBeTruthy();
  });

  // Whether an alarm took a component down is a fact about the COMPONENT,
  // not about whether this slot's choice currently answers it: suppressing
  // short/spare for an inactive slot (the fix above) must not also
  // suppress the down marker on its occupant chips, or the operator loses
  // the one signal that would tell them the unbuilt alternate has a real
  // fault, not just an unstaffed slot (task 9 re-review, over-correction of C5).
  it("still marks a down occupant on a slot whose alternate lost its choice", async () => {
    const inactiveWithDownOccupant: FleetHealth = {
      ...health,
      slots: health.slots!.map((r) =>
        r.name === "table-mic"
          ? { ...r, active: false, choice: "conferencing", alternate: "component-built", down: ["mic-1"], alarms: [{ id: "a-2", severity: "high", message: "mic failed", component: "mic-1", component_id: uuidFor("mic-1"), raised_at: new Date().toISOString(), acknowledged: false }] }
          : r,
      ),
    };
    const { getByText } = await mount({ health: inactiveWithDownOccupant });
    const row = slotRow(getByText("Table microphone"));
    // Still not counted, no short badge (the C5 fix stands).
    expect(within(row).queryByText("short 1")).toBeNull();
    expect(within(row).getByText("not counted")).toBeTruthy();
    // But the occupant is still marked down.
    const downBadge = within(row).getByText(/mic-1/, { selector: "[tabindex]" });
    expect(await tipOf(downBadge)).toBe("An open alarm has put this component in outage");
    expect(downBadge.textContent).toContain("mic-1");
    expect(downBadge.textContent).toContain("outage");
  });

  it("groups a slot declared on the system apart from the ones its standard declares", async () => {
    const { getByRole, getByText } = await mount();
    const adhoc = getByRole("group", { name: /ad hoc/i });
    expect(within(adhoc).getByText("Spare panel")).toBeTruthy();
    expect(within(adhoc).queryByText("Table microphone")).toBeNull(); // inherited rows stay above
    expect(getByText("declared on this system, not by its standard")).toBeTruthy();
  });

  // A one-off system conforms to no standard, so it inherits no slots: the
  // slots it needs are the ones an operator declares on it, and the empty copy
  // promises exactly that, so edit mode has to carry the control.
  describe("declaring a slot on the system", () => {
    const lectern: EffectiveSlot = {
      name: "lectern-mic", label: "Lectern mic", quorum: 1, quorum_default: 1,
      accepted_types: [], pinned_products: [], holds: "components", accepted_standards: [], position_labels: [], route_instances: [], from_standard: false,
      accepted_type_ids: [], pinned_product_ids: [], accepted_standard_ids: [],
      assigned_to: [], positions: [], assigned: 0, understaffed: 1,
    };

    it("offers an add row from the empty state, and the declared slot renders under Ad hoc", async () => {
      let declared = false;
      const { getByText, getByLabelText, getByRole, queryByRole, server } = await mount({
        routes: {
          "/systems/{name}/slots": () => ({ system: "boardroom", slots: declared ? [lectern] : [] }),
          "PATCH /systems/{name}/slots/{slot}": () => {
            declared = true;
            return { ...lectern };
          },
        },
      });
      expect(getByText(/No slots yet/)).toBeTruthy();
      expect(queryByRole("group", { name: /ad hoc/i })).toBeTruthy(); // the add row's home
      fireEvent.input(getByLabelText("Slot name"), { target: { value: "lectern-mic" } });
      fireEvent.input(getByLabelText("Name for the new slot"), { target: { value: "Lectern mic" } });
      fireEvent.click(getByLabelText("Declare slot"));

      await waitFor(() => expect(server.callsTo("PATCH", "/systems/boardroom/slots/lectern-mic")).toHaveLength(1));
      const body = server.callsTo("PATCH", "/systems/boardroom/slots/lectern-mic")[0].body as { label: string; quorum: number };
      expect(body.label).toBe("Lectern mic");
      expect(body.quorum).toBe(1);
      const adhoc = getByRole("group", { name: /ad hoc/i });
      await waitFor(() => expect(within(adhoc).getByText("Lectern mic")).toBeTruthy());
    });

    it("offers the add row beside inherited slots too, under Ad hoc", async () => {
      const { getByRole } = await mount({ rows: slots.filter((r) => r.from_standard) });
      expect(within(getByRole("group", { name: /ad hoc/i })).getByLabelText("Slot name")).toBeTruthy();
    });

    it("edits an ad hoc slot in place with a PATCH", async () => {
      const { getByLabelText, server } = await mount({ routes: { "PATCH /systems/{name}/slots/{slot}": { name: "spare-panel" } } });
      fireEvent.click(getByLabelText("Edit spare-panel"));
      fireEvent.input(getByLabelText("Quorum for spare-panel"), { target: { value: "3" } });
      fireEvent.click(getByLabelText("Save spare-panel"));

      const patches = () => server.callsTo("PATCH", "/systems/boardroom/slots/spare-panel");
      await waitFor(() => expect(patches()).toHaveLength(1));
      expect((patches()[0].body as { quorum: number }).quorum).toBe(3);
    });

    it("keeps the declared quorum when only the label of an overridden slot is edited", async () => {
      // Declared 2 and degraded; overridden on this system to 1 and none.
      const own: EffectiveSlot = { ...slots[2], quorum: 1, quorum_default: 2, quorum_overridden: true };
      const { getByLabelText, server } = await mount({ rows: [own], routes: { "PATCH /systems/{name}/slots/{slot}": { name: "spare-panel" } } });
      fireEvent.click(getByLabelText("Edit spare-panel"));
      fireEvent.input(getByLabelText("Name for spare-panel"), { target: { value: "Back panel" } });
      fireEvent.click(getByLabelText("Save spare-panel"));
      const patches = () => server.callsTo("PATCH", "/systems/boardroom/slots/spare-panel");
      await waitFor(() => expect(patches()).toHaveLength(1));
      // The quorum is not sent, so neither the override in force nor the declared
      // value is written back (#4208).
      expect(patches()[0].body).toEqual({ update_mask: ["label"], allow_missing: false, label: "Back panel" });
    });

    it("sends the old name put back when the re-read after a save fails", async () => {
      let reads = 0;
      const { getByLabelText, queryByLabelText, server } = await mount({
        routes: {
          "/systems/{name}/slots": () => (++reads === 1 ? { system: "boardroom", slots } : reply({ status: 500, detail: "down" }, 500)),
          "PATCH /systems/{name}/slots/{slot}": { ...slots[2], label: "Back panel" },
        },
      });
      const save = (v: string) => {
        fireEvent.input(getByLabelText("Name for spare-panel"), { target: { value: v } });
        fireEvent.click(getByLabelText("Save spare-panel"));
      };
      fireEvent.click(getByLabelText("Edit spare-panel"));
      save("Back panel");
      await waitFor(() => expect(queryByLabelText("Save spare-panel")).toBeNull());
      fireEvent.click(getByLabelText("Edit spare-panel"));
      expect((getByLabelText("Name for spare-panel") as HTMLInputElement).value).toBe("Back panel");
      save("Spare panel");
      const patches = () => server.callsTo("PATCH", "/systems/boardroom/slots/spare-panel");
      await waitFor(() => expect(patches()).toHaveLength(2));
      expect(patches()[1].body).toEqual({ update_mask: ["label"], allow_missing: false, label: "Spare panel" });
    });

    // The save answers with the declaration, and the row is the slot as it
    // resolves here: what an override set must stay (#4208).
    it("keeps a system's override, and drops a cleared capacity, when the re-read after a save fails", async () => {
      let reads = 0;
      const own: EffectiveSlot = { ...slots[2], capacity: 4, expected_input: "hdmi2", expected_input_default: "hdmi1", expected_input_overridden: true };
      const { getByLabelText, queryByLabelText, queryByText } = await mount({
        routes: {
          "/systems/{name}/slots": () => (++reads === 1 ? { system: "boardroom", slots: [own] } : reply({ status: 500, detail: "down" }, 500)),
          // As the server answers: a cleared capacity is left out.
          "PATCH /systems/{name}/slots/{slot}": { name: "spare-panel", label: "Spare panel", quorum: 1, expected_input: "hdmi1", position_labels: [], accepted_types: [], pinned_products: [], holds: "components", accepted_standards: [] },
        },
      });
      expect(queryByText("hdmi2")).toBeTruthy();
      fireEvent.click(getByLabelText("Edit spare-panel"));
      fireEvent.input(getByLabelText("Capacity for spare-panel"), { target: { value: "" } });
      fireEvent.click(getByLabelText("Save spare-panel"));
      await waitFor(() => expect(queryByLabelText("Save spare-panel")).toBeNull());
      expect(queryByText("hdmi2")).toBeTruthy();
      fireEvent.click(getByLabelText("Edit spare-panel"));
      expect((getByLabelText("Capacity for spare-panel") as HTMLInputElement).value).toBe("");
    });

    // An override can be the same number as the declaration. The flag says it is
    // there, not the two values differing.
    it("keeps a quorum override equal to the declared value when the re-read after a save fails", async () => {
      let reads = 0;
      const own: EffectiveSlot = { ...slots[2], quorum: 2, quorum_default: 2, quorum_overridden: true };
      const { getByLabelText, queryByLabelText, getByText } = await mount({
        rows: [own],
        health: { ...health, slots: [] } as FleetHealth,
        routes: {
          "/systems/{name}/slots": () => (++reads === 1 ? { system: "boardroom", slots: [own] } : reply({ status: 500, detail: "down" }, 500)),
          "PATCH /systems/{name}/slots/{slot}": { ...own, quorum: 3 },
        },
      });
      expect(getByText(staffingLabel({ quorum: 2, assigned: own.assigned }))).toBeTruthy();
      fireEvent.click(getByLabelText("Edit spare-panel"));
      fireEvent.input(getByLabelText("Quorum for spare-panel"), { target: { value: "3" } });
      fireEvent.click(getByLabelText("Save spare-panel"));
      await waitFor(() => expect(queryByLabelText("Save spare-panel")).toBeNull());
      expect(getByText(staffingLabel({ quorum: 2, assigned: own.assigned }))).toBeTruthy();
    });

    // With the slot gone there may be no pencil left to clear the reason with.
    it("drops the not-found reason when edit mode ends", async () => {
      let reads = 0;
      const [can, setCan] = createSignal(true);
      const server = serve({
        "/auth/me": owner,
        "/systems/{name}/slots": () => ({ system: "boardroom", slots: ++reads === 1 ? [slots[2]] : [] }),
        "PATCH /systems/{name}/slots/{slot}": () => reply({ status: 404, detail: "slot not found" }, 404),
        "/components": { components },
        "/systems": { systems: [system] },
        "/component-types": { component_types: [] },
        "/products": { products: [] },
        "/standards": { standards: [] },
        "/systems/{name}/relationships": { system: "boardroom", relationships: [] },
        "/systems/{name}/health": health,
      });
      const r = render(() => <SlotsPanel system="boardroom" canUpdate={can()} />);
      await server.settle();
      fireEvent.click(r.getByLabelText("Edit spare-panel"));
      fireEvent.input(r.getByLabelText("Name for spare-panel"), { target: { value: "Back" } });
      fireEvent.click(r.getByLabelText("Save spare-panel"));
      await waitFor(() => expect(r.queryByText("spare-panel: slot not found. What you typed was not saved.")).toBeTruthy());
      setCan(false);
      await waitFor(() => expect(r.queryByText("spare-panel: slot not found. What you typed was not saved.")).toBeNull());
    });

    // Two slots of the system's own: withdrawing the second reads the list again.
    async function goneSetUp() {
      answerConfirms(true);
      const other: EffectiveSlot = { ...slots[2], name: "cam", label: "Camera" };
      let now = [slots[2], other];
      const r = await mount({
        routes: {
          "/systems/{name}/slots": () => ({ system: "boardroom", slots: now }),
          "PATCH /systems/{name}/slots/{slot}": () => reply({ status: 404, detail: "slot not found" }, 404),
        },
      });
      const type = (v: string) => fireEvent.input(r.getByLabelText("Name for spare-panel"), { target: { value: v } });
      const readAgain = async (names: string[]) => {
        now = [slots[2], other].filter((s) => names.includes(s.name));
        fireEvent.click(r.getByLabelText("Withdraw cam"));
        await r.server.settle();
      };
      const set = (names: string[]) => (now = [slots[2], other].filter((s) => names.includes(s.name)));
      return { ...r, type, readAgain, set };
    }

    it("stays closed when a slot that was not found is declared again, naming it once", async () => {
      const r = await goneSetUp();
      fireEvent.click(r.getByLabelText("Edit spare-panel"));
      r.type("Mine");
      r.set(["cam"]);
      fireEvent.click(r.getByLabelText("Save spare-panel"));
      await waitFor(() => expect(r.queryByText("spare-panel")).toBeNull());
      expect(r.getAllByText("spare-panel: slot not found. What you typed was not saved.")).toHaveLength(1);
      await r.readAgain(["spare-panel", "cam"]);
      await waitFor(() => expect(r.getByLabelText("Edit spare-panel")).toBeTruthy());
      expect(r.queryByLabelText("Save spare-panel")).toBeNull();
      expect(r.queryByRole("alert")).toBeNull();
    });

    it("closes the form, and says so, when a read shows the open slot is gone", async () => {
      const r = await goneSetUp();
      fireEvent.click(r.getByLabelText("Edit spare-panel"));
      r.type("Mine");
      await r.readAgain(["cam"]);
      await waitFor(() => expect(r.queryByText("spare-panel: this slot was removed. What you typed was not saved.")).toBeTruthy());
      await r.readAgain(["spare-panel", "cam"]);
      await waitFor(() => expect(r.getByLabelText("Edit spare-panel")).toBeTruthy());
      expect(r.queryByLabelText("Save spare-panel")).toBeNull();
    });

    it("says nothing when the person withdraws the slot they are editing", async () => {
      answerConfirms(true);
      let now = [slots[2]];
      const r = await mount({
        routes: {
          "/systems/{name}/slots": () => ({ system: "boardroom", slots: now }),
          "DELETE /systems/{name}/slots/{slot}": () => ((now = []), reply(null, 204)),
        },
      });
      fireEvent.click(r.getByLabelText("Edit spare-panel"));
      fireEvent.input(r.getByLabelText("Name for spare-panel"), { target: { value: "Mine" } });
      fireEvent.click(r.getByLabelText("Withdraw spare-panel"));
      await waitFor(() => expect(r.queryByLabelText("Withdraw spare-panel")).toBeNull());
      await r.server.settle();
      expect(r.queryByRole("alert")).toBeNull();
    });

    it("withdraws an ad hoc slot after confirmation with a DELETE", async () => {
      answerConfirms(true);
      const { getByLabelText, server } = await mount();
      fireEvent.click(getByLabelText("Withdraw spare-panel"));

      await waitFor(() => expect(server.callsTo("DELETE", "/systems/boardroom/slots/spare-panel")).toHaveLength(1));
    });

    it("offers an inherited slot neither edit nor withdraw", async () => {
      const { queryByLabelText } = await mount();
      expect(queryByLabelText("Edit table-mic")).toBeNull();
      expect(queryByLabelText("Withdraw table-mic")).toBeNull();
      expect(queryByLabelText("Edit spare-panel")).toBeTruthy(); // the ad hoc one does
    });

    it("shows a shadowing refusal inline on the add row and stays in edit", async () => {
      const { getByLabelText, getByRole } = await mount({
        routes: {
          "PATCH /systems/{name}/slots/{slot}": () => reply({ title: "Conflict", status: 409, detail: 'slot "table-mic" is already declared by this system\'s standard' }, 409),
        },
      });
      const adhoc = getByRole("group", { name: /ad hoc/i });
      fireEvent.input(getByLabelText("Slot name"), { target: { value: "table-mic" } });
      fireEvent.click(getByLabelText("Declare slot"));

      const alert = await waitFor(() => within(adhoc).getByRole("alert"));
      expect(alert.textContent).toBe('slot "table-mic" is already declared by this system\'s standard');
      expect((getByLabelText("Slot name") as HTMLInputElement).value).toBe("table-mic"); // still editable
    });

    it("renders no declare, edit, or withdraw control outside edit", async () => {
      const { queryByLabelText, queryByRole } = await mount({ canUpdate: false });
      expect(queryByLabelText("Slot name")).toBeNull();
      expect(queryByLabelText("Edit spare-panel")).toBeNull();
      expect(queryByLabelText("Withdraw spare-panel")).toBeNull();
      expect(queryByRole("group", { name: /ad hoc/i })).toBeTruthy(); // the slot itself still reads
    });

    it("shows no add row, and no empty Ad hoc group, to a reader on a slotless system", async () => {
      const { queryByLabelText, queryByRole } = await mount({ rows: [], canUpdate: false });
      expect(queryByLabelText("Slot name")).toBeNull();
      expect(queryByRole("group", { name: /ad hoc/i })).toBeNull();
    });
  });

  it("says a slot nobody fills is unfilled rather than showing an empty list", async () => {
    const { getByText } = await mount();
    expect(within(slotRow(getByText("Spare panel"))).getByText("none yet")).toBeTruthy();
  });

  it("assigns the picked component to the slot", async () => {
    const { getByText, getByLabelText, server } = await mount();
    // The component already filling table-mic itself is not offered again;
    // disp-1 (main-display's occupant) still appears, just disabled (see the
    // dedicated test below).
    const picker = getByLabelText("Component to fill table-mic");
    expect(await typeInPicker(picker, "")).toEqual([
      expect.stringContaining("Touch Panel 1"),
      expect.stringContaining("Display 1"),
    ]);

    // The write carries the component's uuid, not its name (#627 review:
    // staffing a slot resolves the component fleet-wide via scopedByName,
    // ADR-0062, so a duplicate-named component 404s on a bare name).
    await pickInPicker(picker, "Touch Panel 1");
    fireEvent.click(getByLabelText("Assign to table-mic"));

    await waitFor(() => expect(server.callsTo("PUT", `/systems/boardroom/slots/table-mic/assignments/${uuidFor("c-2")}`)).toHaveLength(1));
    expect(getByText("Table microphone")).toBeTruthy(); // the panel stays put
  });

  // A fleet has many components with the same label (#3905): the list says each
  // one's name and location on a second line, and typing narrows it by either.
  const lookalikes: Comp[] = [
    { id: uuidFor("b-1"), name: "bar-101", label: "Conferencing Bar", location: "room-101", location_label: "Room 101", system_count: 0 },
    { id: uuidFor("b-2"), name: "bar-202", label: "Conferencing Bar", location: "room-202", location_label: "Room 202", system_count: 0 },
    { id: uuidFor("b-3"), name: "bar-spare", label: "Conferencing Bar", system_count: 0 },
  ];

  it("tells components with the same label apart by their name and location (#3905)", async () => {
    const { getByLabelText } = await mount({ parts: lookalikes });
    const offered = await typeInPicker(getByLabelText("Component to fill table-mic"), "");
    expect(offered).toEqual([
      "Conferencing Barbar-101 · Room 101",
      "Conferencing Barbar-202 · Room 202",
      "Conferencing Barbar-spare · no location",
    ]);
  });

  it("narrows the list as you type a location or a name, and assigns the one picked (#3905)", async () => {
    const { getByLabelText, server } = await mount({ parts: lookalikes });
    const picker = getByLabelText("Component to fill table-mic");
    expect(await typeInPicker(picker, "bar-spare")).toEqual(["Conferencing Barbar-spare · no location"]);
    expect(await typeInPicker(picker, "room 202")).toEqual(["Conferencing Barbar-202 · Room 202"]);

    fireEvent.click(within(document.body).getByRole("option"));
    fireEvent.click(getByLabelText("Assign to table-mic"));
    await waitFor(() => expect(server.callsTo("PUT", `/systems/boardroom/slots/table-mic/assignments/${uuidFor("b-2")}`)).toHaveLength(1));
    // The field empties for the next pick.
    await waitFor(() => expect((picker as HTMLInputElement).value).toBe(""));
  });

  // short/spare, this panel's primary readout since task 9, come from
  // the health read, not the slots read. Invalidating only the slots key
  // after a write left those badges frozen at their pre-write values (task 9
  // review, finding C6): a slot reading "short 1" that just got its
  // component assigned kept showing "short 1" with two occupant chips below
  // it, since nothing ever told the health query it was stale.
  it("reads the health again too, not just the slots, on a successful write", async () => {
    const { server, getByLabelText } = await mount();
    expect(readsOf(server, "slots")).toBe(1);
    expect(readsOf(server, "health")).toBe(1);

    await pickInPicker(getByLabelText("Component to fill table-mic"), "Touch Panel 1");
    fireEvent.click(getByLabelText("Assign to table-mic"));

    await waitFor(() => {
      expect(readsOf(server, "slots")).toBe(2);
      expect(readsOf(server, "health")).toBe(2);
    });
  });

  // A reorder issues several independent, individually-committed swaps in
  // sequence (swapPath); a failure partway through still leaves the earlier
  // swaps applied server-side. Invalidating only on success left the console
  // showing the pre-drag order while the server held a partly reordered one
  // (task 9 review, finding C4).
  it("reads both again even when the write fails, so a partial reorder is not hidden", async () => {
    const { server, getByLabelText } = await mount({ routes: { "PUT /systems/{name}/slots/{slot}/assignments/{component}": () => reply({ detail: "refused" }, 422) } });
    expect(readsOf(server, "slots")).toBe(1);
    expect(readsOf(server, "health")).toBe(1);

    await pickInPicker(getByLabelText("Component to fill table-mic"), "Touch Panel 1");
    fireEvent.click(getByLabelText("Assign to table-mic"));

    await waitFor(() => {
      expect(readsOf(server, "slots")).toBe(2);
      expect(readsOf(server, "health")).toBe(2);
    });
  });

  // #626: a component fills at most one slot per system. Once a picker lets
  // an operator pick a component already staffing a DIFFERENT slot here, the
  // server's 422 refusal is one the operator could not have anticipated,
  // which the panel's own stated principle (the refusal teaches) forbids.
  // Excluding it silently would be worse: showing it disabled, with the
  // reason, is what the panel already does for the typed-slot guard.
  it("disables a component already staffing a different slot here, naming which one", async () => {
    const { getByLabelText } = await mount();
    await typeInPicker(getByLabelText("Component to fill table-mic"), "");
    const option = (label: string) => within(document.body).getAllByRole("option").find((o) => o.textContent?.startsWith(label))!;
    expect(option("Display 1").getAttribute("aria-disabled")).toBe("true");
    expect(option("Display 1").textContent).toContain("already fills Main display here");
    // panel-1 fills nothing anywhere in this system, so it stays selectable.
    expect(option("Touch Panel 1").getAttribute("aria-disabled")).not.toBe("true");
  });

  // The list steers to what the slot takes (#4009): what fits comes first, and
  // the rest follow greyed, each saying why, still found by typing.
  const catalogs: Table = {
    "/component-types": { component_types: [
      { id: uuidFor("t-bar"), name: "video-bar", label: "Video bar" },
      { id: uuidFor("t-small-bar"), name: "small-bar", label: "Small bar", parent_id: uuidFor("t-bar") },
      { id: uuidFor("t-booking"), name: "booking-service", label: "Booking service" },
    ] },
    "/products": { products: [
      { id: uuidFor("p-bar"), name: "bar", label: "Kestrel Bar", component_type_id: uuidFor("t-small-bar") },
      { id: uuidFor("p-booking"), name: "booking", label: "Booking", component_type_id: uuidFor("t-booking") },
    ] },
  };
  const amplifier: EffectiveSlot = { ...slots[0], assigned_to: [], positions: [], assigned: 0, accepted_type_ids: [uuidFor("t-bar")] };
  const mixed: Comp[] = [
    { id: uuidFor("m-1"), name: "booking-1", label: "Booking Service", product_id: uuidFor("p-booking"), system_count: 0 },
    { id: uuidFor("m-2"), name: "bar-1", label: "Front Bar", product_id: uuidFor("p-bar"), system_count: 0 },
  ];

  it("lists what the slot takes first, then the rest greyed with what it takes (#4009)", async () => {
    const { getByLabelText } = await mount({ rows: [amplifier], parts: mixed, routes: catalogs });
    const picker = getByLabelText("Component to fill table-mic");
    expect(await typeInPicker(picker, "")).toEqual([
      "Front Barbar-1 · no location",
      "Booking Servicebooking-1 · no location · slot takes only Video bar",
    ]);
    const options = within(document.body).getAllByRole("option");
    expect(options.map((o) => o.getAttribute("aria-disabled") === "true")).toEqual([false, true]);
    // Typing still finds a greyed one, so a person sees why it is not offered.
    expect(await typeInPicker(picker, "booking")).toEqual([expect.stringContaining("slot takes only Video bar")]);
  });

  it("offers everything where the slot takes anything (#4009)", async () => {
    const { getByLabelText } = await mount({ rows: [{ ...amplifier, accepted_types: [], accepted_type_ids: [] }], parts: mixed, routes: catalogs });
    await typeInPicker(getByLabelText("Component to fill table-mic"), "");
    expect(within(document.body).getAllByRole("option").map((o) => o.getAttribute("aria-disabled") === "true")).toEqual([false, false]);
  });

  // A service fills a slot only through its link to the system (#3756). The
  // links are the ones the console already reads for the system's relationships.
  const kinds: Table = {
    "/component-types": catalogs["/component-types"],
    "/products": { products: [
      { id: uuidFor("p-bar"), name: "bar", label: "Kestrel Bar", kind: "device", component_type_id: uuidFor("t-small-bar") },
      { id: uuidFor("p-booking"), name: "booking", label: "Booking", kind: "service", component_type_id: uuidFor("t-booking") },
    ] },
  };
  const anyType: EffectiveSlot = { ...amplifier, accepted_types: [], accepted_type_ids: [] };
  const services: Comp[] = [
    { id: uuidFor("m-3"), name: "ucc-b", label: "UCC Platform B", product_id: uuidFor("p-booking"), system_count: 0 },
    { id: uuidFor("m-1"), name: "booking-1", label: "Booking Service", product_id: uuidFor("p-booking"), system_count: 0 },
    mixed[1]!,
  ];
  const link = (upstream: Comp, over: object = {}) => ({
    id: uuidFor(`link-${upstream.name}`), type: "manages", by: "hand", upstream_kind: "component", upstream: upstream.name, upstream_id: upstream.id,
    downstream_kind: "system", downstream: "boardroom", downstream_id: system.id, ...over,
  });

  it("greys a service with no link to the system, after what fits (#4068)", async () => {
    const { getByLabelText } = await mount({
      rows: [anyType], parts: services,
      routes: { ...kinds, "/systems/{name}/relationships": { system: "boardroom", relationships: [link(services[1]!)] } },
    });
    const picker = getByLabelText("Component to fill table-mic");
    expect(await typeInPicker(picker, "")).toEqual([
      "Booking Servicebooking-1 · no location",
      "Front Barbar-1 · no location",
      "UCC Platform Bucc-b · no location · no link to this system",
    ]);
    expect(within(document.body).getAllByRole("option").map((o) => o.getAttribute("aria-disabled") === "true")).toEqual([false, false, true]);
  });

  it("states the slot's own refusal before the missing link, as the server does (#4068)", async () => {
    const { getByLabelText } = await mount({
      rows: [amplifier], parts: services,
      routes: { ...kinds, "/systems/{name}/relationships": { system: "boardroom", relationships: [] } },
    });
    const shown = await typeInPicker(getByLabelText("Component to fill table-mic"), "");
    expect(shown.filter((o) => o.includes("slot takes only Video bar"))).toHaveLength(2);
    expect(shown.some((o) => o.includes("no link"))).toBe(false);
  });

  it("ignores an ended link and one to another system, and a link of another type (#4068)", async () => {
    const { getByLabelText } = await mount({
      rows: [anyType], parts: [services[1]!],
      routes: { ...kinds, "/systems/{name}/relationships": { system: "boardroom", relationships: [
        link(services[1]!, { ended_at: "2026-12-01T00:00:00Z" }),
        link(services[1]!, { type: "schedules" }),
        link(services[1]!, { downstream_kind: "component" }),
      ] } },
    });
    expect(await typeInPicker(getByLabelText("Component to fill table-mic"), "")).toEqual(["Booking Servicebooking-1 · no location · no link to this system"]);
  });

  it("greys nothing while the links are unread or refused, and the server decides (#4068)", async () => {
    for (const rels of [never, () => reply({ detail: "no" }, 403)]) {
      const { getByLabelText, unmount } = await mount({ rows: [anyType], parts: [services[1]!], routes: { ...kinds, "/systems/{name}/relationships": rels } });
      expect(await typeInPicker(getByLabelText("Component to fill table-mic"), "")).toEqual(["Booking Servicebooking-1 · no location"]);
      unmount();
    }
  });

  // The count beside a slot is the health read's, so it moves when an
  // assignment refreshes that read, without opening the page again.
  it("counts the component once an assignment puts it to work", async () => {
    let assigned = false;
    const { getByText, getByLabelText } = await mount({
      routes: {
        "PUT /systems/{name}/slots/{slot}/assignments/{component}": () => { assigned = true; return reply(null, 204); },
        "/systems/{name}/health": () => assigned
          ? { ...health, slots: health.slots!.map((s) => (s.name === "spare-panel" ? { ...s, satisfying: 1, healthy: 1, short: 0, assigned_to: ["panel-1"] } : s)) }
          : health,
      },
    });
    const row = () => slotRow(getByText("Spare panel"));
    expect(within(row()).getByText("0 of 1 working")).toBeTruthy();
    await pickInPicker(getByLabelText("Component to fill spare-panel"), "Touch Panel 1");
    fireEvent.click(getByLabelText("Assign to spare-panel"));
    await waitFor(() => expect(within(row()).getByText("1 of 1 working")).toBeTruthy());
  });

  // A service fills a slot without sitting in the system (#3756). A reader who
  // can't open it still sees what it is called, with no health and nothing to press.
  it("names a service the reader can't open, and offers nothing on it", async () => {
    const { getByText, queryByLabelText } = await mount({
      rows: [slots[0], slots[1], { ...slots[2], label: "Meeting service", assigned: 1, understaffed: 0, services: [{ component: "ucc", component_label: "UCC Platform" }] }],
      health: { ...health, slots: health.slots!.map((s) => (s.name === "spare-panel" ? { ...s, services: [{ component: "ucc", component_label: "UCC Platform" }] } : s)) },
    });
    const row = slotRow(getByText("Meeting service"));
    expect(within(row).getByText(/UCC Platform/).textContent).toBe("UCC Platform");
    expect(within(row).queryByText("none yet")).toBeNull();
    expect(queryByLabelText("Unassign ucc from spare-panel")).toBeNull();
  });

  it("marks a service that dropped the system, or has not reported it yet", async () => {
    const { getByText } = await mount({
      rows: [slots[0], slots[1], { ...slots[2], label: "Meeting service", assigned: 1, understaffed: 0, assigned_to: ["ucc", "ucc-b"], positions: [1, 2], services: [
        { component: "ucc", component_id: uuidFor("ucc"), presence: "missing" }, { component: "ucc-b", component_label: "Other Platform", component_id: uuidFor("ucc-b"), presence: "never_reported" }] }],
    });
    const row = within(slotRow(getByText("Meeting service")));
    expect(row.getAllByTestId("freshness").map((e) => e.textContent)).toEqual(["missing", "not reported yet"]);
  });

  // The refusal is the lesson: a component may fill a slot only if its product's
  // type falls within an accepted type, and the server's 422 names both parties.
  // The panel must show that message, not a generic failure, or the operator
  // learns nothing about why the assignment did not take.
  it("surfaces the server's refusal, naming both parties", async () => {
    const { getByText, getByLabelText, queryByText } = await mount({
      routes: {
        "PUT /systems/{name}/slots/{slot}/assignments/{component}": () =>
          reply({ title: "Unprocessable Entity", status: 422, detail: "Touch Panel 1 can't fill Table microphone, which takes a Video Bar" }, 422),
      },
    });
    await pickInPicker(getByLabelText("Component to fill table-mic"), "Touch Panel 1");
    fireEvent.click(getByLabelText("Assign to table-mic"));

    // The refusal belongs to the slot that refused, and reads as the server sent it.
    const row = slotRow(getByText("Table microphone"));
    const alert = await waitFor(() => within(row).getByRole("alert"));
    expect(alert.textContent).toBe("Touch Panel 1 can't fill Table microphone, which takes a Video Bar");
    expect(queryByText("The operation failed.")).toBeNull(); // never swallowed into a generic line
    expect(within(slotRow(getByText("Main display"))).queryByRole("alert")).toBeNull();
  });

  it("unassigns a component from the slot", async () => {
    const { getByLabelText, server } = await mount();
    fireEvent.click(getByLabelText("Unassign mic-1 from table-mic"));

    await waitFor(() => expect(server.callsTo("DELETE", "/systems/boardroom/slots/table-mic/assignments/mic-1")).toHaveLength(1));
  });

  // Drag-to-reorder, gated on TestAssignedToIsPositionOrdered (Go, green):
  // reuses moveItem's shape (listmodel.ts) via swapPath, but the wire call is
  // the server's actual primitive, a single pairwise swap.
  it("drag-reorders two occupants via the position-swap route", async () => {
    const twoOccupants: EffectiveSlot[] = [
      { ...slots[0], assigned_to: ["mic-1", "panel-1"], positions: [1, 2] },
      slots[1],
      slots[2],
    ];
    const { getByText, server } = await mount({ rows: twoOccupants });
    const swaps = () => server.callsTo("POST", "/systems/boardroom/slots/table-mic:swapPositions");
    const from = getByText("mic-1").closest("span.badge") as HTMLElement;
    const to = getByText("panel-1").closest("span.badge") as HTMLElement;

    fireEvent.dragStart(from);
    fireEvent.dragOver(to);
    fireEvent.drop(to);

    await waitFor(() => expect(swaps().length).toBe(1));
    expect(swaps()[0].body).toEqual({ position: 1, with: 2 });
  });

  // #626: an unassign leaves a gap rather than compacting, so a slot's real
  // positions are not assumed dense. Task 9 review, finding C3: an
  // index-plus-one assumption would have swapped position 2 here, which
  // nobody holds, either 404ing or silently misordering. mic-1 and panel-1
  // hold real positions 1 and 3 (position 2 vacant).
  it("drags across a position gap, addressing the real positions, not index-plus-one", async () => {
    const gapped: EffectiveSlot[] = [
      { ...slots[0], assigned_to: ["mic-1", "panel-1"], positions: [1, 3] },
      slots[1],
      slots[2],
    ];
    const { getByText, server } = await mount({ rows: gapped });
    const swaps = () => server.callsTo("POST", "/systems/boardroom/slots/table-mic:swapPositions");
    const from = getByText("mic-1").closest("span.badge") as HTMLElement;
    const to = getByText("panel-1").closest("span.badge") as HTMLElement;

    fireEvent.dragStart(from);
    fireEvent.dragOver(to);
    fireEvent.drop(to);

    await waitFor(() => expect(swaps().length).toBe(1));
    expect(swaps()[0].body).toEqual({ position: 1, with: 3 });
  });

  it("does not wire dragging when there is only one occupant to reorder", async () => {
    const { getByText } = await mount(); // default fixture: table-mic has one occupant
    const badge = getByText("mic-1").closest("span.badge") as HTMLElement;
    expect(badge.draggable).toBe(false);
  });

  it("does not wire dragging when the cached slot predates the positions field", async () => {
    // A stale cache entry (or a test fixture that forgot positions) must
    // disable dragging rather than guess, since the length mismatch is
    // exactly the signal that index-plus-one cannot be trusted.
    const stale: EffectiveSlot[] = [{ ...slots[0], assigned_to: ["mic-1", "panel-1"], positions: null }, slots[1], slots[2]];
    const { getByText } = await mount({ rows: stale });
    const badge = getByText("mic-1").closest("span.badge") as HTMLElement;
    expect(badge.draggable).toBe(false);
  });

  it("shows no assign or unassign control when the caller cannot update the system", async () => {
    const { getByText, queryByLabelText } = await mount({ canUpdate: false });
    expect(getByText("Table microphone")).toBeTruthy(); // the read still renders
    expect(queryByLabelText("Component to fill table-mic")).toBeNull();
    expect(queryByLabelText("Unassign mic-1 from table-mic")).toBeNull();
  });

  it("explains what a slot is when the system has none", async () => {
    const { getByText } = await mount({ rows: [] });
    expect(getByText(/a slot this system needs filled/i)).toBeTruthy();
  });
});

// A system may need less, or more, of a slot than its standard says (#3645):
// its quorum and expected input are each set here and withdrawn here,
// one at a time.
describe("a slot's overrides on this system", () => {
  const OVERRIDE = "POST /systems/{name}/slots/{slot}:override";
  // table-mic: the standard wants 2; this system wants 1.
  const overridden: EffectiveSlot = { ...slots[0], quorum: 1, quorum_default: 2, quorum_overridden: true, capacity: 4 };
  const writes = (server: Server) => server.callsTo("POST", "/systems/boardroom/slots/table-mic:override");
  const withOverride = (rows: EffectiveSlot[]) => mount({ rows, routes: { [OVERRIDE]: () => reply(null, 204) } });
  const fact = (field: string, slot = "table-mic") => within(document.querySelector(`[data-slot="${slot}"]`) as HTMLElement).getByTestId(`slot-${field}`);

  it("shows the value in force, marks it overridden, and says what the standard has", async () => {
    const { queryByTestId } = await mount({ rows: [overridden, slots[1]], canUpdate: false });
    expect(fact("quorum").textContent).toContain("1");
    expect(fact("quorum").textContent).toContain("overridden here");
    expect(fact("quorum").textContent).toContain("standard: 2");
    expect(queryByTestId("slot-impact")).toBeNull();
    expect(fact("quorum", "main-display").textContent).not.toContain("overridden");
  });

  it("offers a reader no control", async () => {
    const { queryByLabelText } = await mount({ rows: [overridden], canUpdate: false });
    expect(queryByLabelText("Override Quorum for table-mic")).toBeNull();
    expect(queryByLabelText("Use the standard's Quorum for table-mic")).toBeNull();
  });

  it("sets one value and sends only that one", async () => {
    const { getByLabelText, server } = await withOverride([overridden]);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: "3" } });
    fireEvent.click(getByLabelText("Save Quorum for table-mic"));
    await waitFor(() => expect(writes(server)).toHaveLength(1));
    expect(writes(server)[0].body).toEqual({ quorum: 3 });
    // The health follows an override, so both reads run again.
    await waitFor(() => expect(readsOf(server, "health")).toBe(2));
    expect(readsOf(server, "slots")).toBe(2);
  });

  it("withdraws one value on its own, and offers it only where this system overrides it", async () => {
    const { getByLabelText, queryByLabelText, server } = await withOverride([overridden]);
    expect(queryByLabelText("Use the standard's Expected input for table-mic")).toBeNull();
    fireEvent.click(getByLabelText("Use the standard's Quorum for table-mic"));
    await waitFor(() => expect(writes(server)).toHaveLength(1));
    expect(writes(server)[0].body).toEqual({ withdraw: ["quorum"] });
  });

  it("sets an expected input the standard does not name", async () => {
    const { getByLabelText, server } = await withOverride([overridden]);
    fireEvent.click(getByLabelText("Override Expected input for table-mic"));
    fireEvent.input(getByLabelText("Expected input for table-mic"), { target: { value: " hdmi3 " } });
    fireEvent.click(getByLabelText("Save Expected input for table-mic"));
    await waitFor(() => expect(writes(server)).toHaveLength(1));
    expect(writes(server)[0].body).toEqual({ expected_input: "hdmi3" });
  });

  // Quorum 0 makes the slot optional here (#3697), so it is allowed; a quorum
  // is a whole number from 0 up to the slot's capacity.
  it("sets a quorum of 0, shows the slot as Optional, and keeps the expected input override alone", async () => {
    const both: EffectiveSlot = { ...overridden, expected_input: "hdmi3", expected_input_default: "hdmi1", expected_input_overridden: true };
    const { getByLabelText, server } = await withOverride([both]);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: "0" } });
    fireEvent.click(getByLabelText("Save Quorum for table-mic"));
    await waitFor(() => expect(writes(server)).toHaveLength(1));
    expect(writes(server)[0].body).toEqual({ quorum: 0 });
  });

  it("reads a quorum of 0 as Optional, with the standard's value beside it", async () => {
    const optional: EffectiveSlot = { ...overridden, quorum: 0 };
    await mount({ rows: [optional], canUpdate: false });
    expect(fact("quorum").textContent).toContain("Optional");
    expect(fact("quorum").textContent).toContain("standard: 2");
    expect(fact("quorum").textContent).not.toContain("0");
  });

  it("withdraws the expected input alone and leaves the quorum override", async () => {
    const both: EffectiveSlot = { ...overridden, expected_input: "hdmi3", expected_input_default: "hdmi1", expected_input_overridden: true };
    const { getByLabelText, server } = await withOverride([both]);
    fireEvent.click(getByLabelText("Use the standard's Expected input for table-mic"));
    await waitFor(() => expect(writes(server)).toHaveLength(1));
    expect(writes(server)[0].body).toEqual({ withdraw: ["expected_input"] });
  });

  it.each([["5"], ["-1"], ["1.5"], [""]])("refuses a quorum of %j before it writes: 0 to the slot's capacity", async (typed) => {
    const { getByLabelText, getByRole, server } = await withOverride([overridden]);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: typed } });
    fireEvent.click(getByLabelText("Save Quorum for table-mic"));
    expect(getByRole("alert").textContent).toBe("Quorum is a whole number from 0 to 4. Use 0 to make the slot optional.");
    expect(writes(server)).toHaveLength(0);
  });

  it("shows the server's refusal and keeps what was typed", async () => {
    const { getByLabelText, findByRole } = await mount({
      rows: [overridden],
      routes: { [OVERRIDE]: () => reply({ status: 422, detail: "a quorum of 4 is above the slot's capacity of 3" }, 422) },
    });
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: "4" } });
    fireEvent.click(getByLabelText("Save Quorum for table-mic"));
    expect((await findByRole("alert")).textContent).toBe("a quorum of 4 is above the slot's capacity of 3");
    expect((getByLabelText("Quorum for table-mic") as HTMLInputElement).value).toBe("4");
  });

  // The field opens holding the old value. Typing replaces it: a 0 typed beside
  // the old 1 would ask for ten.
  it("selects the old value on open, so typing replaces it", async () => {
    const select = vi.spyOn(HTMLInputElement.prototype, "select");
    const { getByLabelText } = await withOverride([overridden]);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    const field = getByLabelText("Quorum for table-mic");
    await waitFor(() => expect(select.mock.contexts).toContain(field));
    select.mockRestore();
  });

  // Keyboard focus follows the form: into the control when it opens, back to
  // the pencil that opened it when it closes, never to the page body.
  it.each([["Quorum"], ["Expected input"]])("puts focus in the %s control on open, and back on its pencil on Cancel and on Escape", async (title) => {
    const { getByLabelText, queryByLabelText, server } = await withOverride([overridden]);
    const pencil = () => getByLabelText(`Override ${title} for table-mic`);
    fireEvent.click(pencil());
    await waitFor(() => expect(document.activeElement).toBe(getByLabelText(`${title} for table-mic`)));
    fireEvent.click(getByLabelText(`Cancel ${title} for table-mic`));
    await waitFor(() => expect(document.activeElement).toBe(pencil()));
    fireEvent.click(pencil());
    await waitFor(() => expect(document.activeElement).toBe(getByLabelText(`${title} for table-mic`)));
    // Escape is the form's: the blade it may sit in stays open.
    const outside = vi.fn();
    window.addEventListener("keydown", outside);
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    window.removeEventListener("keydown", outside);
    await waitFor(() => expect(document.activeElement).toBe(pencil()));
    expect(queryByLabelText(`Save ${title} for table-mic`)).toBeNull();
    expect(outside).not.toHaveBeenCalled();
    expect(writes(server)).toHaveLength(0);
  });

  it.each([["Save"], ["Cancel"]])("closes only the form on Escape from its %s button", async (button) => {
    const { getByLabelText, queryByLabelText, server } = await withOverride([overridden]);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    await waitFor(() => expect(document.activeElement).toBe(getByLabelText("Quorum for table-mic")));
    const b = getByLabelText(`${button} Quorum for table-mic`);
    b.focus();
    const outside = vi.fn();
    window.addEventListener("keydown", outside);
    fireEvent.keyDown(b, { key: "Escape" });
    window.removeEventListener("keydown", outside);
    await waitFor(() => expect(document.activeElement).toBe(getByLabelText("Override Quorum for table-mic")));
    expect(queryByLabelText("Save Quorum for table-mic")).toBeNull();
    expect(outside).not.toHaveBeenCalled();
    expect(writes(server)).toHaveLength(0);
  });

  it("puts focus back on the pencil after a save and after a withdraw", async () => {
    const { getByLabelText, server } = await withOverride([overridden]);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    fireEvent.click(getByLabelText("Save Quorum for table-mic"));
    await waitFor(() => expect(writes(server)).toHaveLength(1));
    await waitFor(() => expect(document.activeElement).toBe(getByLabelText("Override Quorum for table-mic")));
    fireEvent.click(getByLabelText("Use the standard's Quorum for table-mic"));
    await waitFor(() => expect(document.activeElement).toBe(getByLabelText("Override Quorum for table-mic")));
  });

  it("leaves the focus where the person moved it while a save was landing", async () => {
    let land!: () => void;
    const landing = new Promise<void>((r) => { land = r; });
    const { getByLabelText, server } = await mount({
      rows: [overridden],
      routes: { [OVERRIDE]: async () => { await landing; return reply(null, 204); } },
    });
    const elsewhere = document.createElement("input");
    document.body.append(elsewhere);
    fireEvent.click(getByLabelText("Override Quorum for table-mic"));
    fireEvent.click(getByLabelText("Save Quorum for table-mic"));
    await waitFor(() => expect(server.callsTo("POST", "/systems/boardroom/slots/table-mic:override")).toHaveLength(1));
    elsewhere.focus();
    land();
    await waitFor(() => expect(getByLabelText("Override Quorum for table-mic")).toBeTruthy());
    await new Promise((r) => setTimeout(r, 50));
    expect(document.activeElement).toBe(elsewhere);
    elsewhere.remove();
  });

  it("withdraws an override on a slot declared on this system, and calls the other value declared", async () => {
    const own: EffectiveSlot = { ...slots[2], quorum: 1, quorum_default: 2, quorum_overridden: true };
    const { getByLabelText, server } = await withOverride([own]);
    expect(fact("quorum", "spare-panel").textContent).toContain("declared: 2");
    expect(fact("quorum", "spare-panel").textContent).not.toContain("standard");
    fireEvent.click(getByLabelText("Use the declared Quorum for spare-panel"));
    await waitFor(() => expect(server.callsTo("POST", "/systems/boardroom/slots/spare-panel:override")).toHaveLength(1));
    expect(server.callsTo("POST", "/systems/boardroom/slots/spare-panel:override")[0].body).toEqual({ withdraw: ["quorum"] });
  });

  it("offers no override on a slot declared on this system: its own declaration is edited instead", async () => {
    const { queryByLabelText } = await mount({ rows: [slots[2]] });
    expect(queryByLabelText("Override Quorum for spare-panel")).toBeNull();
  });
});

// A slot may hold child systems instead of components (#3645).
describe("a slot that holds systems", () => {
  const self = uuidFor("s-1");
  const half: EffectiveSlot = {
    ...slots[0], name: "half", label: "Room half", quorum: 2, quorum_default: 2, accepted_types: [], holds: "systems",
    accepted_standards: ["divisible-half"], accepted_standard_ids: [uuidFor("std")], assigned_to: ["half-a"], positions: [1], assigned: 1, understaffed: 1,
  };
  const sys = (n: string, over: Partial<System> = {}): System => ({ id: uuidFor(n), name: n, label: n.toUpperCase(), member_count: 1, parent_id: self, parent: "boardroom", standard: "divisible-half", standard_id: uuidFor("std"), actions: ["update"], ...over });
  const fleet: System[] = [
    system,
    sys("half-a"),
    sys("half-b"),
    sys("half-c", { standard: "huddle", standard_id: uuidFor("huddle") }),
    sys("half-d", { parent_id: uuidFor("s-9"), parent: "elsewhere" }),
  ];
  const ASSIGN = "/systems/{name}/slots/{slot}/system-assignments/{child}";
  const report: FleetHealth = {
    ...health,
    members: [{ kind: "system", id: uuidFor("half-a"), name: "half-a", health: "outage", slot: "half", outside_slot: false, alarms: [] }],
    slots: [{ ...health.slots![0], name: "half", label: "Room half", assigned_to: ["half-a"], down: ["half-a"] }],
  };
  async function mountHalf(opts: { slot?: EffectiveSlot; systems?: System[]; health?: FleetHealth; canUpdate?: boolean; routes?: Table; me?: Me } = {}) {
    const server = serve({
      "/auth/me": opts.me ?? owner,
      "/systems/{name}/slots": { system: "boardroom", slots: [opts.slot ?? half] },
      "/components": { components },
      "/systems": { systems: opts.systems ?? fleet },
      "/component-types": { component_types: [] },
      "/products": { products: [] },
      "/standards": { standards: [{ id: uuidFor("std"), name: "divisible-half", label: "Divisible half", namespace: "local", official: false }] },
      "/systems/{name}/health": opts.health ?? report,
      [`PUT ${ASSIGN}`]: () => reply(null, 204),
      [`DELETE ${ASSIGN}`]: () => reply(null, 204),
      ...opts.routes,
    });
    const result = render(() => <SlotsPanel system={self} canUpdate={opts.canUpdate ?? true} />);
    await server.settle();
    return { ...result, server };
  }

  it("offers any system built to an accepted standard and not in a slot here first, its own children or not (#3636), then the rest greyed with why (#4009)", async () => {
    const { getByLabelText, queryByLabelText } = await mountHalf();
    const picker = getByLabelText("System to fill half") as HTMLSelectElement;
    expect(Array.from(picker.options).map((o) => [o.value, o.disabled])).toEqual([["", false], [uuidFor("half-b"), false], [uuidFor("half-d"), false], [uuidFor("half-c"), true]]);
    expect(picker.options[3].textContent).toBe("HALF-C (slot takes only Divisible half)");
    // No component control on a slot that takes systems.
    expect(queryByLabelText("Component to fill half")).toBeNull();
    expect(queryByLabelText("Expected input for half")).toBeNull();
  });

  it("offers every other system where the slot names no standard", async () => {
    const { getByLabelText } = await mountHalf({ slot: { ...half, accepted_standards: [], accepted_standard_ids: [] } });
    expect(Array.from((getByLabelText("System to fill half") as HTMLSelectElement).options).map((o) => o.value)).toEqual(["", uuidFor("half-b"), uuidFor("half-c"), uuidFor("half-d")]);
  });

  it("assigns the picked child and reads the slots and health again", async () => {
    const { getByLabelText, server } = await mountHalf();
    fireEvent.change(getByLabelText("System to fill half"), { target: { value: uuidFor("half-b") } });
    fireEvent.click(getByLabelText("Assign to half"));
    await waitFor(() => expect(server.callsTo("PUT", `/systems/${self}/slots/half/system-assignments/${uuidFor("half-b")}`)).toHaveLength(1));
    await waitFor(() => expect(server.callsTo("GET", `/systems/${self}/health`)).toHaveLength(2));
  });

  it("links the child in the slot to its system page, and takes it out by its id", async () => {
    const { getByRole, getByLabelText, server } = await mountHalf();
    expect(getByRole("link", { name: "half-a" }).getAttribute("href")).toBe(`/systems/${uuidFor("half-a")}`);
    fireEvent.click(getByLabelText("Unassign half-a from half"));
    await waitFor(() => expect(server.callsTo("DELETE", `/systems/${self}/slots/half/system-assignments/${uuidFor("half-a")}`)).toHaveLength(1));
  });

  it("calls an occupant in outage what its health says: outage", async () => {
    const { getByRole } = await mountHalf();
    const chip = getByRole("link", { name: "half-a" }).closest(".badge") as HTMLElement;
    expect(chip.textContent).toBe("half-a outage");
  });

  it("says which standards it accepts by their labels", async () => {
    const { getByRole, queryByText } = await mountHalf({ canUpdate: false });
    expect(getByRole("link", { name: "Divisible half" })).toBeTruthy();
    expect(queryByText("any type")).toBeNull();
  });

  it("says what is missing when no child can fill it, instead of an empty picker", async () => {
    const { getByText, queryByLabelText } = await mountHalf({ systems: [system, sys("half-a")] });
    expect(queryByLabelText("System to fill half")).toBeNull();
    expect(getByText("No system left to fill it, built to Divisible half.")).toBeTruthy();
  });

  // A child system the person may not read is not in the list, so none offered
  // is not known to be none left (#4101).
  it("does not say there is no system left to a person who may not read them all", async () => {
    const { queryByText, queryByLabelText } = await mountHalf({ systems: [system, sys("half-a")], me: { ...owner, fleet_permissions: [] } });
    expect(queryByLabelText("System to fill half")).toBeNull();
    expect(queryByText(/No system left/)).toBeNull();
  });

  // Filling a slot changes the child too, so it takes update on both.
  it("offers a child the person cannot change greyed, with why, and no way to take one out", async () => {
    const { getByLabelText, getByRole, queryByLabelText } = await mountHalf({
      slot: { ...half, accepted_standards: [], accepted_standard_ids: [] },
      systems: [system, sys("half-a", { actions: [] }), sys("half-b", { actions: [] }), sys("half-c")],
    });
    const options = Array.from((getByLabelText("System to fill half") as HTMLSelectElement).options);
    expect(options.map((o) => [o.textContent, o.disabled])).toEqual([["Assign a system…", false], ["HALF-C", false], ["HALF-B (you cannot change it)", true]]);
    expect(queryByLabelText("Unassign half-a from half")).toBeNull();
    const chip = getByRole("link", { name: "half-a" }).closest(".badge") as HTMLElement;
    expect(await tipOf(chip)).toContain("You cannot change it, so you cannot take it out of the slot");
  });

  it("says the systems could not be read, and reads them again on Retry, instead of none left", async () => {
    const { getByRole, queryByText, findByLabelText, server } = await mountHalf({ routes: { "/systems": () => reply({ status: 502, title: "Bad Gateway", detail: "upstream down" }, 502) } });
    expect(getByRole("alert").textContent).toContain("Could not load systems: upstream down");
    expect(queryByText(/No system left/)).toBeNull();
    server.set("/systems", { systems: fleet });
    fireEvent.click(getByRole("button", { name: "Retry" }));
    expect(await findByLabelText("System to fill half")).toBeTruthy();
  });

  it.each([
    [422, 'system "half-b" is not a child of "boardroom"; only a system\'s own child can fill its slot'],
    [409, 'system "half-b" already fills slot "other" in "boardroom"'],
  ])("shows the server's %i as it was sent", async (status, detail) => {
    const { getByLabelText, findByRole } = await mountHalf({ routes: { [`PUT ${ASSIGN}`]: () => reply({ status, title: "Refused", detail }, status) } });
    fireEvent.change(getByLabelText("System to fill half"), { target: { value: uuidFor("half-b") } });
    fireEvent.click(getByLabelText("Assign to half"));
    expect((await findByRole("alert")).textContent).toBe(detail);
  });

  it("says in plain words that the caller may not change one of the two systems", async () => {
    const { getByLabelText, findByRole } = await mountHalf({ routes: { [`PUT ${ASSIGN}`]: () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403) } });
    fireEvent.change(getByLabelText("System to fill half"), { target: { value: uuidFor("half-b") } });
    fireEvent.click(getByLabelText("Assign to half"));
    expect((await findByRole("alert")).textContent).toBe("You may not change both this system and the child system, so the slot stays as it was.");
  });
});

describe("SlotsPanel: what the gone-row message may claim", () => {
  const gate = () => {
    let answer!: (v: unknown) => void;
    const held = new Promise<unknown>((r) => (answer = r));
    return { held, answer };
  };
  async function setUp(routes: { patch?: () => unknown; del?: () => unknown }) {
    answerConfirms(true);
    let now = [slots[2]];
    const server = serve({
      "/auth/me": owner,
      "/systems/{name}/slots": () => ({ system: "boardroom", slots: now }),
      ...(routes.patch && { "PATCH /systems/{name}/slots/{slot}": routes.patch }),
      ...(routes.del && { "DELETE /systems/{name}/slots/{slot}": routes.del }),
      "/components": { components },
      "/systems": { systems: [system] },
      "/component-types": { component_types: [] },
      "/products": { products: [] },
      "/standards": { standards: [] },
      "/systems/{name}/relationships": { system: "boardroom", relationships: [] },
      "/systems/{name}/health": health,
    });
    const r = render(() => <SlotsPanel system="boardroom" canUpdate={true} />);
    await server.settle();
    const type = () => {
      fireEvent.click(r.getByLabelText("Edit spare-panel"));
      fireEvent.input(r.getByLabelText("Name for spare-panel"), { target: { value: "Mine" } });
    };
    return {
      ...r,
      server,
      drop: () => (now = []),
      typeAndSave: () => (type(), fireEvent.click(r.getByLabelText("Save spare-panel"))),
      typeAndWithdraw: () => (type(), fireEvent.click(r.getByLabelText("Withdraw spare-panel"))),
    };
  }
  const removed = "spare-panel: this slot was removed.";
  const unsaved = `${removed} What you typed was not saved.`;

  it("says nothing while the person's own withdraw is out, whatever is read", async () => {
    const del = gate();
    const r = await setUp({ del: () => del.held });
    r.typeAndWithdraw();
    r.drop();
    await revalidated();
    await r.server.settle();
    expect(r.queryByRole("alert")).toBeNull();
    del.answer(reply(null, 204));
    await r.server.settle();
    expect(r.queryByRole("alert")).toBeNull();
  });

  it("says it after all when that withdraw fails and the row is gone", async () => {
    const del = gate();
    const r = await setUp({ del: () => del.held });
    r.typeAndWithdraw();
    r.drop();
    await revalidated();
    await r.server.settle();
    del.answer(reply({ status: 404, detail: "not found" }, 404));
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe(unsaved));
  });

  it("says only that the row was removed while its save is out", async () => {
    const save = gate();
    const r = await setUp({ patch: () => save.held });
    r.typeAndSave();
    r.drop();
    await revalidated();
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe(removed));
    // Answered, so the row is not left saving for the next test.
    save.answer(reply({ status: 404, detail: "not found" }, 404));
    await r.server.settle();
  });

  it.each([
    ["got no answer", true],
    ["is still out", false],
  ])("says newer typing was not saved when the save %s", async (_, answered) => {
    const save = gate();
    const r = await setUp({ patch: () => (answered ? reply({ status: 504, detail: "gateway timeout" }, 504) : save.held) });
    r.typeAndSave();
    await r.server.settle();
    fireEvent.input(r.getByLabelText("Name for spare-panel"), { target: { value: "8" } });
    r.drop();
    await revalidated();
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe(unsaved));
    save.answer(reply({ status: 404, detail: "not found" }, 404));
    await r.server.settle();
  });

  it("says only that the row was removed when its save got no answer", async () => {
    const r = await setUp({ patch: () => reply({ status: 504, detail: "gateway timeout" }, 504) });
    r.typeAndSave();
    await r.server.settle();
    r.drop();
    await revalidated();
    await waitFor(() => expect(r.queryByLabelText("Name for spare-panel")).toBeNull());
    expect(r.getByText(removed)).toBeTruthy();
    expect(r.queryByText(unsaved)).toBeNull();
  });
});

// #4490: the slot editor's catalogs.
describe("the slot editor when a catalog fails", () => {
  it.each([
  ["Could not load", () => reply({ status: 502, title: "Bad Gateway", detail: "the database is down" }, 502)],
  ["You may not see", () => reply({ status: 403, title: "Forbidden", detail: "forbidden" }, 403)],
] as const)("%s", async (start, lost) => {
    const { getByLabelText, queryAllByRole, server } = await mount({ routes: { "/products": lost, "/component-types": lost, "/standards": lost } });
    fireEvent.input(getByLabelText("Slot name"), { target: { value: "lectern-mic" } });
    await server.settle();
    const said = (start: string, what: string) => queryAllByRole("alert").some((a) => a.textContent?.startsWith(`${start} ${what}`));
    expect(said(start, "products")).toBe(true);
    expect(said(start, "component types")).toBe(true);
  });
});
