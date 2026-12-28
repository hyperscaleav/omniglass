import { test, expect, type Page } from "@playwright/test";
import { signIn } from "./drive.mjs";
import { gotoSettled } from "./settle.mjs";

// What an approval links to is in view before the person presses Approve, at any
// width of the list (#4049). The list stacks each item when it is narrower than
// its table, by its own width and not the window's. Measured in a real browser,
// since jsdom has no layout. Tagged @simulator: it needs pending items, which the
// seeded lab's training scene has. Skips without it.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;
const SIMULATOR = process.env.OG_E2E_SIMULATOR;

// Nothing in the list reaches past its own right edge, and it does not scroll sideways.
async function fitsItsWidth(page: Page) {
  const body = page.getByTestId("approvals-body");
  await expect(body.getByRole("list", { name: "Approvals" })).toBeVisible();
  const box = (await body.boundingBox())!;
  const over = await body.evaluate((el, right) => {
    const out: string[] = [];
    for (const n of el.querySelectorAll("*")) {
      const r = n.getBoundingClientRect();
      if (r.width > 0 && r.right > right + 0.5) out.push(`${n.tagName} ${(n.textContent ?? "").slice(0, 30)}`);
    }
    return out;
  }, box.x + box.width);
  expect(over).toEqual([]);
  expect(await body.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  // What each item links to, and the button that decides it, are both on the screen.
  const first = body.getByTestId("approval-links").first();
  await expect(first).toBeVisible();
  await expect(page.getByRole("button", { name: /^Approve/ })).toBeVisible();
}

test.describe("approvals at a narrow list @simulator", () => {
  test.skip(!USER || !PASSWORD || !SIMULATOR, "needs the seeded lab (run via `make test-e2e`)");

  test("a phone stacks each item, with no sideways scroll", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await signIn(page);
    await gotoSettled(page, "/web/approvals");
    await fitsItsWidth(page);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await expect(page.locator("table")).toHaveCount(0);
    // A tick changes the words on the buttons and moves nothing: the list stays where it is.
    const body = page.getByTestId("approvals-body");
    const before = (await body.boundingBox())!.y;
    await page.getByTestId("approval-pick").first().check();
    await expect(page.getByTestId("approvals-decide").getByRole("button", { name: "Reject 1" })).toBeVisible();
    expect((await body.boundingBox())!.y).toBe(before);
  });

  test("a narrow list on a wide window stacks too", async ({ page }) => {
    await page.setViewportSize({ width: 1400, height: 900 });
    await signIn(page);
    await gotoSettled(page, "/web/approvals");
    await expect(page.locator("table[aria-label='Approvals']")).toBeVisible();
    // The list is held to a side panel's width.
    await page.getByTestId("approvals-list").evaluate((el) => {
      el.style.maxWidth = "480px";
    });
    await fitsItsWidth(page);
  });

  test("a wide list keeps its table", async ({ page }) => {
    await page.setViewportSize({ width: 1400, height: 900 });
    await signIn(page);
    await gotoSettled(page, "/web/approvals");
    await expect(page.locator("table[aria-label='Approvals']")).toBeVisible();
    await expect(page.getByRole("list", { name: "Approvals" })).toHaveCount(0);
  });
});
