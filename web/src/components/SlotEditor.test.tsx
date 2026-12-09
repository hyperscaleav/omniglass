import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor, within } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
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
  { name: "table-mic", label: "Table microphone", quorum: 2, accepted_types: ["video-bar"], pinned_products: [], position_labels: [], impact: "degraded" },
  { name: "main-display", label: "Main display", quorum: 1, accepted_types: ["display"], pinned_products: ["samsung-qm55"], position_labels: [], impact: "outage" },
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

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };
// A reader of everything: it can see the declarations but never write one.
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["*:read"], grants: [] };

const SLOT = "/standards/{namespace}/{id}/slots/{slot}";

async function mount(opts: { me?: Me; namespace?: string; official?: boolean; rows?: DeclaredSlot[]; editing?: boolean; routes?: Table } = {}) {
  const server = serve({
    "/standards/{namespace}/{id}/slots": { slots: opts.rows ?? declared },
    "/component-types": { component_types: typeCatalog },
    "/products": { products: productCatalog },
    "/auth/me": opts.me ?? owner,
    ...opts.routes,
  });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const edit = createEditSlot();
  if (opts.editing ?? true) edit.begin();
  const result = render(() => (
    <QueryClientProvider client={qc}>
      <BladeEditContext.Provider value={edit}>
        <SignedIn>
          <SlotEditor namespace={opts.namespace ?? "local"} id="meeting-room" official={opts.official ?? false} />
        </SignedIn>
      </BladeEditContext.Provider>
    </QueryClientProvider>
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
    expect(within(row).getByText("2 wanted")).toBeTruthy();
    // The accepted type links to its own drawer, reading as the catalog row does.
    expect(within(row).getByRole("link", { name: "Video Bar" }).getAttribute("href")).toBe("/component-types?open=video-bar");
  });

  it("lists the slots in the standard's declared order, as the API serves them, not by name", async () => {
    const { getByText } = await mount();
    const table = getByText("table-mic");
    const main = getByText("main-display");
    expect(table.compareDocumentPosition(main) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // The editor owns a fixed set of fields and sends them all, so its save has
  // to name them all in the mask: without one, a field the operator EMPTIED
  // (the last pinned product, a capacity, the labels) arrives as an empty
  // value, which the API reads as "unchanged", and the removal is silently
  // dropped. The mask must stop at what the editor owns: alternate has no
  // control here (#640 gave it a read, not an editor), so naming it would clear
  // a slot's alternate on an unrelated edit, the exact #626 defect.
  it("names every field it owns in the update mask, and nothing it does not", async () => {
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
    // Empty the pinned set: the operator's removal is the case that needs the
    // mask to survive the round trip.
    fireEvent.click(getByLabelText("Stop pinning samsung-qm55"));
    fireEvent.click(getByLabelText("Save main-display"));

    await waitFor(() => expect(patch).toBeTruthy());
    const body = patch!.body as { update_mask: string[]; pinned_products: string[] };
    expect([...body.update_mask].sort()).toEqual([
      "accepted_types", "capacity", "impact", "label", "pinned_products", "position_labels", "quorum",
    ]);
    expect(body.pinned_products).toEqual([]);
  });

  it("declares a slot, patching its name, label, quorum, and typed-slot guard", async () => {
    let put: Req | undefined;
    const { getByLabelText } = await mount({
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
    fireEvent.change(getByLabelText("Accept a component type…"), { target: { value: "video-bar" } });
    fireEvent.click(getByLabelText("Declare slot"));

    await waitFor(() => expect(put).toBeTruthy());
    expect(put!.path).toBe("/standards/local/meeting-room/slots/camera");
    expect(put!.body).toEqual({
      update_mask: ["label", "quorum", "capacity", "position_labels", "accepted_types", "pinned_products", "impact"],
      quorum: 3,
      label: "Room camera",
      accepted_types: ["video-bar"],
      pinned_products: [],
      impact: "degraded",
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
      update_mask: ["label", "quorum", "capacity", "position_labels", "accepted_types", "pinned_products", "impact"],
      quorum: 2,
      label: "Main display",
      accepted_types: ["display"],
      pinned_products: [],
      impact: "outage", // main-display's declared impact, preserved
      position_labels: [],
    });
  });

  // Predates the epic (#626): buildSpec sent only quorum/display/typed-slot
  // fields, so the wholesale-replace PUT defaulted an omitted impact to
  // "degraded" server-side, silently downgrading an outage-impact slot on any
  // unrelated edit. See build-log.md.
  it("preserves a slot's impact when only its quorum changes", async () => {
    let put: Req | undefined;
    const { getByLabelText } = await mount({
      routes: {
        [`PATCH ${SLOT}`]: (req: Req) => {
          put = req;
          return { name: "main-display", label: "Main display", quorum: 2, accepted_types: ["display"], impact: "outage" };
        },
      },
    });
    fireEvent.click(getByLabelText("Edit main-display"));
    const quorum = getByLabelText("Quorum for main-display") as HTMLInputElement;
    fireEvent.input(quorum, { target: { value: "2" } });
    fireEvent.click(getByLabelText("Save main-display"));

    await waitFor(() => expect(put).toBeTruthy());
    const body = put!.body as { impact: string };
    expect(body.impact).toBe("outage"); // main-display's declared impact, untouched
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
    expect(getByText("2 wanted")).toBeTruthy();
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
