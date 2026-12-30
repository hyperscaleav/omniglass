import { revalidated } from "../lib/read";
import { describe, it, expect } from "vitest";
import { render, fireEvent, waitFor, within } from "../testing/render";
import SlotEditor from "./SlotEditor";
import { type DeclaredSlot } from "../lib/system_slots";
import { type ComponentType } from "../lib/component_types";
import { type Product } from "../lib/products";
import { type Me } from "../lib/auth";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Req, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The editor curates the slots a standard declares: the slots every conforming
// system needs filled, each with the typed-slot guard (#626) a filling
// component's product must clear and how many components the slot wants. A fake
// API server answers the reads, and the PATCH / DELETE writes a test drives. The mount hosts the editor
// inside a blade edit slot, as the standard blade does: the controls are
// edit-state affordances (#621), so the default mount enters edit mode;
// `editing: false` witnesses the read state.
const declared: DeclaredSlot[] = [
  { name: "table-mic", label: "Table microphone", quorum: 2, accepted_types: ["video-bar"], pinned_products: [], holds: "components", accepted_standards: [], position_labels: [] },
  { name: "main-display", label: "Main display", quorum: 1, accepted_types: ["display"], pinned_products: ["samsung-qm55"], holds: "components", accepted_standards: [], position_labels: [] },
];

// A slot filled by child systems of the conforming system (#3645).
const childSlot: DeclaredSlot = {
  name: "half", label: "Room half", quorum: 2, accepted_types: [], pinned_products: [], holds: "systems", accepted_standards: ["divisible-half"], position_labels: [], };

const standardCatalog = [
  { id: uuidFor("std-half"), name: "divisible-half", label: "Divisible half", namespace: "local", official: false },
  { id: uuidFor("std-huddle"), name: "huddle", label: "Huddle space", namespace: "builtin", official: true },
];

const typeCatalog: ComponentType[] = [
  { id: uuidFor("t-video-bar"), name: "video-bar", label: "Video Bar", namespace: "builtin", official: true, forked: false, default_tags: [] },
  { id: uuidFor("t-display"), name: "display", label: "Display", namespace: "builtin", official: true, forked: false, default_tags: [] },
  { id: uuidFor("t-mic"), name: "mic", label: "Mic", namespace: "builtin", official: true, forked: false, default_tags: [] },
];

const productCatalog: Product[] = [
  { id: uuidFor("p-qm55"), name: "samsung-qm55", label: "Samsung QM55", kind: "device", component_type: "display", component_type_id: uuidFor("t-display"), namespace: "builtin", official: true },
  { id: uuidFor("p-bar"), name: "cisco-room-bar", label: "Cisco Room Bar", kind: "device", component_type: "video-bar", component_type_id: uuidFor("t-video-bar"), namespace: "builtin", official: true },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
// A reader of everything: it can see the declarations but never write one.
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["*:read"], grants: [] };

const SLOT = "/standards/{namespace}/{id}/slots/{slot}";

async function mount(opts: { me?: Me; namespace?: string; official?: boolean; rows?: DeclaredSlot[]; editing?: boolean; routes?: Table } = {}) {
  const server = serve({
    "/standards/{namespace}/{id}/slots": { slots: opts.rows ?? declared },
    "/component-types": { component_types: typeCatalog },
    "/products": { products: productCatalog },
    "/standards": { standards: standardCatalog },
    "/auth/me": opts.me ?? owner,
    ...opts.routes,
  });
  const edit = createEditSlot();
  if (opts.editing ?? true) edit.begin();
  const result = render(() => (
    <BladeEditContext value={edit}>
      <SignedIn>
        <SlotEditor namespace={opts.namespace ?? "local"} id="meeting-room" official={opts.official ?? false} />
      </SignedIn>
    </BladeEditContext>
  ));
  await server.settle();
  return { ...result, edit, server };
}

const slotRow = (name: HTMLElement) => name.closest("div.flex-col") as HTMLElement;

describe("SlotEditor on a standard", () => {
  it("lists each declared slot with its quorum and what it accepts", async () => {
    const { getByText } = await mount();
    expect(getByText("Declared slots")).toBeTruthy();
    expect(getByText("the standard's slots")).toBeTruthy();
    const row = slotRow(getByText("table-mic"));
    expect(within(row).getByText("Table microphone")).toBeTruthy();
    expect(within(row).getByText("Quorum 2")).toBeTruthy();
    // The accepted type links to its own drawer, reading as the catalog row does.
    expect(within(row).getByRole("link", { name: "Video Bar" }).getAttribute("href")).toBe("/component-types?open=video-bar");
  });

  it("lists the slots in the standard's declared order, as the API serves them, not by name", async () => {
    const { getByText } = await mount();
    const table = getByText("table-mic");
    const main = getByText("main-display");
    expect(table.compareDocumentPosition(main) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // A save names the fields the person changed, so a field EMPTIED (the last
  // pinned product) is named and written empty, and every other field, the
  // alternate that has no control here among them, is not named at all (#4208).
  // The pinned products and accepted types are one question, what may fill the
  // slot, so the two go together.
  it("names an emptied set in the update mask, with the set beside it and nothing else", async () => {
    let patch: Req | undefined;
    const { getByLabelText } = await mount({
      routes: {
        [`PATCH ${SLOT}`]: (req: Req) => {
          patch = req;
          return { name: "main-display", label: "Main display", quorum: 1 };
        },
      },
    });
    fireEvent.click(getByLabelText("Edit main-display"));
    fireEvent.click(getByLabelText("Stop pinning samsung-qm55"));
    fireEvent.click(getByLabelText("Save main-display"));

    await waitFor(() => expect(patch).toBeTruthy());
    expect(patch!.body).toEqual({ update_mask: ["accepted_types", "pinned_products"], allow_missing: false, accepted_types: ["display"], pinned_products: [] });
  });

  it("declares a slot, patching its name, label, quorum, and typed-slot guard", async () => {
    let put: Req | undefined;
    const { getByLabelText, findByLabelText } = await mount({
      routes: {
        [`PATCH ${SLOT}`]: (req: Req) => {
          put = req;
          return { name: "camera", label: "Room camera", quorum: 1, accepted_types: ["video-bar"] };
        },
      },
    });
    // The rest of the form appears only once the slot is named: the name is the
    // address, and it is invented here, not picked from a catalog.
    fireEvent.input(getByLabelText("Slot name"), { target: { value: "camera" } });
    fireEvent.input(getByLabelText("Name for the new slot"), { target: { value: "Room camera" } });
    fireEvent.input(getByLabelText("Quorum for the new slot"), { target: { value: "3" } });
    fireEvent.change(await findByLabelText("Accept a component type…"), { target: { value: "video-bar" } });
    fireEvent.click(getByLabelText("Declare slot"));

    await waitFor(() => expect(put).toBeTruthy());
    expect(put!.path).toBe("/standards/local/meeting-room/slots/camera");
    expect(put!.body).toEqual({
      update_mask: ["label", "quorum", "capacity", "position_labels", "holds", "accepted_standards", "accepted_types", "pinned_products"],
      holds: "components",
      accepted_standards: [],
      quorum: 3,
      label: "Room camera",
      accepted_types: ["video-bar"],
      pinned_products: [],
      position_labels: [],
    });
  });

  it("edits a slot in place, replacing the typed-slot sets wholesale", async () => {
    let put: Req | undefined;
    const { getByLabelText } = await mount({
      routes: {
        [`PATCH ${SLOT}`]: (req: Req) => {
          put = req;
          return { name: "main-display", label: "Main display", quorum: 2, accepted_types: ["display"] };
        },
      },
    });
    fireEvent.click(getByLabelText("Edit main-display"));
    const quorum = getByLabelText("Quorum for main-display") as HTMLInputElement;
    expect(quorum.value).toBe("1"); // seeded from the declaration
    fireEvent.input(quorum, { target: { value: "2" } });
    // Drop the pinned product: the write carries the whole set, not a delta.
    fireEvent.click(getByLabelText("Stop pinning samsung-qm55"));
    fireEvent.click(getByLabelText("Save main-display"));

    await waitFor(() => expect(put).toBeTruthy());
    expect(put!.path).toBe("/standards/local/meeting-room/slots/main-display");
    expect(put!.body).toEqual({
      update_mask: ["quorum", "accepted_types", "pinned_products"],
      allow_missing: false,
      quorum: 2,
      accepted_types: ["display"],
      pinned_products: [],
    });
  });

  // Quorum 0 makes a slot optional (#3697): the form accepts it, says what it
  // means, and writes it as the slot's quorum.
  it("accepts a quorum of 0, says the slot is then optional, and writes it", async () => {
    let put: Req | undefined;
    const { getByLabelText, getByTestId, queryByTestId } = await mount({
      routes: {
        [`PATCH ${SLOT}`]: (req: Req) => {
          put = req;
          return { name: "table-mic", label: "Table microphone", quorum: 0 };
        },
      },
    });
    fireEvent.click(getByLabelText("Edit table-mic"));
    expect(queryByTestId("slot-optional-hint")).toBeNull();
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: "0" } });
    expect(getByTestId("slot-optional-hint").textContent).toContain("Optional");
    fireEvent.click(getByLabelText("Save table-mic"));

    await waitFor(() => expect(put).toBeTruthy());
    expect((put!.body as { quorum: number }).quorum).toBe(0);
  });

  it("shows a slot with a quorum of 0 as Optional, not as Quorum 0", async () => {
    const { getByText, queryByText } = await mount({ rows: [{ ...declared[0], quorum: 0 }] });
    await waitFor(() => expect(getByText("Optional")).toBeTruthy());
    expect(queryByText("Quorum 0")).toBeNull();
  });

  it("refuses a negative quorum, before writing", async () => {
    let put: Req | undefined;
    const { getByLabelText, getByRole } = await mount({ routes: { [`PATCH ${SLOT}`]: (req: Req) => { put = req; return {}; } } });
    fireEvent.click(getByLabelText("Edit table-mic"));
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: "-1" } });
    fireEvent.click(getByLabelText("Save table-mic"));
    expect(getByRole("alert").textContent).toContain("whole number");
    expect(put).toBeUndefined();
  });

  it("refuses a quorum that is not a whole number of components, before writing", async () => {
    let put: Req | undefined;
    const { getByLabelText, getByRole } = await mount({
      routes: {
        [`PATCH ${SLOT}`]: (req: Req) => {
          put = req;
          return {};
        },
      },
    });
    fireEvent.click(getByLabelText("Edit table-mic"));
    fireEvent.input(getByLabelText("Quorum for table-mic"), { target: { value: "1.5" } });
    fireEvent.click(getByLabelText("Save table-mic"));

    expect(getByRole("alert").textContent).toContain("whole number");
    expect(put).toBeUndefined();
  });

  it("withdraws a slot after confirmation, calling DELETE", async () => {
    const confirmSpy = answerConfirms(true);
    let del: Req | undefined;
    const { getByLabelText } = await mount({
      routes: {
        [`DELETE ${SLOT}`]: (req: Req) => {
          del = req;
          return reply(null, 204);
        },
      },
    });
    fireEvent.click(getByLabelText("Withdraw table-mic"));

    await waitFor(() => expect(del).toBeTruthy());
    // The confirm says what withdrawing costs: conforming systems lose the slot.
    expect(confirmSpy.mock.calls[0][0]).toContain("conforming system");
    expect(del!.path).toBe("/standards/local/meeting-room/slots/table-mic");
  });

  it("renders an official standard's slots read-only", async () => {
    const { getByText, queryByLabelText } = await mount({ namespace: "builtin", official: true });
    expect(getByText("table-mic")).toBeTruthy(); // the list still renders
    expect(getByText("official slots, read-only")).toBeTruthy();
    expect(queryByLabelText("Slot name")).toBeNull();
    expect(queryByLabelText("Edit table-mic")).toBeNull();
    expect(queryByLabelText("Withdraw table-mic")).toBeNull();
  });

  it("hides the write controls from a user without standard:update", async () => {
    const { getByText, queryByLabelText } = await mount({ me: reader });
    expect(getByText("table-mic")).toBeTruthy();
    expect(queryByLabelText("Slot name")).toBeNull();
    expect(queryByLabelText("Edit table-mic")).toBeNull();
    expect(queryByLabelText("Withdraw table-mic")).toBeNull();
  });

  it("shows the empty state when a standard declares no slots", async () => {
    const { getByText } = await mount({ rows: [] });
    expect(getByText("This standard declares no slots.")).toBeTruthy();
  });

  // The blade model (#621): outside blade edit mode the panel is facts alone,
  // whatever the caller may do; the pencil is the one route to the controls.
  it("renders the slots as facts alone while the blade is in read mode", async () => {
    const { getByText, queryByLabelText } = await mount({ editing: false });
    expect(getByText("table-mic")).toBeTruthy();
    expect(getByText("Quorum 2")).toBeTruthy();
    expect(queryByLabelText("Slot name")).toBeNull();
    expect(queryByLabelText("Edit table-mic")).toBeNull();
    expect(queryByLabelText("Withdraw table-mic")).toBeNull();
  });
});


// Symmetric with ContractEditor: leaving blade edit mode discards the open
// slot drafts, so nothing resurrects on the next pencil press (#621's review).
describe("SlotEditor drafts die with the edit session", () => {
  it("closes an open slot edit when edit mode ends and stays closed on re-entry", async () => {
    const { edit, getByLabelText, queryByLabelText } = await mount();
    fireEvent.click(getByLabelText("Edit main-display"));
    expect(queryByLabelText("Name for main-display")).toBeTruthy();
    edit.cancel();
    await Promise.resolve();
    expect(queryByLabelText("Name for main-display")).toBeNull();
    edit.begin();
    await Promise.resolve();
    expect(queryByLabelText("Name for main-display")).toBeNull();
  });
});

// A slot holds components or child systems (#3645), and the two take
// different guards: component types and products, or standards.
describe("a slot that holds systems", () => {
  const captured = () => {
    const seen: Req[] = [];
    return { seen, routes: { [`PATCH ${SLOT}`]: (req: Req) => { seen.push(req); return { ...childSlot }; } } as Table };
  };
  type Body = { holds: string; accepted_standards: string[]; accepted_types: string[]; pinned_products: string[]; update_mask: string[] };

  it("says what it holds and which standards it accepts, and nothing about component types", async () => {
    const { getByText } = await mount({ rows: [childSlot], editing: false });
    const row = slotRow(getByText("half"));
    expect(within(row).getByText("holds systems")).toBeTruthy();
    expect(within(row).getByRole("link", { name: "Divisible half" })).toBeTruthy();
    expect(within(row).queryByText("any type")).toBeNull();
  });

  it("sends only the quorum of a slot that holds systems, so what it holds is left as it is", async () => {
    const { seen, routes } = captured();
    const { getByLabelText } = await mount({ rows: [childSlot], routes });
    fireEvent.click(getByLabelText("Edit half"));
    fireEvent.input(getByLabelText("Quorum for half"), { target: { value: "1" } });
    fireEvent.click(getByLabelText("Save half"));
    await waitFor(() => expect(seen).toHaveLength(1));
    expect(seen[0].body).toEqual({ update_mask: ["quorum"], allow_missing: false, quorum: 1 });
  });

  it("offers standards and no component controls while it holds systems", async () => {
    const { getByLabelText, queryByLabelText } = await mount({ rows: [childSlot] });
    fireEvent.click(getByLabelText("Edit half"));
    expect(getByLabelText("Accept a standard…")).toBeTruthy();
    expect(queryByLabelText("Accept a component type…")).toBeNull();
    expect(queryByLabelText("Pin a product…")).toBeNull();
  });

  it("switching a slot to systems drops its component types and products, which the server refuses there", async () => {
    const { seen, routes } = captured();
    const { getByLabelText, findByLabelText, getByRole } = await mount({ routes });
    fireEvent.click(getByLabelText("Edit main-display"));
    fireEvent.click(within(getByRole("radiogroup", { name: "What main-display holds" })).getByRole("radio", { name: "Systems" }));
    fireEvent.change(await findByLabelText("Accept a standard…"), { target: { value: "huddle" } });
    fireEvent.click(getByLabelText("Save main-display"));
    await waitFor(() => expect(seen).toHaveLength(1));
    const body = seen[0].body as Body;
    expect(body.holds).toBe("systems");
    expect(body.update_mask).toEqual(["holds", "accepted_standards", "accepted_types", "pinned_products"]);
    expect(body.accepted_standards).toEqual(["huddle"]);
    expect(body.accepted_types).toEqual([]);
    expect(body.pinned_products).toEqual([]);
  });

  it("shows the server's refusal to change what a filled slot holds", async () => {
    const { getByLabelText, getByRole } = await mount({
      rows: [childSlot],
      routes: { [`PATCH ${SLOT}`]: () => reply({ status: 409, detail: "the slot has members; unassign them before changing what it holds" }, 409) },
    });
    fireEvent.click(getByLabelText("Edit half"));
    fireEvent.click(within(getByRole("radiogroup", { name: "What half holds" })).getByRole("radio", { name: "Components" }));
    await waitFor(() => expect(getByLabelText("Accept a component type…")).toBeTruthy());
    fireEvent.click(getByLabelText("Save half"));
    await waitFor(() => expect(getByRole("alert").textContent).toBe("the slot has members; unassign them before changing what it holds"));
  });
});

// Two people have the standard open (#4208). This page is the older one, so what
// it sends is all it may write.
describe("SlotEditor saves only what changed", () => {
  const slot = { name: "table-mic", label: "Table microphone", quorum: 2 };
  const capture = (answer: (n: number) => unknown = () => slot) => {
    const seen: Req[] = [];
    return { seen, routes: { [`PATCH ${SLOT}`]: (req: Req) => { seen.push(req); return answer(seen.length); } } as Table };
  };
  const open = async (routes: Table, rows: DeclaredSlot[] = declared, name = "table-mic") => {
    const r = await mount({ routes, rows });
    fireEvent.click(r.getByLabelText(`Edit ${name}`));
    return r;
  };
  const rename = (r: Awaited<ReturnType<typeof open>>, to: string) => fireEvent.input(r.getByLabelText("Name for table-mic"), { target: { value: to } });

  it("sends a changed name alone, not the quorum the page opened with", async () => {
    const { seen, routes } = capture();
    const r = await open(routes);
    rename(r, "Ceiling mic");
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(1));
    expect(seen[0].body).toEqual({ update_mask: ["label"], allow_missing: false, label: "Ceiling mic" });
  });

  it("sends nothing, and closes, when nothing changed", async () => {
    const { seen, routes } = capture();
    const r = await open(routes);
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(r.queryByLabelText("Save table-mic")).toBeNull());
    expect(seen).toHaveLength(0);
  });

  it("clears a capacity by naming it with no value", async () => {
    const { seen, routes } = capture();
    const r = await open(routes, [{ ...declared[0], capacity: 4 }]);
    fireEvent.input(r.getByLabelText("Capacity for table-mic"), { target: { value: "" } });
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(1));
    expect(seen[0].body).toEqual({ update_mask: ["capacity"], allow_missing: false });
  });

  it("counts a change of order alone as a change", async () => {
    const { seen, routes } = capture();
    const r = await open(routes, [{ ...declared[0], position_labels: ["left", "right"] }]);
    fireEvent.click(r.getByLabelText("Remove position label left"));
    const add = r.getByLabelText("Label a position, e.g. Left channel…");
    fireEvent.input(add, { target: { value: "left" } });
    fireEvent.keyDown(add, { key: "Enter" });
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(1));
    expect(seen[0].body).toEqual({ update_mask: ["position_labels"], allow_missing: false, position_labels: ["right", "left"] });
  });

  it("sends the same change again after a refusal, and no more", async () => {
    const { seen, routes } = capture((n) => (n === 1 ? reply({ status: 409, detail: "no" }, 409) : slot));
    const r = await open(routes);
    rename(r, "Ceiling mic");
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("no"));
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(2));
    expect(seen[1].body).toEqual(seen[0].body);
  });

  it("keeps what is typed during a save, and sends only that next", async () => {
    let land!: () => void;
    const gate = new Promise<void>((done) => (land = done));
    const { seen, routes } = capture((n) => (n === 1 ? gate.then(() => slot) : slot));
    const r = await open(routes);
    rename(r, "Ceiling mic");
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(1));
    fireEvent.input(r.getByLabelText("Quorum for table-mic"), { target: { value: "3" } });
    land();
    await waitFor(() => expect(r.getByLabelText("Save table-mic").getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(2));
    expect(seen[1].body).toEqual({ update_mask: ["quorum"], allow_missing: false, quorum: 3 });
  });

  it("leaves another slot's form open when an earlier save lands", async () => {
    let land!: () => void;
    const gate = new Promise<void>((done) => (land = done));
    const { seen, routes } = capture(() => gate.then(() => slot));
    const r = await open(routes);
    rename(r, "Ceiling mic");
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(seen).toHaveLength(1));
    fireEvent.click(r.getByLabelText("Cancel slot edit"));
    fireEvent.click(r.getByLabelText("Edit main-display"));
    land();
    await r.server.settle();
    expect(r.getByLabelText("Save main-display")).toBeTruthy();
  });
});

// Putting an old value back right after a save must be sent: the next form
// compares with what that save wrote, even while the page's re-read is slow, has
// failed, or the save is still out (#4208).
describe("SlotEditor knows what its own save wrote", () => {
  const written = { ...declared[0], label: "Mine" };
  const reReads = {
    "is slow": () => new Promise<never>(() => {}),
    "fails": () => reply({ status: 500, detail: "down" }, 500),
  };
  const openRow = (r: Awaited<ReturnType<typeof mount>>) => fireEvent.click(r.getByLabelText("Edit table-mic"));
  const input = (r: Awaited<ReturnType<typeof mount>>) => r.getByLabelText("Name for table-mic") as HTMLInputElement;
  const rename = (r: Awaited<ReturnType<typeof mount>>, to: string) => {
    fireEvent.input(input(r), { target: { value: to } });
    fireEvent.click(r.getByLabelText("Save table-mic"));
  };

  for (const [how, again] of Object.entries(reReads)) {
    it(`sends the old value put back when the re-read ${how}`, async () => {
      let reads = 0;
      const seen: Req[] = [];
      const r = await mount({
        routes: {
          "/standards/{namespace}/{id}/slots": () => (++reads === 1 ? { slots: declared } : again()),
          [`PATCH ${SLOT}`]: (req: Req) => { seen.push(req); return { ...written, ...(req.body as object) }; },
        },
      });
      openRow(r);
      rename(r, "Mine");
      await waitFor(() => expect(r.queryByLabelText("Save table-mic")).toBeNull());
      openRow(r);
      expect(input(r).value).toBe("Mine");
      rename(r, "Table microphone");
      await waitFor(() => expect(seen).toHaveLength(2));
      expect(seen[1].body).toEqual({ update_mask: ["label"], allow_missing: false, label: "Table microphone" });
      await waitFor(() => expect(r.queryByLabelText("Save table-mic")).toBeNull());
      openRow(r);
      expect(input(r).value).toBe("Table microphone");
    });
  }

  it("keeps what it wrote when a re-read sent before the save answers after it", async () => {
    let answerOld!: () => void;
    const old = new Promise<void>((done) => (answerOld = done));
    let reads = 0;
    const r = await mount({
      routes: {
        // The first save's re-read is held, and answers with the rows as they were.
        "/standards/{namespace}/{id}/slots": () => (++reads === 1 ? { slots: declared } : reads === 2 ? old.then(() => ({ slots: declared })) : new Promise<never>(() => {})),
        [`PATCH ${SLOT}`]: (req: Req) => ({ ...declared.find((d) => d.name === req.params.slot), ...(req.body as object) }),
      },
    });
    fireEvent.click(r.getByLabelText("Edit main-display"));
    fireEvent.input(r.getByLabelText("Name for main-display"), { target: { value: "Front" } });
    fireEvent.click(r.getByLabelText("Save main-display"));
    await waitFor(() => expect(reads).toBe(2));
    openRow(r);
    rename(r, "Mine");
    await waitFor(() => expect(reads).toBe(3));
    answerOld();
    await new Promise((done) => setTimeout(done, 20));
    openRow(r);
    expect(input(r).value).toBe("Mine");
  });

  it("does not open a form on a row whose save is still out", async () => {
    let land!: () => void;
    const gate = new Promise<void>((done) => (land = done));
    let reads = 0;
    const r = await mount({
      routes: {
        "/standards/{namespace}/{id}/slots": () => (++reads === 1 ? { slots: declared } : new Promise<never>(() => {})),
        [`PATCH ${SLOT}`]: () => gate.then(() => written),
      },
    });
    openRow(r);
    rename(r, "Mine");
    fireEvent.click(r.getByLabelText("Cancel slot edit"));
    expect(r.getByLabelText("Edit table-mic").getAttribute("aria-disabled")).toBe("true");
    land();
    await waitFor(() => expect(r.getByLabelText("Edit table-mic").getAttribute("aria-disabled")).toBeNull());
    openRow(r);
    expect(input(r).value).toBe("Mine");
  });

  it("reads the list again when the slot is not found, and still says why", async () => {
    let reads = 0;
    const r = await mount({
      routes: {
        "/standards/{namespace}/{id}/slots": () => ({ slots: ++reads === 1 ? declared : [declared[1]] }),
        [`PATCH ${SLOT}`]: () => reply({ status: 404, detail: "slot not found" }, 404),
      },
    });
    openRow(r);
    rename(r, "Mine");
    await waitFor(() => expect(r.queryByText("table-mic")).toBeNull());
    expect(r.getByRole("alert").textContent).toBe("table-mic: slot not found. What you typed was not saved.");
  });
});

// A row that is gone takes its form with it: a form left open comes back with
// the old typing when the row is declared again (#4208).
describe("SlotEditor closes a row that is gone", () => {
  async function setUp(patch: () => unknown = () => reply({ status: 404, detail: "slot not found" }, 404)) {
    answerConfirms(true);
    let now = declared;
    const r = await mount({
      routes: {
        "/standards/{namespace}/{id}/slots": () => ({ slots: now }),
        [`PATCH ${SLOT}`]: patch,
        [`DELETE ${SLOT}`]: () => reply(null, 204),
      },
    });
    const type = (v: string) => fireEvent.input(r.getByLabelText("Name for table-mic"), { target: { value: v } });
    // Withdrawing the other slot reads the list again, as any change does.
    const readAgain = async (rows: DeclaredSlot[]) => {
      now = rows;
      fireEvent.click(r.getByLabelText("Withdraw main-display"));
      await r.server.settle();
    };
    return { ...r, type, readAgain, rows: (next: DeclaredSlot[]) => (now = next) };
  }
  const back = [{ ...declared[0], label: "Fresh" }, declared[1]];

  it("stays closed when a slot that was not found is declared again, naming it once", async () => {
    const r = await setUp();
    fireEvent.click(r.getByLabelText("Edit table-mic"));
    r.type("Mine");
    r.rows([declared[1]]);
    fireEvent.click(r.getByLabelText("Save table-mic"));
    await waitFor(() => expect(r.queryByText("table-mic")).toBeNull());
    expect(r.getByRole("alert").textContent).toBe("table-mic: slot not found. What you typed was not saved.");
    await r.readAgain(back);
    await waitFor(() => expect(r.getByLabelText("Edit table-mic")).toBeTruthy());
    expect(r.queryByLabelText("Save table-mic")).toBeNull();
    // The withdraw was the next thing done on the list.
    expect(r.queryByRole("alert")).toBeNull();
  });

  it("closes the form, and says so, when a read shows the open slot is gone", async () => {
    const r = await setUp();
    fireEvent.click(r.getByLabelText("Edit table-mic"));
    r.type("Mine");
    await r.readAgain([declared[1]]);
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("table-mic: this slot was removed. What you typed was not saved."));
    await r.readAgain(back);
    await waitFor(() => expect(r.getByLabelText("Edit table-mic")).toBeTruthy());
    expect(r.queryByLabelText("Save table-mic")).toBeNull();
  });

  it("says nothing when the open slot that is gone had nothing typed", async () => {
    const r = await setUp();
    fireEvent.click(r.getByLabelText("Edit table-mic"));
    await r.readAgain([declared[1]]);
    await waitFor(() => expect(r.queryByText("table-mic")).toBeNull());
    expect(r.queryByRole("alert")).toBeNull();
  });

  it("says nothing when the person withdraws the slot they are editing", async () => {
    answerConfirms(true);
    let now = declared;
    const r = await mount({
      routes: {
        "/standards/{namespace}/{id}/slots": () => ({ slots: now }),
        [`DELETE ${SLOT}`]: () => ((now = [declared[1]]), reply(null, 204)),
      },
    });
    fireEvent.click(r.getByLabelText("Edit table-mic"));
    fireEvent.input(r.getByLabelText("Name for table-mic"), { target: { value: "Mine" } });
    fireEvent.click(r.getByLabelText("Withdraw table-mic"));
    await waitFor(() => expect(r.queryByText("table-mic")).toBeNull());
    await r.server.settle();
    expect(r.queryByRole("alert")).toBeNull();
  });
});

describe("SlotEditor: what the gone-row message may claim", () => {
  const gate = () => {
    let answer!: (v: unknown) => void;
    const held = new Promise<unknown>((r) => (answer = r));
    return { held, answer };
  };
  async function setUp(routes: { patch?: () => unknown; del?: () => unknown }) {
    answerConfirms(true);
    let now = declared;
    const r = await mount({
      routes: {
        "/standards/{namespace}/{id}/slots": () => ({ slots: now }),
        ...(routes.patch && { [`PATCH ${SLOT}`]: routes.patch }),
        ...(routes.del && { [`DELETE ${SLOT}`]: routes.del }),
      },
    });
    const type = () => {
      fireEvent.click(r.getByLabelText("Edit table-mic"));
      fireEvent.input(r.getByLabelText("Name for table-mic"), { target: { value: "Mine" } });
    };
    return {
      ...r,
      drop: () => (now = [declared[1]]),
      typeAndSave: () => (type(), fireEvent.click(r.getByLabelText("Save table-mic"))),
      typeAndWithdraw: () => (type(), fireEvent.click(r.getByLabelText("Withdraw table-mic"))),
    };
  }
  const removed = "table-mic: this slot was removed.";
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
    fireEvent.input(r.getByLabelText("Name for table-mic"), { target: { value: "8" } });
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
    await waitFor(() => expect(r.queryByLabelText("Name for table-mic")).toBeNull());
    expect(r.getByText(removed)).toBeTruthy();
    expect(r.queryByText(unsaved)).toBeNull();
  });
});
