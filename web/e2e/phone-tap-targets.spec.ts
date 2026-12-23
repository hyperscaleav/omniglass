import { test, expect, type Page } from "@playwright/test";
import { signIn } from "./drive.mjs";
import { gotoSettled } from "./settle.mjs";

// A finger needs at least 24 by 24 pixels (#3938), however small the icon is
// drawn. Measured in a real browser, since jsdom has no layout: a point 11.5px
// from the control's centre in each direction must still land on the control.
// Tagged @simulator: the controls it taps need a seeded world, which the
// empty lab of the first e2e run does not have. Skips without it.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;
const SIMULATOR = process.env.OG_E2E_SIMULATOR;

const CASES = [
  { route: "/web/explore", name: /^More about/ },
  { route: "/web/explore", name: /^Expand / },
  { route: "/web/event-types", name: /^Open event type/ },
  { route: "/web/settings", name: "Show resolution" },
  { route: "/web/simulation", name: /^Clear the fault on/ },
  // In a title that truncates, so the clip must leave the area room.
  { route: "/web/approvals", name: "More about Approvals" },
];

async function missed(page: Page, name: string | RegExp) {
  const el = page.getByRole("button", { name }).first();
  await el.scrollIntoViewIfNeeded();
  return el.evaluate((node) => {
    node.scrollIntoView({ block: "center", inline: "center" });
    const r = node.getBoundingClientRect();
    const x = r.x + r.width / 2;
    const y = r.y + r.height / 2;
    const points = { centre: [0, 0], left: [-11.5, 0], right: [11.5, 0], top: [0, -11.5], bottom: [0, 11.5] };
    return Object.entries(points)
      .filter(([, [dx, dy]]) => !node.contains(document.elementFromPoint(x + dx, y + dy)))
      .map(([side]) => side);
  });
}

test.describe("tap areas at a phone width @simulator", () => {
  test.skip(!USER || !PASSWORD || !SIMULATOR, "needs the seeded lab (run via `make test-e2e`)");

  for (const { route, name } of CASES) {
    test(`${route} ${name}`, async ({ page }) => {
      await page.setViewportSize({ width: 390, height: 844 });
      await signIn(page);
      await gotoSettled(page, route);
      expect(await missed(page, name)).toEqual([]);
    });
  }

  // A system's page: the breadcrumb's ellipsis sits in a clipping line, and an
  // (i) sits right above a table, which is a positioned element.
  test("a system's page: the folded path and a panel's (i)", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await signIn(page);
    await gotoSettled(page, "/web/explore");
    const res = await page.request.get("/api/v1/systems");
    const { systems } = await res.json();
    await gotoSettled(page, `/web/systems/${systems[0].id}`);
    expect(await missed(page, "Show hidden path")).toEqual([]);
    expect(await missed(page, "More about Huddle")).toEqual([]);
  });
});
