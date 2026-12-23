import { test, expect } from "@playwright/test";
import { captureErrors, chooseSegment, clickChecked, gotoSettled, shortTimeouts, signIn, watchPage } from "./drive.mjs";

// The shared driver (drive.mjs, #3948): sign in, go and settle, record what the
// console complained about, choose a segment, and click with a short, honest
// timeout. The stub cases need no login; the rest run on the e2e lab.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;
const stubPage = (body: string) => ({ contentType: "text/html", body });

test.describe("captureErrors", () => {
  test("returns a planted console error, a page error and a refused request", async ({ page }) => {
    await page.route("http://drive.test/", (r) =>
      r.fulfill(stubPage("<p>page</p><script>console.error('planted console error'); fetch('/api/v1/refused'); setTimeout(() => { throw new Error('planted page error'); }, 0);</script>")),
    );
    await page.route("**/api/v1/refused", (r) => r.fulfill({ status: 403, json: { title: "Forbidden" } }));
    const seen = captureErrors(page);
    await page.goto("http://drive.test/");
    await expect.poll(() => seen.length).toBeGreaterThanOrEqual(3);
    expect(seen.map((e) => e.kind).sort()).toContain("console");
    expect(seen.find((e) => e.kind === "console")?.text).toContain("planted console error");
    expect(seen.find((e) => e.kind === "pageerror")?.text).toContain("planted page error");
    const refused = seen.find((e) => e.kind === "response");
    expect(refused).toMatchObject({ status: 403, method: "GET" });
    expect(refused?.url).toContain("/api/v1/refused");
  });

  test("returns nothing on a clean page, and an answered request is not an error", async ({ page }) => {
    await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<p>page</p><script>fetch('/api/v1/fine'); console.log('just a log');</script>")));
    await page.route("**/api/v1/fine", (r) => r.fulfill({ json: { ok: true } }));
    const seen = captureErrors(page);
    await page.goto("http://drive.test/");
    await page.waitForTimeout(300);
    expect(seen).toEqual([]);
  });

  test("a request that never connects is recorded, as the browser's console error", async ({ page }) => {
    await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<p>page</p><script>fetch('/api/v1/down').catch(() => {});</script>")));
    await page.route("**/api/v1/down", (r) => r.abort());
    const seen = captureErrors(page);
    await page.goto("http://drive.test/");
    await expect.poll(() => seen.some((e) => e.kind === "console" && /Failed to load resource/.test(e.text ?? ""))).toBe(true);
    // The abort is no refusal (no status of 400 or above), so no response is listed.
    expect(seen.some((e) => e.kind === "response")).toBe(false);
  });
});

test("watchPage hands every API response, good or bad, to its sink", async ({ page }) => {
  await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<p>page</p><script>fetch('/api/v1/fine');</script>")));
  await page.route("**/api/v1/fine", (r) => r.fulfill({ json: {} }));
  const events: { kind: string; status?: number }[] = [];
  watchPage(page, (e) => events.push(e));
  await page.goto("http://drive.test/");
  await expect.poll(() => events.filter((e) => e.kind === "response").length).toBe(1);
  expect(events.find((e) => e.kind === "response")?.status).toBe(200);
});

test.describe("clickChecked", () => {
  test("a disabled button fails within the short timeout and says it was disabled", async ({ page }) => {
    await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<button disabled>Save</button>")));
    await page.goto("http://drive.test/");
    shortTimeouts(page, 1_000);
    const started = Date.now();
    await expect(clickChecked(page.getByRole("button", { name: "Save" }))).rejects.toThrow(/disabled/);
    expect(Date.now() - started).toBeLessThan(4_000);
  });

  test("an enabled button is clicked", async ({ page }) => {
    await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<button onclick=\"document.title='clicked'\">Save</button>")));
    await page.goto("http://drive.test/");
    await clickChecked(page.getByRole("button", { name: "Save" }));
    await expect(page).toHaveTitle("clicked");
  });

  test("a button that is missing fails with the plain timeout, not a claim it was disabled", async ({ page }) => {
    await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<p>nothing</p>")));
    await page.goto("http://drive.test/");
    await expect(clickChecked(page.getByRole("button", { name: "Save" }), { timeout: 500 })).rejects.toThrow(/Timeout 500ms/);
  });
});

test("shortTimeouts sets the action timeout near 5 s by default and leaves navigation long", async ({ page }) => {
  await page.route("http://drive.test/", (r) => r.fulfill(stubPage("<p>page</p>")));
  await page.goto("http://drive.test/");
  shortTimeouts(page);
  const started = Date.now();
  await expect(page.locator("#nope").click()).rejects.toThrow(/Timeout 5000ms/);
  expect(Date.now() - started).toBeLessThan(8_000);
});

test.describe("on the lab", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  test("signIn as the owner lands off the login page", async ({ page }) => {
    await signIn(page);
    expect(new URL(page.url()).pathname).not.toMatch(/\/login$/);
  });

  test("a plain load of the alarms page records no error", async ({ page }) => {
    await signIn(page); // watched once signed in: the login page's own session probe answers 401
    const seen = captureErrors(page);
    await gotoSettled(page, "/web/alarms");
    await expect(page.getByTestId("alarm-state")).toBeVisible();
    expect(seen).toEqual([]);
  });

  test("a missing id is recorded as a refused request, not as a clean page", async ({ page }) => {
    await signIn(page);
    const seen = captureErrors(page);
    await page.evaluate(() => fetch("/api/v1/nope-not-a-route"));
    await expect.poll(() => seen.some((e) => e.kind === "response" && e.status >= 400)).toBe(true);
  });

  test("chooseSegment picks a segment through its radio, with no force", async ({ page }) => {
    await signIn(page);
    await gotoSettled(page, "/web/alarms");
    await chooseSegment(page.getByTestId("alarm-state"), "Cleared");
    await expect(page.getByTestId("alarm-state").getByRole("radio", { name: "Cleared" })).toBeChecked();
    await chooseSegment(page.getByTestId("alarm-state"), "Open");
    await expect(page.getByTestId("alarm-state").getByRole("radio", { name: "Open" })).toBeChecked();
  });

  test("chooseSegment names the control and the choices when the segment is not there", async ({ page }) => {
    await signIn(page);
    await gotoSettled(page, "/web/alarms");
    await expect(chooseSegment(page.getByTestId("alarm-state"), "Nonesuch", { timeout: 1_000 })).rejects.toThrow(/Nonesuch/);
  });

  // The lab's default world seeds the read-only people; the empty lab has none.
  test("signIn as a read-only person @simulator", async ({ page }) => {
    test.skip(!process.env.OG_E2E_SIMULATOR, "needs the default world's seeded viewers");
    await signIn(page, { user: "viewer", password: "dev" });
    expect(new URL(page.url()).pathname).not.toMatch(/\/login$/);
  });
});
