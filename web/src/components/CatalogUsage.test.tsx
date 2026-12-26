import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen } from "../testing/render";
import { ProductUsedBy, StandardUsedBy } from "./CatalogUsage";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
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
