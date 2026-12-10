import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, within } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import type { JSX } from "@solidjs/web";
import PropertiesPanel, { propertyResolutionBlade, ownerPropertyBladeId } from "./PropertiesPanel";
import { type EffectiveProperty, type PropertyOwnerKind } from "../lib/owner_properties";
import { createEditSlot, type BladeEdit } from "../lib/blades";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";

// One panel serves the three owner arcs. The component arc is pinned by
// PropertiesPanel.test.tsx (the regression check); these cover the seam itself for
// the system and location arcs: the owner kind picks the API route, the
// authorization resource, and the copy, and the resolution blade re-resolves the
// owner from the blade id alone. The fake server answers the rows and the set /
// clear writes.
const seed: EffectiveProperty[] = [
  // On contract, not overridden: the contract default is what applies.
  { property_type_name: "seat_count", property_type_id: "seat_count-id", label: "Seat count", data_type: "int", required: false, is_set: false, from_contract: true, default_value: 12, value: 12 },
  // On contract, overridden: the owner's value wins over the default.
  { property_type_name: "site.timezone", property_type_id: "site.timezone-id", label: "Time zone", data_type: "string", required: false, is_set: true, from_contract: true, default_value: "UTC", set_value: "America/Denver", value: "America/Denver", value_id: "v-tz" },
  // Off contract: set directly on this owner, declared by no classifier.
  { property_type_name: "site.note", property_type_id: "site.note-id", label: "Note", data_type: "string", required: false, is_set: true, from_contract: false, set_value: "leased", value: "leased", value_id: "v-note" },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

// What the API answers for a system's and a location's effective properties.
function api(rows: EffectiveProperty[], me: Me = owner) {
  return serve({
    "/auth/me": me,
    "/systems/{name}/properties": { properties: rows },
    "/locations/{name}/properties": { properties: rows },
    "PUT /systems/{name}/properties/{property}": { property_type_name: "x", property_type_id: "x-id", value: null, value_id: "v" },
    "PUT /locations/{name}/properties/{property}": { property_type_name: "x", property_type_id: "x-id", value: null, value_id: "v" },
    "DELETE /systems/{name}/properties/{property}": () => new Response(null, { status: 204 }),
  });
}

const client = () => new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });

async function mount(kind: PropertyOwnerKind, name: string, edit?: BladeEdit, rows: EffectiveProperty[] = seed) {
  const server = api(rows);
  const panel = () =>
    kind === "system" ? <PropertiesPanel system={name} edit={edit} /> : <PropertiesPanel location={name} edit={edit} />;
  const qc = client();
  const r = render(() => <QueryClientProvider client={qc}>{panel()}</QueryClientProvider>);
  await server.settle();
  return { ...r, server };
}

// The edit cell wraps the label row and the input below it.
const editCell = (label: HTMLElement) => (label.closest("div") as HTMLElement).parentElement as HTMLElement;

describe("PropertiesPanel on a system", () => {
  afterEach(() => vi.restoreAllMocks());

  it("names the standard as the contract that declares the rows", async () => {
    const { getByText, getByRole } = await mount("system", "boardroom");
    expect(getByText("the standard contract, resolved")).toBeTruthy();
    const offContract = getByRole("group", { name: /off contract/i });
    expect(within(offContract).getByText("Note")).toBeTruthy();
    expect(getByText("set on this system, not declared by its standard")).toBeTruthy();
  });

  // A system whose standard simply declares no properties resolves empty too, so
  // the empty state must not claim the system conforms to no standard: that would
  // state something false on a system that plainly shows its standard above.
  it("explains where properties come from when nothing resolves, without claiming why", async () => {
    const { getByText, queryByText } = await mount("system", "boardroom", undefined, []);
    expect(getByText(/come from the standard it conforms to/i)).toBeTruthy();
    expect(queryByText(/conforms to no standard/i)).toBeNull();
  });

  it("writes an override and a clear to the system's own property routes on Save", async () => {
    const edit = createEditSlot();
    const { getByText, server } = await mount("system", "boardroom", edit);
    edit.begin();

    const seats = editCell(getByText("Seat count"));
    fireEvent.click(within(seats).getByRole("checkbox")); // Override on
    fireEvent.input(within(seats).getByRole("spinbutton"), { target: { value: "8" } });

    const tz = editCell(getByText("Time zone"));
    fireEvent.click(within(tz).getByRole("checkbox")); // Override off: back to the default

    await edit.save();

    const puts = server.calls.filter((c) => c.method === "PUT");
    expect(puts.length).toBe(1); // untouched rows are not rewritten
    expect(puts[0].path).toBe("/systems/boardroom/properties/seat_count");
    expect(puts[0].body).toEqual({ value: 8 }); // coerced to its data_type

    const deletes = server.calls.filter((c) => c.method === "DELETE");
    expect(deletes.length).toBe(1);
    expect(deletes[0].path).toBe("/systems/boardroom/properties/site.timezone");
  });
});

describe("PropertiesPanel on a location", () => {
  afterEach(() => vi.restoreAllMocks());

  it("names the location type as the contract that declares the rows", async () => {
    const { getByText } = await mount("location", "hq");
    expect(getByText("the location type contract, resolved")).toBeTruthy();
    expect(getByText("set on this location, not declared by its location type")).toBeTruthy();
  });

  it("writes an override to the location's own property route on Save", async () => {
    const edit = createEditSlot();
    const { getByText, server } = await mount("location", "hq", edit);
    edit.begin();

    const seats = editCell(getByText("Seat count"));
    fireEvent.click(within(seats).getByRole("checkbox"));
    fireEvent.input(within(seats).getByRole("spinbutton"), { target: { value: "20" } });

    await edit.save();

    const puts = server.calls.filter((c) => c.method === "PUT");
    expect(puts.length).toBe(1);
    expect(puts[0].path).toBe("/locations/hq/properties/seat_count");
  });

  // The panel is one component, so an owner that cannot be updated gets no input:
  // the write permission is the owner's own resource, resolved per kind.
  it("keeps the rows read-only for a caller without the owner's update permission", async () => {
    const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["*:read"], grants: [] };
    const server = api(seed, reader);
    const edit = createEditSlot();
    const qc = client();
    const { queryAllByRole } = render(() => (
      <QueryClientProvider client={qc}>
        <PropertiesPanel location="hq" edit={edit} />
      </QueryClientProvider>
    ));
    await server.settle();
    edit.begin();
    expect(queryAllByRole("checkbox").length).toBe(0);
  });
});

// The drill-in re-resolves the property from the blade id (owner kind, owner name,
// property name), so a system's blade reads the system's cache and speaks system
// language, never the component's.
const Body = propertyResolutionBlade.Body;

async function withCache(ui: () => JSX.Element) {
  const server = api(seed);
  const qc = client();
  const r = render(() => <QueryClientProvider client={qc}>{ui()}</QueryClientProvider>);
  await server.settle();
  return r;
}

const chainRow = (badge: HTMLElement) => badge.closest("div") as HTMLElement;

describe("propertyResolutionBlade across owners", () => {
  it("shadows the standard's default once the system overrides it", async () => {
    const id = ownerPropertyBladeId({ kind: "system", name: "boardroom" }, "site.timezone");
    const { getByText } = await withCache(() => <Body id={id} />);
    const def = getByText("contract default");
    expect(chainRow(def).querySelector(".line-through")).toBeTruthy();
    expect(chainRow(def).textContent).toContain("UTC");

    const self = getByText("this system");
    expect(self.className).toContain("badge-primary");
    expect(chainRow(self).textContent).toContain("America/Denver");
  });

  it("an off-contract property on a location says the location type declares nothing", async () => {
    const id = ownerPropertyBladeId({ kind: "location", name: "hq" }, "site.note");
    const { getByText } = await withCache(() => <Body id={id} />);
    expect(getByText("off contract")).toBeTruthy();
    expect(getByText("the location type does not declare this property")).toBeTruthy();
    expect(getByText(/removes the value from the location/)).toBeTruthy();
    expect(getByText("this location")).toBeTruthy();
  });
});
