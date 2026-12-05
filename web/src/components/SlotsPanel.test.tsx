import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor, within } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import SlotsPanel from "./SlotsPanel";
import { systemSlotsKey, type EffectiveSlot } from "../lib/system_slots";
import { COMPONENTS_KEY, type Component as Comp } from "../lib/components";
import { SYSTEMS_KEY, type System } from "../lib/systems";
import { ME_KEY, type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { systemHealthKey, type FleetHealth } from "../lib/health";
import { COMPONENT_TYPES_KEY } from "../lib/component_types";
import { PRODUCTS_KEY } from "../lib/products";
import { answerConfirms } from "../lib/confirm.testkit";
import { tipOf } from "../test-tip";

// The panel resolves a system's slots: what its standard declares plus what the
// system declares of its own, each with the typed-slot guard (#626) it enforces
// at assignment, its quorum, and who fills it. Rows are seeded into the query
// cache so no server is needed; the assign / unassign writes are faked where a
// test drives one.
const slots: EffectiveSlot[] = [
  // Inherited and short a component: the standard wants two, one is in place.
  {
    name: "table-mic",
    label: "Table microphone",
    quorum: 2,
    impact: "degraded",
    accepted_types: ["video-bar"],
    pinned_products: [],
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
    impact: "outage",
    accepted_types: ["display"],
    pinned_products: [],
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
    impact: "none",
    accepted_types: ["touch-panel"],
    pinned_products: [],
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

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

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
      name: "table-mic", label: "Table microphone", impact: "degraded",
      quorum: 2, satisfying: 1, short: 1, spare: 0, impaired: true, active: true,
      assigned_to: ["mic-1"], hidden: 0, down: [], alarms: [],
    },
    {
      name: "main-display", label: "Main display", impact: "outage",
      quorum: 1, satisfying: 1, short: 0, spare: 0, impaired: false, active: true,
      assigned_to: ["disp-1"], hidden: 0, down: [], alarms: [],
    },
    {
      name: "spare-panel", label: "Spare panel", impact: "none",
      quorum: 1, satisfying: 0, short: 1, spare: 0, impaired: true, active: true,
      assigned_to: [], hidden: 0, down: [], alarms: [],
    },
  ],
};

function json(body: unknown, status = 200, type = "application/json") {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": type } });
}

function mount(opts: { rows?: EffectiveSlot[]; canUpdate?: boolean; health?: FleetHealth | null } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...systemSlotsKey("boardroom")], opts.rows ?? slots);
  qc.setQueryData([...COMPONENTS_KEY], components);
  qc.setQueryData([...SYSTEMS_KEY], [system]);
  qc.setQueryData([...ME_KEY], owner);
  // The declare and edit forms offer these catalogs for the typed-slot guard.
  qc.setQueryData([...COMPONENT_TYPES_KEY], []);
  qc.setQueryData([...PRODUCTS_KEY], []);
  if (opts.health !== null) qc.setQueryData([...systemHealthKey("boardroom")], opts.health ?? health);
  const result = render(() => (
    <QueryClientProvider client={qc}>
      <SlotsPanel system="boardroom" canUpdate={opts.canUpdate ?? true} />
    </QueryClientProvider>
  ));
  return { ...result, qc };
}

// A slot's row is the block its label sits in.
const slotRow = (label: HTMLElement) => label.closest("div.flex-col") as HTMLElement;

describe("SlotsPanel", () => {
  afterEach(() => vi.restoreAllMocks());

  it("shows a slot's typed-slot guard, its staffing, and who fills it", () => {
    const { getByText } = mount();
    const row = slotRow(getByText("Table microphone"));
    expect(within(row).getByText("table-mic")).toBeTruthy(); // the address, beside the label
    expect(within(row).getByText("video-bar")).toBeTruthy();
    // The health read's arithmetic (1 of 2 satisfying), not the slots read's
    // assignment count: see the divergence test below for why they can differ.
    expect(within(row).getByText("1 of 2 satisfying")).toBeTruthy();
    expect(within(row).getByText("mic-1")).toBeTruthy();
  });

  it("marks a short slot from the health read, and leaves a satisfied one unmarked", () => {
    const { getByText } = mount();
    expect(within(slotRow(getByText("Table microphone"))).getByText("short 1")).toBeTruthy();
    const staffed = slotRow(getByText("Main display"));
    expect(within(staffed).queryByText(/short/)).toBeNull();
    expect(within(staffed).getByText("1 of 1 satisfying")).toBeTruthy();
  });

  it("falls back to the slots read's assignment arithmetic while health has not loaded yet", () => {
    const { getByText } = mount({ health: null });
    // No health seeded: the lens must not render undefined, so it falls back
    // to the health-blind figures the slots read already carries.
    expect(within(slotRow(getByText("Table microphone"))).getByText("understaffed")).toBeTruthy();
    expect(within(slotRow(getByText("Table microphone"))).getByText("2 wanted, 1 assigned")).toBeTruthy();
    const staffed = slotRow(getByText("Main display"));
    expect(within(staffed).queryByText("understaffed")).toBeNull();
    expect(within(staffed).getByText("1 wanted, 1 assigned")).toBeTruthy();
  });

  it("reads short from health, not assignment count: a down occupant still counts as assigned", async () => {
    // main-display's sole assignee carries a high alarm: the slots read
    // would still call it fully staffed (understaffed 0), but health's
    // satisfying/short is occupancy-aware and must win on screen.
    const degradedMainDisplay: FleetHealth = {
      ...health,
      slots: health.slots!.map((r) =>
        r.name === "main-display"
          ? { ...r, satisfying: 0, short: 1, impaired: true, down: ["disp-1"], alarms: [{ id: "a-1", severity: "high", message: "HDMI failed", component: "disp-1", component_id: uuidFor("disp-1"), raised_at: new Date().toISOString(), acknowledged: false }] }
          : r,
      ),
    };
    const { getByText } = mount({ health: degradedMainDisplay });
    const row = slotRow(getByText("Main display"));
    expect(within(row).getByText("short 1")).toBeTruthy();
    expect(within(row).getByText("0 of 1 satisfying")).toBeTruthy();
    // The occupant is marked down, not silently dropped from "filled by".
    const downBadge = within(row).getByText(/disp-1/, { selector: "[tabindex]" });
    expect(await tipOf(downBadge)).toBe("An active alarm has taken this component down");
    expect(downBadge.textContent).toContain("disp-1");
    expect(downBadge.textContent).toContain("down");
  });

  // #626 choices: a slot belonging to a choice's losing alternate can read
  // impaired on its own terms, but its own figures never counted toward the
  // health. Rendering short/spare/impact for it anyway is the exact
  // contradiction commit 5472723 fixed on HealthPanel; task 9 review, finding
  // C5, caught it reintroduced here.
  it("does not render short/spare/impact for a slot whose alternate lost its choice", () => {
    const withInactiveChoice: FleetHealth = {
      ...health,
      slots: health.slots!.map((r) =>
        r.name === "table-mic"
          ? { ...r, active: false, choice: "conferencing", alternate: "component-built" }
          : r,
      ),
    };
    const { getByText } = mount({ health: withInactiveChoice });
    const row = slotRow(getByText("Table microphone"));
    expect(within(row).queryByText("short 1")).toBeNull();
    expect(within(row).queryByText("degraded")).toBeNull(); // the impact badge
    expect(within(row).getByText("not counted")).toBeTruthy();
    // Only table-mic is inactive; main-display's own active figures still render.
    const mainDisplayRow = slotRow(getByText("Main display"));
    expect(within(mainDisplayRow).queryByText("not counted")).toBeNull();
    expect(within(mainDisplayRow).getByText("1 of 1 satisfying")).toBeTruthy();
  });

  // Whether an alarm took a component down is a fact about the COMPONENT,
  // not about whether this slot's choice currently answers it: suppressing
  // short/spare/impact for an inactive slot (the fix above) must not also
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
    const { getByText } = mount({ health: inactiveWithDownOccupant });
    const row = slotRow(getByText("Table microphone"));
    // Still not counted, no short/impact badge (the C5 fix stands).
    expect(within(row).queryByText("short 1")).toBeNull();
    expect(within(row).getByText("not counted")).toBeTruthy();
    // But the occupant is still marked down.
    const downBadge = within(row).getByText(/mic-1/, { selector: "[tabindex]" });
    expect(await tipOf(downBadge)).toBe("An active alarm has taken this component down");
    expect(downBadge.textContent).toContain("mic-1");
    expect(downBadge.textContent).toContain("down");
  });

  it("groups a slot declared on the system apart from the ones its standard declares", () => {
    const { getByRole, getByText } = mount();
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
      name: "lectern-mic", label: "Lectern mic", quorum: 1, impact: "degraded",
      accepted_types: [], pinned_products: [], position_labels: [], route_instances: [], from_standard: false,
      assigned_to: [], positions: [], assigned: 0, understaffed: 1,
    };

    it("offers an add row from the empty state, and the declared slot renders under Ad hoc", async () => {
      let patch: Request | undefined;
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const req = input as Request;
        if (req.method === "PATCH") { patch = req.clone(); return json({ ...lectern }); }
        return json({ system: "boardroom", slots: patch ? [lectern] : [] });
      });

      const { getByText, getByLabelText, getByRole, queryByRole } = mount({ rows: [] });
      expect(getByText(/No slots yet/)).toBeTruthy();
      expect(queryByRole("group", { name: /ad hoc/i })).toBeTruthy(); // the add row's home
      fireEvent.input(getByLabelText("Slot name"), { target: { value: "lectern-mic" } });
      fireEvent.input(getByLabelText("Name for the new slot"), { target: { value: "Lectern mic" } });
      fireEvent.click(getByLabelText("Declare slot"));

      await waitFor(() => expect(patch).toBeTruthy());
      expect(new URL(patch!.url).pathname).toBe("/api/v1/systems/boardroom/slots/lectern-mic");
      const body = await patch!.json();
      expect(body.label).toBe("Lectern mic");
      expect(body.quorum).toBe(1);
      const adhoc = getByRole("group", { name: /ad hoc/i });
      await waitFor(() => expect(within(adhoc).getByText("Lectern mic")).toBeTruthy());
    });

    it("offers the add row beside inherited slots too, under Ad hoc", () => {
      const { getByRole } = mount({ rows: slots.filter((r) => r.from_standard) });
      expect(within(getByRole("group", { name: /ad hoc/i })).getByLabelText("Slot name")).toBeTruthy();
    });

    it("edits an ad hoc slot in place with a PATCH", async () => {
      let patch: Request | undefined;
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const req = input as Request;
        if (req.method === "PATCH") { patch = req.clone(); return json({ name: "spare-panel" }); }
        return json({ system: "boardroom", slots });
      });

      const { getByLabelText } = mount();
      fireEvent.click(getByLabelText("Edit spare-panel"));
      fireEvent.input(getByLabelText("Quorum for spare-panel"), { target: { value: "3" } });
      fireEvent.click(getByLabelText("Save spare-panel"));

      await waitFor(() => expect(patch).toBeTruthy());
      expect(new URL(patch!.url).pathname).toBe("/api/v1/systems/boardroom/slots/spare-panel");
      expect((await patch!.json()).quorum).toBe(3);
    });

    it("withdraws an ad hoc slot after confirmation with a DELETE", async () => {
      answerConfirms(true);
      let del: Request | undefined;
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const req = input as Request;
        if (req.method === "DELETE") { del = req.clone(); return new Response(null, { status: 204 }); }
        return json({ system: "boardroom", slots });
      });

      const { getByLabelText } = mount();
      fireEvent.click(getByLabelText("Withdraw spare-panel"));

      await waitFor(() => expect(del).toBeTruthy());
      expect(new URL(del!.url).pathname).toBe("/api/v1/systems/boardroom/slots/spare-panel");
    });

    it("offers an inherited slot neither edit nor withdraw", () => {
      const { queryByLabelText } = mount();
      expect(queryByLabelText("Edit table-mic")).toBeNull();
      expect(queryByLabelText("Withdraw table-mic")).toBeNull();
      expect(queryByLabelText("Edit spare-panel")).toBeTruthy(); // the ad hoc one does
    });

    it("shows a shadowing refusal inline on the add row and stays in edit", async () => {
      vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
        const req = input as Request;
        if (req.method === "PATCH") {
          return json(
            { title: "Conflict", status: 409, detail: 'slot "table-mic" is already declared by this system\'s standard' },
            409,
            "application/problem+json",
          );
        }
        return json({ system: "boardroom", slots });
      });

      const { getByLabelText, getByRole } = mount();
      const adhoc = getByRole("group", { name: /ad hoc/i });
      fireEvent.input(getByLabelText("Slot name"), { target: { value: "table-mic" } });
      fireEvent.click(getByLabelText("Declare slot"));

      const alert = await waitFor(() => within(adhoc).getByRole("alert"));
      expect(alert.textContent).toBe('slot "table-mic" is already declared by this system\'s standard');
      expect((getByLabelText("Slot name") as HTMLInputElement).value).toBe("table-mic"); // still editable
    });

    it("renders no declare, edit, or withdraw control outside edit", () => {
      const { queryByLabelText, queryByRole } = mount({ canUpdate: false });
      expect(queryByLabelText("Slot name")).toBeNull();
      expect(queryByLabelText("Edit spare-panel")).toBeNull();
      expect(queryByLabelText("Withdraw spare-panel")).toBeNull();
      expect(queryByRole("group", { name: /ad hoc/i })).toBeTruthy(); // the slot itself still reads
    });

    it("shows no add row, and no empty Ad hoc group, to a reader on a slotless system", () => {
      const { queryByLabelText, queryByRole } = mount({ rows: [], canUpdate: false });
      expect(queryByLabelText("Slot name")).toBeNull();
      expect(queryByRole("group", { name: /ad hoc/i })).toBeNull();
    });
  });

  it("says a slot nobody fills is unfilled rather than showing an empty list", () => {
    const { getByText } = mount();
    expect(within(slotRow(getByText("Spare panel"))).getByText("nobody yet")).toBeTruthy();
  });

  it("assigns the picked component to the slot", async () => {
    let put: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "PUT") { put = req.clone(); return new Response(null, { status: 204 }); }
      return json({ system: "boardroom", slots });
    });

    const { getByText, getByLabelText } = mount();
    // The component already filling table-mic itself is not offered again;
    // disp-1 (main-display's occupant) still appears, just disabled (see the
    // dedicated test below), so it stays out of this equality's true values.
    const picker = getByLabelText("Component to fill table-mic") as HTMLSelectElement;
    // Options carry the component's uuid, not its name (#627 review, the
    // pre-existing surface: staffing a slot resolves the component
    // fleet-wide via scopedByName, ADR-0062, so a duplicate-named component
    // 404s on a bare name regardless of scope; the picker must submit the
    // unambiguous uuid to keep the promise Task 15 already made elsewhere).
    expect(Array.from(picker.options).map((o) => o.value)).toEqual(["", uuidFor("c-3"), uuidFor("c-2")]);

    fireEvent.change(picker, { target: { value: uuidFor("c-2") } });
    fireEvent.click(getByLabelText("Assign to table-mic"));

    await waitFor(() => expect(put).toBeTruthy());
    expect(put!.url).toContain(`/systems/boardroom/slots/table-mic/assignments/${uuidFor("c-2")}`);
    expect(getByText("Table microphone")).toBeTruthy(); // the panel stays put
  });

  // short/spare/impact, this panel's primary readout since task 9, come from
  // the health read, not the slots read. Invalidating only the slots key
  // after a write left those badges frozen at their pre-write values (task 9
  // review, finding C6): a slot reading "short 1" that just got its
  // component assigned kept showing "short 1" with two occupant chips below
  // it, since nothing ever told the health query it was stale.
  it("invalidates the health key too, not just the slots key, on a successful write", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "PUT") return new Response(null, { status: 204 });
      return json({ system: "boardroom", slots });
    });
    const { qc, getByLabelText } = mount();
    const spy = vi.spyOn(qc, "invalidateQueries");

    fireEvent.change(getByLabelText("Component to fill table-mic"), { target: { value: uuidFor("c-2") } });
    fireEvent.click(getByLabelText("Assign to table-mic"));

    await waitFor(() => {
      const invalidated = spy.mock.calls.map((c) => JSON.stringify((c[0] as { queryKey: unknown }).queryKey));
      expect(invalidated).toContain(JSON.stringify(systemSlotsKey("boardroom")));
      expect(invalidated).toContain(JSON.stringify(systemHealthKey("boardroom")));
    });
  });

  // A reorder issues several independent, individually-committed swaps in
  // sequence (swapPath); a failure partway through still leaves the earlier
  // swaps applied server-side. Invalidating only on success left the console
  // showing the pre-drag order while the server held a partly reordered one
  // (task 9 review, finding C4).
  it("invalidates both keys even when the write fails, so a partial reorder is not hidden", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "PUT") return json({ detail: "refused" }, 422);
      return json({ system: "boardroom", slots });
    });
    const { qc, getByLabelText } = mount();
    const spy = vi.spyOn(qc, "invalidateQueries");

    fireEvent.change(getByLabelText("Component to fill table-mic"), { target: { value: uuidFor("c-2") } });
    fireEvent.click(getByLabelText("Assign to table-mic"));

    await waitFor(() => {
      const invalidated = spy.mock.calls.map((c) => JSON.stringify((c[0] as { queryKey: unknown }).queryKey));
      expect(invalidated).toContain(JSON.stringify(systemSlotsKey("boardroom")));
      expect(invalidated).toContain(JSON.stringify(systemHealthKey("boardroom")));
    });
  });

  // #626: a component fills at most one slot per system. Once a picker lets
  // an operator pick a component already staffing a DIFFERENT slot here, the
  // server's 422 refusal is one the operator could not have anticipated,
  // which the panel's own stated principle (the refusal teaches) forbids.
  // Excluding it silently would be worse: showing it disabled, with the
  // reason, is what the panel already does for the typed-slot guard.
  it("disables a component already staffing a different slot here, naming which one", () => {
    const { getByLabelText } = mount();
    const picker = getByLabelText("Component to fill table-mic") as HTMLSelectElement;
    const disp1 = Array.from(picker.options).find((o) => o.value === uuidFor("c-3"))!;
    expect(disp1.disabled).toBe(true);
    expect(disp1.textContent).toContain("already fills");
    expect(disp1.textContent).toContain("Main display");
    // panel-1 fills nothing anywhere in this system, so it stays selectable.
    const panel1 = Array.from(picker.options).find((o) => o.value === uuidFor("c-2"))!;
    expect(panel1.disabled).toBe(false);
  });

  // The refusal is the lesson: a component may fill a slot only if its product's
  // type falls within an accepted type, and the server's 422 names both parties.
  // The panel must show that message, not a generic failure, or the operator
  // learns nothing about why the assignment did not take.
  it("surfaces the server's refusal, naming both parties", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "PUT") {
        return json(
          {
            title: "Unprocessable Entity",
            status: 422,
            detail: 'component "panel-1" is a touch-panel; slot "table-mic" wants a video-bar',
          },
          422,
          "application/problem+json",
        );
      }
      return json({ system: "boardroom", slots });
    });

    const { getByText, getByLabelText, queryByText } = mount();
    fireEvent.change(getByLabelText("Component to fill table-mic"), { target: { value: uuidFor("c-2") } });
    fireEvent.click(getByLabelText("Assign to table-mic"));

    // The refusal belongs to the slot that refused, and reads as the server sent it.
    const row = slotRow(getByText("Table microphone"));
    const alert = await waitFor(() => within(row).getByRole("alert"));
    expect(alert.textContent).toBe('component "panel-1" is a touch-panel; slot "table-mic" wants a video-bar');
    expect(queryByText("The operation failed.")).toBeNull(); // never swallowed into a generic line
    expect(within(slotRow(getByText("Main display"))).queryByRole("alert")).toBeNull();
  });

  it("unassigns a component from the slot", async () => {
    let del: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "DELETE") { del = req.clone(); return new Response(null, { status: 204 }); }
      return json({ system: "boardroom", slots });
    });

    const { getByLabelText } = mount();
    fireEvent.click(getByLabelText("Unassign mic-1 from table-mic"));

    await waitFor(() => expect(del).toBeTruthy());
    expect(del!.url).toContain("/systems/boardroom/slots/table-mic/assignments/mic-1");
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
    const swaps: Request[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST" && req.url.includes(":swapPositions")) {
        swaps.push(req.clone());
        return new Response(null, { status: 204 });
      }
      return json({ system: "boardroom", slots: twoOccupants });
    });

    const { getByText } = mount({ rows: twoOccupants });
    const from = getByText("mic-1").closest("span.badge") as HTMLElement;
    const to = getByText("panel-1").closest("span.badge") as HTMLElement;

    fireEvent.dragStart(from);
    fireEvent.dragOver(to);
    fireEvent.drop(to);

    await waitFor(() => expect(swaps.length).toBe(1));
    expect(swaps[0].url).toContain("/systems/boardroom/slots/table-mic:swapPositions");
    expect(await swaps[0].json()).toEqual({ position: 1, with: 2 });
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
    const swaps: Request[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST" && req.url.includes(":swapPositions")) {
        swaps.push(req.clone());
        return new Response(null, { status: 204 });
      }
      return json({ system: "boardroom", slots: gapped });
    });

    const { getByText } = mount({ rows: gapped });
    const from = getByText("mic-1").closest("span.badge") as HTMLElement;
    const to = getByText("panel-1").closest("span.badge") as HTMLElement;

    fireEvent.dragStart(from);
    fireEvent.dragOver(to);
    fireEvent.drop(to);

    await waitFor(() => expect(swaps.length).toBe(1));
    expect(await swaps[0].json()).toEqual({ position: 1, with: 3 });
  });

  it("does not wire dragging when there is only one occupant to reorder", () => {
    const { getByText } = mount(); // default fixture: table-mic has one occupant
    const badge = getByText("mic-1").closest("span.badge") as HTMLElement;
    expect(badge.draggable).toBe(false);
  });

  it("does not wire dragging when the cached slot predates the positions field", () => {
    // A stale cache entry (or a test fixture that forgot positions) must
    // disable dragging rather than guess, since the length mismatch is
    // exactly the signal that index-plus-one cannot be trusted.
    const stale: EffectiveSlot[] = [{ ...slots[0], assigned_to: ["mic-1", "panel-1"], positions: null }, slots[1], slots[2]];
    const { getByText } = mount({ rows: stale });
    const badge = getByText("mic-1").closest("span.badge") as HTMLElement;
    expect(badge.draggable).toBe(false);
  });

  it("shows no assign or unassign control when the caller cannot update the system", () => {
    const { getByText, queryByLabelText } = mount({ canUpdate: false });
    expect(getByText("Table microphone")).toBeTruthy(); // the read still renders
    expect(queryByLabelText("Component to fill table-mic")).toBeNull();
    expect(queryByLabelText("Unassign mic-1 from table-mic")).toBeNull();
  });

  it("explains what a slot is when the system has none", () => {
    const { getByText } = mount({ rows: [] });
    expect(getByText(/a slot this system needs filled/i)).toBeTruthy();
  });
});
