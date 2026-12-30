import { test, expect, devices, type Locator } from "@playwright/test";

// On a phone the Relationships tab keeps its filter, its Add relationship button and
// the form inside it, and how two things are joined is in sight (#3668, #4036); on a
// desktop the button is on the filter's line.
// Measured in a real browser (jsdom has no layout). Skips without the e2e login
// (make test-e2e).
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

test.describe("a component's Relationships tab", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  for (const view of [
    { name: "a phone", context: { ...devices["iPhone 13"] }, oneLine: false },
    { name: "a desktop", context: { viewport: { width: 1280, height: 900 } }, oneLine: true },
  ]) {
    test(`keeps its filter and button inside it on ${view.name}`, async ({ browser }) => {
      const ctx = await browser.newContext(view.context);
      const page = await ctx.newPage();
      await page.goto("/web/login");
      await page.locator("#login-username").fill(USER as string);
      await page.locator("#login-password").fill(PASSWORD as string);
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      await page.waitForURL((url) => !url.pathname.endsWith("/login"));
      // The run's lab starts with no components, so the test makes its own.
      const made = await page.request.post("/api/v1/components", { data: { name: `e2e-dep-${Date.now()}`, product: "generic-device" } });
      expect(made.ok()).toBeTruthy();
      const id = (await made.json()).id as string;
      // With something it relies on, the tab has a list to filter (#4036).
      const up = await page.request.post("/api/v1/components", { data: { name: `e2e-dep-up-${Date.now()}`, product: "generic-device" } });
      expect(up.ok()).toBeTruthy();
      const upMade = (await up.json()) as { id: string; name: string };
      expect((await page.request.post("/api/v1/relationships", { data: { type: "connection", kind: "network-link", upstream: upMade.id, downstream_kind: "component", downstream: id } })).ok()).toBeTruthy();
      // It is somewhere with a long name, which a phone has to show whole (#4407).
      const site = `e2e-loc-${Date.now()}`;
      expect((await page.request.post("/api/v1/locations", { data: { name: site, label: "Divisible Conference Room On The North Side", location_type: "campus" } })).ok()).toBeTruthy();
      expect((await page.request.post(`/api/v1/components/${upMade.name}:move`, { data: { location: site } })).ok()).toBeTruthy();
      await page.goto(`/web/components/${id}?tab=relationships`);

      const add = page.getByRole("button", { name: "Add relationship" });
      await expect(add).toBeVisible();
      const card = page.getByTestId("relationships");
      const filter = card.getByRole("combobox").first();
      const inside = async (...els: Locator[]) => {
        const box = (await card.boundingBox())!;
        for (const el of els) {
          const b = (await el.boundingBox())!;
          expect(b.x).toBeGreaterThanOrEqual(box.x);
          expect(b.x + b.width).toBeLessThanOrEqual(box.x + box.width + 0.5);
        }
      };
      await inside(filter, add);
      // How the two are joined is in sight without scrolling sideways.
      const how = (await card.locator('[data-way="network-link"]').filter({ visible: true }).boundingBox())!;
      const box = (await card.boundingBox())!;
      expect(how.x + how.width).toBeLessThanOrEqual(box.x + box.width);
      const where = card.getByTestId("row-location").first();
      await expect(where).toBeVisible();
      expect(await where.evaluate((e) => e.scrollWidth - e.clientWidth)).toBeLessThanOrEqual(0);
      if (view.oneLine) {
        const h = (await filter.boundingBox())!;
        const b = (await add.boundingBox())!;
        expect(Math.abs(h.y + h.height / 2 - (b.y + b.height / 2))).toBeLessThan(4);
      }
      if (!view.oneLine) {
        // A finger on a row's hint opens the row, which says the same and more, and
        // leaves no hint over it (#4043).
        // By attribute, not role: a panel hides what lies outside it from the role tree.
        const tip = page.locator('[role="tooltip"]');
        // Every hint that shows from here on, so one that came and went counts too.
        await page.evaluate(() => {
          const seen: string[] = ((window as unknown as { hintsSeen: string[] }).hintsSeen = []);
          new MutationObserver((changes) => {
            for (const change of changes) for (const node of change.addedNodes) {
              if (!(node instanceof Element)) continue;
              for (const hint of [node, ...node.querySelectorAll("*")]) if (hint.getAttribute("role") === "tooltip") seen.push(hint.textContent ?? "");
            }
          }).observe(document.body, { childList: true, subtree: true });
        });
        await card.getByRole("row").getByText("unknown", { exact: true }).tap();
        await expect(page.getByTestId("connection-panel")).toBeVisible();
        // The (i) in there has no row under it, so a finger opens it. Its hint is the only
        // one that showed: the row's was asked for first, so it would have come first.
        await page.getByRole("button", { name: "More about Relationship" }).tap();
        await expect(tip).toContainText("This component gets its network from");
        const seen = await page.evaluate(() => (window as unknown as { hintsSeen: string[] }).hintsSeen);
        expect(seen).toHaveLength(1);
        expect(seen[0]).toContain("This component gets its network from");
        await page.getByRole("dialog").getByRole("button", { name: "Close" }).tap();
        await expect(page.getByTestId("connection-panel")).toHaveCount(0);
        await expect(tip).toHaveCount(0);
      }
      // The form opens in the same place, as wide as the rest.
      await add.click();
      const form = page.getByTestId("relationship-form");
      await expect(form).toBeVisible();
      await inside(form);
      await ctx.close();
    });
  }
});
