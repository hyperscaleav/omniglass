import { describe, it, expect } from "vitest";
import type { Component } from "solid-js";
import type { RouteDefinition } from "@solidjs/router";
import { ROUTE_MANIFEST } from "./lib/routemanifest";
import { PAGES } from "./routes";
import { buildRouteTable } from "./routeTable";

const Protected: Component = () => null;
const Catalog: Component = () => null;
const table = buildRouteTable({ protectedShell: Protected, catalogShell: Catalog });

// Turn a pattern like /locations/:id into a matcher; "*" matches anything.
const matches = (pattern: string, path: string) => {
  if (pattern === "*") return true;
  const re = new RegExp("^" + pattern.replace(/:[^/]+/g, "[^/]+") + "$");
  return re.test(path);
};

// Walk the table the way the router nests it: children resolve inside their
// parent, and the "*" route ranks last (the router ranks it lowest too).
// Returns the shells crossed and the page.
type Hit = { shells: unknown[]; page: unknown };
function resolve(path: string): Hit | undefined {
  const all: Hit[] = [];
  const wild: Hit[] = [];
  const walk = (defs: RouteDefinition[], shells: unknown[]) => {
    for (const d of defs) {
      if (d.children) {
        walk(Array.isArray(d.children) ? d.children : [d.children], d.component ? [...shells, d.component] : shells);
      } else if (typeof d.path === "string" && matches(d.path, path)) {
        (d.path === "*" ? wild : all).push({ shells, page: d.component });
      }
    }
  };
  walk(table, []);
  return all[0] ?? wild[0];
}

describe("route table", () => {
  it("sends the main pages to the component they render", () => {
    expect(resolve("/login")).toEqual({ shells: [], page: PAGES.Login });
    expect(resolve("/")).toEqual({ shells: [Protected], page: PAGES.Home });
    expect(resolve("/explore")).toEqual({ shells: [Protected], page: PAGES.Explore });
    expect(resolve("/alarms")?.page).toBe(PAGES.Alarms);
  });

  it("sends a detail address to its workspace page", () => {
    expect(resolve("/locations/abc-123")).toEqual({ shells: [Protected], page: PAGES.Locations });
    expect(resolve("/systems/abc-123")?.page).toBe(PAGES.Systems);
  });

  it("nests the catalog pages inside the catalog shell inside the protected shell", () => {
    expect(resolve("/metrics")).toEqual({ shells: [Protected, Catalog], page: PAGES.Metrics });
  });

  it("sends an unknown address to the not-found page", () => {
    expect(resolve("/definitely-not-a-route")).toEqual({ shells: [Protected], page: PAGES.NotFound });
  });

  it("carries every manifest entry, with the page and shell the manifest names", () => {
    for (const r of ROUTE_MANIFEST) {
      const want = r.shell === "public" ? [] : r.shell === "protected" ? [Protected] : [Protected, Catalog];
      expect(hasPath(table, r.path), `${r.path} in table`).toBe(true);
      const found = resolve(r.smoke.split("?")[0]);
      expect(found, r.path).toEqual({ shells: want, page: PAGES[r.page] });
    }
  });
});

function hasPath(defs: RouteDefinition[], path: string): boolean {
  return defs.some((d) => {
    if (d.children) return hasPath(Array.isArray(d.children) ? d.children : [d.children], path);
    return d.path === path;
  });
}
