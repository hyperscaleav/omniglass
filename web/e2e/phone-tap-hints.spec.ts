import { test, expect, type Page } from "@playwright/test";
import { signIn } from "./drive.mjs";
import { gotoSettled } from "./settle.mjs";

// A hint opens on a tap (#4043). A phone has no hover, so the (i) beside a
// heading, a value's hint and the hint of a button must all open by touch.
// Tagged @simulator: the component it opens needs a seeded world. Skips without.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;
const SIMULATOR = process.env.OG_E2E_SIMULATOR;

const WIDTH = 390;

async function phone(browser: import("@playwright/test").Browser) {
  const ctx = await browser.newContext({ viewport: { width: WIDTH, height: 844 }, hasTouch: true, isMobile: true });
  const page = await ctx.newPage();
  await signIn(page);
  return { ctx, page };
}

async function componentPage(page: Page) {
  const { components } = await (await page.request.get("/api/v1/components")).json();
  const id = components.find((c: { name: string }) => c.name === "hq-huddle-room-1-main-display-1").id;
  await gotoSettled(page, `/web/components/${id}`);
}

// By attribute, not role: a panel hides what lies outside it from the role tree.
const tip = (page: Page) => page.locator('[role="tooltip"]');

// The hint's box must sit inside the screen: nothing cut off at either edge.
async function fits(page: Page) {
  const r = await tip(page).evaluate((e) => {
    const b = e.getBoundingClientRect();
    return { left: b.left, right: b.right };
  });
  expect(r.left).toBeGreaterThanOrEqual(0);
  expect(r.right).toBeLessThanOrEqual(WIDTH);
}

test.describe("hints on a tap at a phone width @simulator", () => {
  test.skip(!USER || !PASSWORD || !SIMULATOR, "needs the seeded lab (run via `make test-e2e`)");

  test("a tap on the (i) beside At a glance opens its hint, and a second tap closes it", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await componentPage(page);
    const info = page.getByRole("button", { name: "More about At a glance" });
    await info.tap();
    await expect(tip(page)).toContainText("The values worth seeing first");
    await info.tap();
    await expect(tip(page)).toHaveCount(0);
    await ctx.close();
  });

  test("the (i) has a finger's room without growing", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await componentPage(page);
    const info = page.getByRole("button", { name: "More about At a glance" });
    await info.scrollIntoViewIfNeeded();
    const box = await info.boundingBox();
    expect(box!.width).toBeLessThan(20);
    // A point 11.5px from the centre in each direction still lands on it.
    const missed = await info.evaluate((node) => {
      node.scrollIntoView({ block: "center", inline: "center" });
      const r = node.getBoundingClientRect();
      const x = r.x + r.width / 2;
      const y = r.y + r.height / 2;
      return [[0, 0], [-11.5, 0], [11.5, 0], [0, -11.5], [0, 11.5]].filter(([dx, dy]) => !node.contains(document.elementFromPoint(x + dx, y + dy)));
    });
    expect(missed).toEqual([]);
    await ctx.close();
  });

  test("a tap elsewhere closes it, and so does Escape", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await componentPage(page);
    const info = page.getByRole("button", { name: "More about At a glance" });
    await info.tap();
    await expect(tip(page)).toHaveCount(1);
    await page.touchscreen.tap(200, 20);
    await expect(tip(page)).toHaveCount(0);
    await info.tap();
    await expect(tip(page)).toHaveAttribute("data-expanded", "");
    await page.keyboard.press("Escape");
    await expect(tip(page)).toHaveCount(0);
    await ctx.close();
  });

  test("a tap on another (i) closes the first: one hint at a time", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await componentPage(page);
    await page.getByRole("button", { name: "More about At a glance" }).tap();
    await expect(tip(page)).toHaveCount(1);
    await page.getByRole("button", { name: "More about Dependencies" }).tap();
    await expect(tip(page)).toHaveCount(1);
    await expect(tip(page)).toContainText("What this component needs");
    await ctx.close();
  });

  test("a hint near the right edge fits the screen", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    // The (i) in the last column of a wide table: scrolled to the screen's edge.
    await gotoSettled(page, "/web/event-rules");
    const info = page.getByRole("button", { name: /^More about when/ }).first();
    await info.evaluate((e) => e.scrollIntoView({ inline: "end", block: "center" }));
    const right = await info.evaluate((e) => e.getBoundingClientRect().right);
    expect(right).toBeGreaterThan(WIDTH - 60);
    await info.tap();
    await expect(tip(page)).toHaveCount(1);
    await fits(page);
    await ctx.close();
  });

  test("a hint in a side panel opens on a tap", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await gotoSettled(page, "/web/calc-rules");
    await page.getByRole("button", { name: /^(New|Add|Create)/ }).first().tap();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    const info = dialog.getByRole("button", { name: /^More about/ }).first();
    await info.tap();
    await expect(tip(page)).toHaveCount(1);
    await fits(page);
    await ctx.close();
  });

  test("a value's hint in the first lines opens on a tap", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await componentPage(page);
    await page.getByTestId("component-identity").getByTestId("identity-serial-number").getByTestId("identity-value").tap();
    await expect(tip(page)).toContainText("SN-1183");
    await fits(page);
    await ctx.close();
  });

  test("a link or button with a hint does its job on the first tap", async ({ browser }) => {
    const { ctx, page } = await phone(browser);
    await componentPage(page);
    const before = page.url();
    const link = page.getByTestId("component-identity").getByRole("link").first();
    await link.tap();
    await expect(page).not.toHaveURL(before);
    await ctx.close();
  });
});
