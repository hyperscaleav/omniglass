import { describe, it, expect, afterEach } from "vitest";
import { renderRoutes, screen, cleanup } from "../testing/render";
import FleetRedirect from "./FleetRedirect";

// The old index addresses land on the outline (#798, #826, #861): the bare
// /locations, /systems and /components URLs, the retired /fleet canvas, and
// the list address main once sent every index visit to. Every location,
// system and component is in the one outline now, so they all land there.
afterEach(cleanup);

function mountAt(path: string) {
  window.history.pushState({}, "", path);
  return renderRoutes([
    { path: "/locations", component: FleetRedirect },
    { path: "/systems", component: FleetRedirect },
    { path: "/components", component: FleetRedirect },
    { path: "/fleet", component: FleetRedirect },
    { path: "/explore", component: () => <div data-testid="explore-page" /> },
  ]);
}

describe("the re-homed addresses", () => {
  it.each(["/locations", "/systems", "/components", "/fleet", "/fleet?view=list&kind=systems"])("%s lands on the outline", async (path) => {
    mountAt(path);
    expect(await screen.findByTestId("explore-page")).toBeTruthy();
    expect(window.location.pathname).toBe("/explore");
    expect(window.location.search).toBe("");
  });
});
