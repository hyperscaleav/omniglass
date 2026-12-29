import { describe, it, expect } from "vitest";
import { CATALOG_GROUPS, FORKABLE_LOCK, OFFICIAL_LOCK, entryActive, entryCount, entryHref, catalogLock, catalogOrigin, visibleGroups } from "./catalog";
import { routeTokens } from "./nav";

const entry = (header: string, label: string) =>
  CATALOG_GROUPS.find((g) => g.header === header)!.entries.find((e) => e.label === label)!;

// The catalog group table is data; these pin the facts the shell and the
// Overview render from it, and the no-bare-TODO rule on its pending slots.
describe("the catalog table", () => {
  it("holds no pending slot: every entry names a built page (#2445)", () => {
    for (const g of CATALOG_GROUPS) for (const e of g.entries) expect(e.path, e.label).toBeTruthy();
  });
});

// The Templates slot (#1329): the standard templates are the one kind the
// catalog holds (ADR-3287), so one plain entry beside the standards opens the
// page and counts the list.
describe("the catalog table's Templates slot", () => {
  it("is one plain entry with the standards, and no other group has one", () => {
    const t = entry("Systems", "Templates");
    expect(entryHref(t)).toBe("/templates");
    expect(entryCount(t, [{}, {}, {}])).toBe(3);
    expect(entryActive(t, "/web/templates", "")).toBe(true);
    for (const g of CATALOG_GROUPS) {
      if (g.header !== "Systems") expect(g.entries.find((e) => e.label === "Templates")).toBeUndefined();
    }
  });
});

describe("visibleGroups", () => {
  it("leaves a caller who may read nothing no group: no soon slot remains to hold one", () => {
    const groups = visibleGroups(() => false);
    expect(groups.map((g) => g.header)).toEqual([]);
  });

  it("keeps every entry for a caller who may read everything", () => {
    const groups = visibleGroups(() => true);
    expect(groups.map((g) => g.header)).toEqual(CATALOG_GROUPS.map((g) => g.header));
    expect(groups.flatMap((g) => g.entries.length)).toEqual(CATALOG_GROUPS.map((g) => g.entries.length));
  });
});

// The gate mirror: every pathed entry's gate must equal what the route guard
// enforces for its URL. Without this, editing a catalog.ts gate desyncs the
// subrail and Overview from RouteGuard (an entry vanishes for a user the
// route still admits, or renders for one it 403s), the exact two-surface drift
// the one-table design exists to prevent.
describe("catalog gates mirror the route guard", () => {
  it("agrees with routeTokens for every pathed entry", () => {
    for (const g of CATALOG_GROUPS)
      for (const e of g.entries) {
        if (!e.path) continue;
        expect(routeTokens(`/web${e.path}`), `${g.header} > ${e.label} (${e.path})`).toEqual(e.gate ?? null);
      }
  });
});

// The nesting pin: the shell's value is that these URLs render INSIDE
// CatalogShell. Since #760 the router renders from the route manifest, so the
// nesting is a DATA fact (shell: "catalog") plus one source-level seam: the
// manifest's catalog entries must be the ones mounted inside the CatalogShell
// route block in routeTable.ts. Both halves are pinned here.
describe("shell route nesting", () => {
  it("keeps every catalog path on the catalog shell in the manifest", async () => {
    const { ROUTE_MANIFEST } = await import("./routemanifest");
    const shellOf = new Map(ROUTE_MANIFEST.map((r) => [r.path, r.shell]));
    const paths = [
      "/catalog", "/metrics", "/properties", "/event-types", "/command-types",
      "/vendors", "/products", "/drivers", "/standards",
      "/location-types", "/secret-types", "/tags", "/templates",
    ];
    for (const p of paths) expect(shellOf.get(p), `${p} escaped the catalog shell`).toBe("catalog");
  });

  it("mounts the manifest's catalog entries inside the CatalogShell route block", async () => {
    const src = (await import("../routeTable.ts?raw")).default as string;
    expect(src).toContain('{ component: shells.catalogShell, children: routesFor("catalog") }');
  });
});

// catalogLock is the footer note of a shipped row, and only that: what a caller may
// not use is not drawn, so it never names a permission.
describe("catalogLock", () => {
  it("notes an official row", () => {
    expect(catalogLock({ official: true })).toBe(OFFICIAL_LOCK);
  });

  it("leaves a row the operator made, a row with no official flag and an unresolved row alone", () => {
    expect(catalogLock({ official: false })).toBeNull();
    expect(catalogLock({})).toBeNull();
    expect(catalogLock(undefined)).toBeNull();
  });

  // A catalog that has adopted the fork (#655, ADR-0095): an edit on a shipped row
  // saves the operator's own version, so Edit stays live for a caller who may.
  it("says an edit saves as your own version only to a caller who may make one", () => {
    expect(catalogLock({ official: true }, true)).toEqual({ edit: null, delete: FORKABLE_LOCK });
    expect(catalogLock({ official: true }, false)).toBe(OFFICIAL_LOCK);
  });

  it("has no note on a shipped row the operator has changed, where Restore sits", () => {
    expect(catalogLock({ official: true, forked: true }, true)).toBeNull();
    expect(catalogLock({ official: true, forked: true }, false)).toBeNull();
  });

  // The three-state origin a fork-adopting catalog shows.
  it("names the origin from the two wire booleans", () => {
    expect(catalogOrigin({ official: true, forked: false })).toBe("shipped");
    expect(catalogOrigin({ official: true, forked: true })).toBe("overridden");
    expect(catalogOrigin({ official: false, forked: false })).toBe("yours");
  });
});
