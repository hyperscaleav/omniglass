import { describe, it, expect, afterEach, vi } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { Router, Route } from "@solidjs/router";
import Properties from "./Properties";
import { type PropertyRow } from "../lib/properties";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// The Properties page is a single FlatList over the /property-types catalog: the
// categorical lane of the signal catalog (its numeric twin is the Metrics page).
// Official properties are read-only; a custom property is writable
// only when the caller holds property_type:create / property_type:update, the
// resource the API stamps. A fake API server answers the reads.
const seed: PropertyRow[] = [
  { name: "serial-number", data_type: "string", label: "Serial number", namespace: "builtin", official: true },
  { name: "interface-reachable", data_type: "string", label: "Interface Reachable", namespace: "builtin", official: true },
  { name: "rack-unit", written_by: { rule: "rack-unit-calc", rule_id: "11111111-1111-7111-8111-111111111111" }, data_type: "string", label: "Rack unit", namespace: "local", official: false },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };
// A role-scoped user holding exactly what the API stamps (property_type),
// no wildcard. This is the caller the "property" gate string broke for (#592):
// the server honored property_type:create while the console, checking
// "property", hid the affordances.
const cataloger: Me = {
  user: { id: "u-cat", kind: "person" },
  person: { username: "cataloger" },
  permissions: ["property_type:create", "property_type:update", "property_type:delete"],
  grants: [],
};

const asides = () => document.querySelectorAll("aside[data-blade]");

async function mount(me: Me = admin) {
  const server = serve({
    "/property-types": { properties: seed },
    "/auth/me": me,
    "/products": { products: [] },
    "/drivers": { drivers: [] },
    "/event-rules": { event_rules: [] },
    "/calc-rules": { calc_rules: [] },
    "/system-calc-rules": { calc_rules: [] },
  });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <SignedIn><Router><Route path="*" component={Properties} /></Router></SignedIn>
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("Properties page", () => {
  afterEach(() => vi.restoreAllMocks());

  // A property a calc rule writes names its rule, linked by id, in the list and
  // on its blade (#1019).
  it("names the calc rule that writes a property", async () => {
    await mount();
    const row = screen.getByText("rack-unit").closest("tr")!;
    const link = within(row).getByRole("link", { name: "rack-unit-calc" });
    expect(link.getAttribute("href")).toContain("/calc-rules?open=11111111-1111-7111-8111-111111111111");
    fireEvent.click(screen.getByText("rack-unit"));
    const blade = await waitFor(() => {
      const el = document.querySelectorAll("aside[data-blade]")[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(within(blade).getByText(/Written by calc rule/)).toBeTruthy();
    expect(within(blade).getByRole("link", { name: "rack-unit-calc" })).toBeTruthy();
  });

  it("lists the seeded properties", async () => {
    await mount();
    expect(screen.getByText("serial-number")).toBeTruthy();
    expect(screen.getByText("interface-reachable")).toBeTruthy();
    expect(screen.getByText("rack-unit")).toBeTruthy();
  });

  it("renders the label and the name in one identity cell, not two columns", async () => {
    await mount();
    // A dotted keyspace name is validated differently from a kebab one, not a
    // different concept, so the header is the one word every list uses; what changes
    // is that the label now sits above the name in the same cell.
    const cell = screen.getByText("serial-number").closest("td");
    expect(cell?.textContent).toContain("Serial number");
    expect(screen.getByRole("columnheader", { name: "Name" })).toBeTruthy();
    expect(screen.queryByRole("columnheader", { name: "Label" })).toBeNull();
  });

  it("shows New property for a caller holding property:create", async () => {
    await mount(admin);
    expect(screen.getByText("New property")).toBeTruthy();
  });

  it("hides New property from a read-only viewer", async () => {
    await mount(viewer);
    expect(screen.queryByText("New property")).toBeNull();
  });

  // The authz-string regressions (#592): the API stamps property_type, so a
  // role-scoped user holding exactly that must see the same affordances a
  // wildcard admin does. These failed while the page gated on "property".
  it("shows New property under the exact resource the API stamps (property_type)", async () => {
    await mount(cataloger);
    expect(screen.getByText("New property")).toBeTruthy();
  });

  it("lets a role-scoped property_type user edit a custom row", async () => {
    await mount(cataloger);
    fireEvent.click(screen.getByText("Rack unit"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(within(blade).getByLabelText("Edit")).toBeTruthy();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByRole("button", { name: /delete/i })).toBeTruthy();
  });
});
