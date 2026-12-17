import { test, expect } from "@playwright/test";

// The names in a system's slots stay inside their boxes at any width (#3700).
// Measured in a real browser, since jsdom has no layout. The names are set on the
// console's own slots read, so the check does not depend on the lab's naming.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

const SHORT = "dsp-1";
const LONG = "hq-divisible-conference-2-control-system-1";
const UNBROKEN = "a".repeat(63);

for (const [label, viewport] of [["desktop", { width: 1320, height: 860 }], ["phone", { width: 390, height: 844 }]] as const) {
  test(`a slot's names fit their boxes, ${label} @simulator`, async ({ page }) => {
    test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");
    test.skip(!process.env.OG_E2E_SIMULATOR, "set OG_E2E_SIMULATOR (the world lab's pass)");
    await page.setViewportSize(viewport);
    await page.addInitScript(() => localStorage.setItem("og-collapsed", "1"));
    await page.goto("/web/login");
    await page.locator("#login-username").fill(USER as string);
    await page.locator("#login-password").fill(PASSWORD as string);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await page.waitForURL((url) => !url.pathname.endsWith("/login"));

    const list = await (await page.request.get("/api/v1/systems?limit=100")).json();
    let id = "";
    for (const s of list.systems) {
      const { slots } = await (await page.request.get(`/api/v1/systems/${s.id}/slots`)).json();
      if ((slots ?? []).length) {
        id = s.id;
        break;
      }
    }
    expect(id, "the lab has a system with slots").not.toBe("");
    await page.route(/\/api\/v1\/systems\/[^/?]+\/slots(\?.*)?$/, async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      body.slots = [{ ...body.slots[0], assigned_to: [SHORT, LONG, UNBROKEN], positions: [1, 2, 3], pinned_products: [LONG], position_labels: [LONG] }];
      await route.fulfill({ response: res, json: body });
    });
    await page.goto(`/web/systems/${id}?tab=configure`);

    const boxes = page.locator(".badge", { hasText: new RegExp(`${SHORT}|${LONG}|${UNBROKEN}`) });
    await expect(boxes).toHaveCount(5);
    // How far each name's text reaches past its box, and the box past the screen.
    const over = await boxes.evaluateAll((els) =>
      els.map((el) => {
        const text = document.createRange();
        text.selectNodeContents(el);
        const t = text.getBoundingClientRect();
        const b = el.getBoundingClientRect();
        return { name: el.textContent, past: Math.max(b.top - t.top, t.bottom - b.bottom, t.right - b.right), off: b.right - window.innerWidth };
      }),
    );
    for (const o of over) {
      expect(o.past, `${o.name} runs out of its box`).toBeLessThanOrEqual(0);
      expect(o.off, `${o.name} runs off the screen`).toBeLessThanOrEqual(0);
    }
    // A name that fits one line keeps the badge's usual height.
    expect((await boxes.filter({ hasText: SHORT }).first().boundingBox())!.height).toBeLessThanOrEqual(21);
  });
}
