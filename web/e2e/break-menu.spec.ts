import { test, expect } from "@playwright/test";
import { signIn } from "./drive.mjs";
import { gotoSettled } from "./settle.mjs";

// The hint of an item in the Break menu opens over the item above it, and a click goes
// through it to that item (#4055). Measured in a real browser: jsdom has no layout and
// no pointer. Tagged @simulator: it needs a simulated display to break.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;
const SIMULATOR = process.env.OG_E2E_SIMULATOR;

test.describe("the Break menu @simulator", () => {
  test.skip(!USER || !PASSWORD || !SIMULATOR, "needs the seeded lab (run via `make test-e2e`)");

  test("moving up the menu, Unplug takes the click on the first try", async ({ page }) => {
    await signIn(page);
    await gotoSettled(page, "/web/simulation");
    await page.getByRole("button", { name: /^Break .*display/i }).first().click();
    const menu = page.getByRole("dialog", { name: "Break or restore" });
    const input = menu.getByRole("button", { name: /^Input: / }).first();
    const unplug = menu.getByRole("button", { name: "Unplug" });
    await input.hover();
    const tip = page.getByRole("tooltip");
    await expect(tip).toContainText("input");
    // The hint does lie over Unplug, or this would prove nothing.
    const [over, under] = [(await tip.boundingBox())!, (await unplug.boundingBox())!];
    const at = { x: Math.max(over.x, under.x) + 4, y: Math.max(over.y, under.y) + 2 };
    expect(at.x).toBeLessThan(Math.min(over.x + over.width, under.x + under.width));
    expect(at.y).toBeLessThan(Math.min(over.y + over.height, under.y + under.height));
    // Straight up from the item to where the two overlap, and one click.
    const put = page.waitForRequest((r) => r.method() === "PUT" && r.url().endsWith("/impairment"), { timeout: 5_000 });
    await page.mouse.move(at.x, at.y, { steps: 8 });
    await page.mouse.down();
    await page.mouse.up();
    const sent = await put;
    expect(sent.postDataJSON()).toMatchObject({ unplugged: true });
    await sent.response();
    // Leave the lab as it was.
    expect((await page.request.put(sent.url(), { data: { ...sent.postDataJSON(), unplugged: false } })).ok()).toBeTruthy();
  });
});
