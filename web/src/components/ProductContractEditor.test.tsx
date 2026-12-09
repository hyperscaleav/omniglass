import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ProductContractEditor from "./ProductContractEditor";
import { type ClassifierProperty } from "../lib/classifier_properties";
import { type PropertyRow } from "../lib/properties";
import { type Me } from "../lib/auth";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { answerConfirms } from "../lib/confirm.testkit";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The contract editor curates which catalog properties a product declares and what
// each defaults to. A fake API server answers the reads, and the
// PUT / DELETE writes a test drives. The mount hosts the
// editor inside a blade edit slot, as the product blade does: the controls are
// edit-state affordances (#621), so the default mount enters edit mode;
// `editing: false` witnesses the read state.
const contract: ClassifierProperty[] = [
  { property_type_name: "serial-number", property_type_id: "serial-number-id", required: true },
  { property_type_name: "firmware-version", property_type_id: "firmware-version-id", default_value: "1.4.2", required: false },
];

const catalog: PropertyRow[] = [
  { name: "serial-number", data_type: "string", label: "Serial number", namespace: "builtin", official: true },
  { name: "firmware-version", data_type: "string", label: "Firmware version", namespace: "builtin", official: true },
  { name: "port_count", data_type: "int", label: "Port count", namespace: "builtin", official: true },
];

const owner: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };
const reader: Me = { user: { id: "r", kind: "person" }, permissions: ["product:read"], grants: [] };

async function mount(opts: { me?: Me; official?: boolean; lines?: ClassifierProperty[]; editing?: boolean; routes?: Table } = {}) {
  const server = serve({
    "/products/{namespace}/{id}/properties": { properties: opts.lines ?? contract },
    "/property-types": { properties: catalog },
    "/auth/me": opts.me ?? owner,
    ...opts.routes,
  });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const edit = createEditSlot();
  if (opts.editing ?? true) edit.begin();
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <BladeEditContext.Provider value={edit}>
        <SignedIn>
          <ProductContractEditor namespace="local" productId="tsw-1070" official={opts.official ?? false} />
        </SignedIn>
      </BladeEditContext.Provider>
    </QueryClientProvider>
  ));
  await server.settle();
  return Object.assign(r, { server });
}

describe("ProductContractEditor", () => {
  it("lists each declared property with its default and required marker", async () => {
    const { getByText, getAllByText } = await mount();
    expect(getByText("Declared properties")).toBeTruthy();
    expect(getByText("serial-number")).toBeTruthy();
    expect(getByText("Serial number")).toBeTruthy();
    expect(getByText("firmware-version")).toBeTruthy();
    // The line with a default shows it; the line without reads "no default".
    expect(getByText("1.4.2")).toBeTruthy();
    expect(getByText("no default")).toBeTruthy();
    // serial-number is required, firmware-version is not.
    expect(getByText("required")).toBeTruthy();
    expect(getByText("optional")).toBeTruthy();
    expect(getAllByText("string").length).toBe(2); // the data_type badge per line
  });

  it("renders an official product's contract read-only (no declare, edit, or withdraw)", async () => {
    const { getByText, queryByLabelText } = await mount({ official: true });
    expect(getByText("serial-number")).toBeTruthy(); // the list still renders
    expect(getByText("official, read-only")).toBeTruthy();
    expect(queryByLabelText("Property to declare")).toBeNull();
    expect(queryByLabelText("Edit serial-number")).toBeNull();
    expect(queryByLabelText("Withdraw serial-number")).toBeNull();
  });

  it("hides the write controls from a user without product:update", async () => {
    const { getByText, queryByLabelText } = await mount({ me: reader });
    expect(getByText("serial-number")).toBeTruthy();
    expect(queryByLabelText("Property to declare")).toBeNull();
    expect(queryByLabelText("Edit serial-number")).toBeNull();
    expect(queryByLabelText("Withdraw serial-number")).toBeNull();
  });

  it("declares a picked catalog property, PUTting the default and required flag", async () => {
    const { getByLabelText, server } = await mount({
      routes: { "PUT /products/{namespace}/{id}/properties/{pns}/{name}": { property_type_name: "port_count", property_type_id: "port_count-id", default_value: 8, required: true } },
    });
    // Only the properties NOT already declared are offered.
    const picker = getByLabelText("Property to declare") as HTMLSelectElement;
    expect(Array.from(picker.options).map((o) => o.value)).toEqual(["", "port_count"]);

    fireEvent.change(picker, { target: { value: "port_count" } });
    fireEvent.input(getByLabelText("Default for the new property"), { target: { value: "8" } });
    fireEvent.click(getByLabelText("Declare property"));

    await waitFor(() => expect(server.callsTo("PUT", "/products/local/tsw-1070/properties/builtin/port_count")).toHaveLength(1));
  });

  it("edits a line in place, PUTting the revised default", async () => {
    const { getByLabelText, server } = await mount({
      routes: { "PUT /products/{namespace}/{id}/properties/{pns}/{name}": { property_type_name: "firmware-version", property_type_id: "firmware-version-id", default_value: "2.0.0", required: false } },
    });
    fireEvent.click(getByLabelText("Edit firmware-version"));
    const input = getByLabelText("Default for firmware-version") as HTMLInputElement;
    expect(input.value).toBe("1.4.2"); // seeded from the declared default
    fireEvent.input(input, { target: { value: "2.0.0" } });
    fireEvent.click(getByLabelText("Save firmware-version"));

    await waitFor(() => expect(server.callsTo("PUT", "/products/local/tsw-1070/properties/builtin/firmware-version")).toHaveLength(1));
  });

  it("withdraws a line after confirmation, calling DELETE", async () => {
    const confirmSpy = answerConfirms(true);
    const { getByLabelText, server } = await mount({
      routes: { "DELETE /products/{namespace}/{id}/properties/{pns}/{name}": () => reply(null, 204) },
    });
    fireEvent.click(getByLabelText("Withdraw serial-number"));

    await waitFor(() => {
      expect(confirmSpy).toHaveBeenCalled();
      expect(server.callsTo("DELETE", "/products/local/tsw-1070/properties/builtin/serial-number")).toHaveLength(1);
    });
  });

  it("shows the empty state when a product declares nothing", async () => {
    const { getByText } = await mount({ lines: [] });
    expect(getByText("This product declares no properties.")).toBeTruthy();
  });

  // The blade model (#621): outside blade edit mode the panel is facts alone,
  // whatever the caller may do; the pencil is the one route to the controls.
  it("renders the contract as facts alone while the blade is in read mode", async () => {
    const { getByText, queryByLabelText } = await mount({ editing: false });
    expect(getByText("serial-number")).toBeTruthy();
    expect(getByText("1.4.2")).toBeTruthy();
    expect(queryByLabelText("Property to declare")).toBeNull();
    expect(queryByLabelText("Edit serial-number")).toBeNull();
    expect(queryByLabelText("Withdraw serial-number")).toBeNull();
  });
});
