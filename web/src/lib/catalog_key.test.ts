import { describe, it, expect } from "vitest";
import { catalogAddress, findCatalogRow } from "./catalog_key";

// The console reads a catalog address the way the API reads a route's key pair
// (ADR-0318, #1434): ns/key is exactly that row, a bare key is a uuid or a name
// along the search path, the operator's local row before the platform's builtin one.
const rows = [
  { id: "00000000-0000-4000-8000-0000000000a1", namespace: "builtin", name: "temperature" },
  { id: "00000000-0000-4000-8000-0000000000a2", namespace: "local", name: "temperature" },
  { id: "00000000-0000-4000-8000-0000000000a3", namespace: "builtin", name: "rtt" },
  { id: "00000000-0000-4000-8000-0000000000a4", namespace: "acme", name: "fan" },
];

describe("catalogAddress", () => {
  it("renders namespace/key", () => {
    expect(catalogAddress({ namespace: "builtin", name: "rtt" })).toBe("builtin/rtt");
  });
});

describe("findCatalogRow", () => {
  it("reads ns/key in that namespace only, so a shadowed builtin row is reachable", () => {
    expect(findCatalogRow(rows, "builtin/temperature")?.id).toBe(rows[0].id);
    expect(findCatalogRow(rows, "local/temperature")?.id).toBe(rows[1].id);
    expect(findCatalogRow(rows, "local/rtt")).toBeUndefined();
  });

  it("takes a uuid as the key under its own namespace and no other", () => {
    expect(findCatalogRow(rows, `builtin/${rows[0].id}`)?.name).toBe("temperature");
    expect(findCatalogRow(rows, `local/${rows[0].id}`)).toBeUndefined();
  });

  it("reads a bare name along the search path, local before builtin", () => {
    expect(findCatalogRow(rows, "temperature")?.namespace).toBe("local");
    expect(findCatalogRow(rows, "rtt")?.namespace).toBe("builtin");
  });

  it("never reaches a row outside the search path by its bare name", () => {
    expect(findCatalogRow(rows, "fan")).toBeUndefined();
    expect(findCatalogRow(rows, "acme/fan")?.id).toBe(rows[3].id);
  });

  it("takes a bare uuid as that row, whatever its namespace", () => {
    expect(findCatalogRow(rows, rows[3].id)?.name).toBe("fan");
  });

  it("finds nothing in no rows or for no address", () => {
    expect(findCatalogRow(undefined, "builtin/rtt")).toBeUndefined();
    expect(findCatalogRow(rows, "")).toBeUndefined();
  });
});
