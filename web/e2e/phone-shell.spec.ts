import { test, expect, devices, type Page } from "@playwright/test";

// The shell has a phone breakpoint (#1879): at 360px the nav rail is not a
// column beside the page (it squeezed the main area to ~22px and made the
// document scroll sideways) but a drawer the top bar opens. Measured in a real
// browser, since jsdom has no layout. Skips without the e2e login (make test-e2e).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

async function signIn(page: Page) {
  await page.goto("/web/login");
  await page.locator("#login-username").fill(USER as string);
  await page.locator("#login-password").fill(PASSWORD as string);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.waitForURL((url) => !url.pathname.endsWith("/login"));
}

async function widths(page: Page) {
  return page.evaluate(() => ({
    viewport: window.innerWidth,
    scroll: document.documentElement.scrollWidth,
    main: document.getElementById("scroll-main")!.getBoundingClientRect().width,
  }));
}

test.describe("the console shell at a phone width", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  test("360px: the page body gets the viewport, the rail is a drawer", async ({ page }) => {
    await page.setViewportSize({ width: 360, height: 780 });
    await signIn(page);
    // The rail's expanded default, as the ticket reproduced it.
    await page.evaluate(() => localStorage.setItem("og-collapsed", "0"));
    await page.goto("/web/explore");
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    const m = await widths(page);
    expect(m.main).toBeGreaterThanOrEqual(300);
    expect(m.scroll).toBe(m.viewport);
    await expect(page.locator("[data-app-shell] > aside")).toHaveCount(0);

    // The rail is one tap away, and a navigation closes it.
    await page.getByRole("button", { name: "Open navigation" }).click();
    const drawer = page.getByRole("dialog", { name: "Navigation" });
    await expect(drawer).toBeVisible();
    await drawer.getByRole("link", { name: "Alarms" }).click();
    await expect(page).toHaveURL(/\/alarms/);
    await expect(drawer).toHaveCount(0);
  });

  test("desktop width keeps the rail beside the page", async ({ page }) => {
    await page.setViewportSize({ width: 1320, height: 860 });
    await signIn(page);
    await page.goto("/web/explore");
    await expect(page.locator("[data-app-shell] > aside")).toBeVisible();
    await expect(page.getByRole("button", { name: "Open navigation" })).toHaveCount(0);
  });

  test("a named phone device fits too", async ({ browser }) => {
    const ctx = await browser.newContext({ ...devices["iPhone 13"] });
    const page = await ctx.newPage();
    await signIn(page);
    await page.goto("/web/explore");
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    const m = await widths(page);
    expect(m.scroll).toBe(m.viewport);
    expect(m.main).toBeGreaterThanOrEqual(m.viewport - 1);
    await ctx.close();
  });
});
