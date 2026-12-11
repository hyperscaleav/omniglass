import type { Component } from "solid-js";
import type { RouteDefinition } from "@solidjs/router";
import { ROUTE_MANIFEST, type RouteEntry } from "./lib/routemanifest";
import { PAGES } from "./routes";

// The console's route table as plain config objects (#3444), built from the
// route manifest (#760): every route is a manifest entry resolved through the
// PAGES registry. The two shells wrap their routes as parents: the protected
// shell holds the console pages, and the catalog shell sits inside it.
export function buildRouteTable(shells: { protectedShell: Component; catalogShell: Component }): RouteDefinition[] {
  const routesFor = (shell: RouteEntry["shell"]): RouteDefinition[] =>
    ROUTE_MANIFEST.filter((r) => r.shell === shell).map((r) => ({ path: r.path, component: PAGES[r.page] }));
  return [
    ...routesFor("public"),
    {
      path: "/",
      component: shells.protectedShell,
      children: [...routesFor("protected"), { component: shells.catalogShell, children: routesFor("catalog") }],
    },
  ];
}
