import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen, waitFor, within } from "../testing/render";
import { DriverUsedBy, KeyUsedBy, ProductUsedBy, StandardUsedBy, VendorUsedBy } from "./CatalogUsage";
import { type Me } from "../lib/auth";
import { reply, serve, type Table } from "../testing/server";
import { uuidFor } from "../lib/testids";

// A "Used by" group counts only what the reader may read, so for one who may not
// read them all, a count of none is not known to be true.
const me = (fleet: string[]): Me => ({ user: { id: uuidFor("cu-user"), kind: "person" }, permissions: ["component:read", "system:read"], fleet_permissions: fleet, grants: [] });
const everything = ["component:read", "system:read"];

async function mount(who: Me, what: () => ReturnType<typeof ProductUsedBy>) {
  const server = serve({ "/auth/me": who, "/products": { products: [] }, "/components": { components: [], total: 0 }, "/systems": { systems: [], total: 0 } });
  render(what);
  await server.settle();
}
afterEach(() => vi.restoreAllMocks());

describe.each([
  ["components", "Components", () => <ProductUsedBy name="lyra-bar" />],
  ["systems", "Systems", () => <StandardUsedBy name="meeting-room" label="Meeting Room" />],
])("Used by, with no %s listed", (_what, label, view) => {
  it("says None to a reader of them all", async () => {
    await mount(me(everything), view);
    expect(screen.getByText(label)).toBeInTheDocument();
    expect(screen.getByText("None")).toBeInTheDocument();
  });
  it("says nothing to a reader who may not read them all", async () => {
    await mount(me([]), view);
    expect(screen.queryByText(label)).toBeNull();
    expect(screen.queryByText("None")).toBeNull();
  });
});

// A read that failed has no count: 0 and None would say nothing uses the item (#4104).
describe("Used by, when a count could not be read", () => {
  const down = () => reply({ status: 502, title: "Bad Gateway" }, 502);
  async function mountDown(view: () => ReturnType<typeof ProductUsedBy>, broken: Table) {
    const server = serve({
      "/auth/me": me(everything), "/products": { products: [] }, "/drivers": { drivers: [] },
      "/components": { components: [], total: 0 }, "/systems": { systems: [], total: 0 }, ...broken,
    });
    render(view);
    await server.settle();
  }

  it.each([
    ["the component count", "used-by-components", "/components", () => <ProductUsedBy name="lyra-bar" />],
    ["the system count", "used-by-systems", "/systems", () => <StandardUsedBy name="meeting-room" label="Meeting Room" />],
    ["the product list", "used-by-products", "/products", () => <VendorUsedBy name="lyra" />],
    ["the driver list", "used-by-drivers-that-collect-it", "/drivers", () => <KeyUsedBy lane="metric" name="temp" />],
  ])("shows no count and no None for %s", async (_what, testid, path, view) => {
    await mountDown(view, { [path]: down });
    const group = await screen.findByTestId(testid);
    await waitFor(() => expect(group).toHaveTextContent("Could not be read."));
    expect(within(group).queryByTestId("used-by-count")).toBeNull();
    expect(within(group).queryByText("None")).toBeNull();
  });

  it("still counts the groups that did answer", async () => {
    await mountDown(() => <DriverUsedBy name="http" />, { "/components": down });
    await waitFor(() => expect(screen.getByTestId("used-by-components")).toHaveTextContent("Could not be read."));
    expect(within(screen.getByTestId("used-by-products")).getByTestId("used-by-count")).toHaveTextContent("0");
  });
});
