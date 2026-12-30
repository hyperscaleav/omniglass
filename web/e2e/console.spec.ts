import { test, expect, type Locator, type Page } from "@playwright/test";

// An entity's Delete sits in the Configure actions' ⋯ menu (#2439), whose panel
// portals to the body: open the menu inside `scope`, then press Delete.
async function deleteFrom(page: Page, scope: Locator) {
  await scope.getByRole("button", { name: "More actions" }).click();
  await page.getByRole("button", { name: "Delete", exact: true }).click();
}

// The browser-driven e2e tier for the console: drive it as an operator would, end
// to end, against the real binary (the API, the typed client, the SPA), asserting
// the user-observable outcome. A full inventory CRUD round-trip exercises the
// shell, the typed client, the create-as-route draft, the detail, and delete.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

// Every destructive confirm is the console's one confirm dialog (#2463), never
// the browser's: its destructive button carries the verb.
async function confirmInDialog(page: Page) {
  const d = page.getByRole("alertdialog");
  await expect(d).toBeVisible();
  await d.locator("footer").getByRole("button").last().click();
  await expect(d).toHaveCount(0);
}

// watchTrouble records every failed response and console error from now on, so
// a flow can assert it ran clean. A 4xx the console logs is an operator-visible
// defect even when the page recovers (#2465).
function watchTrouble(page: Page): string[] {
  const trouble: string[] = [];
  page.on("response", (r) => {
    if (r.status() >= 400) trouble.push(`${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`);
  });
  page.on("console", (m) => {
    if (m.type() === "error") trouble.push(`console.error: ${m.text()}`);
  });
  return trouble;
}

test.describe("operator console", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  test.beforeEach(async ({ page }) => {
    // Sign in through the real login form; the server sets the session cookie.
    await page.goto("/web/login");
    await page.locator("#login-username").fill(USER as string);
    await page.locator("#login-password").fill(PASSWORD as string);
    await page.getByRole("button", { name: "Sign in", exact: true }).click();
    await page.waitForURL((url) => !url.pathname.endsWith("/login"));
  });

  // #2438: the need-attention chip counts what it filters. Whatever the fleet
  // holds, the chip's two figures are the system rows and component rows its
  // filter leaves, and Home's card says the same words.
  test("explore: the need-attention chip's number is the rows it shows, and Home agrees", async ({ page }) => {
    await page.goto("/web/");
    const card = page.getByTestId("home-attention");
    await expect(card).toBeVisible();
    await expect(card).not.toContainText("reading the fleet");
    const homeWords = (await card.innerText()).replace(/\s+/g, " ");

    await page.goto("/web/explore");
    const chip = page.getByTestId("explore-counts").getByRole("button", { name: /need attention/ });
    // A fleet with nothing wrong has no chip, and Home says so.
    if ((await chip.count()) === 0) {
      expect(homeWords).toContain("Nothing needs attention");
      return;
    }
    const words = (await chip.innerText()).replace(/\s+/g, " ");
    expect(homeWords).toContain(words);
    const figures = [...words.matchAll(/(\d+) (system|component)/g)].reduce((n, m) => n + Number(m[1]), 0);
    await chip.click();
    await expect(chip).toHaveAttribute("aria-pressed", "true");
    await expect(chip.getByTestId("attention-dot")).toBeVisible();
    await expect(page.getByRole("list", { name: "Matches" }).getByRole("listitem")).toHaveCount(figures);
  });

  test("signs in, finds the outline, creates a location, opens it, deletes it", async ({ page }) => {
    await page.goto("/web/locations");

    // The bare index address lands on the outline (#798, #826, #861).
    await page.waitForURL(/\/web\/explore$/);
    await expect(page.getByRole("heading", { name: "Explore" })).toBeVisible();

    // Create a throwaway campus through the create-as-route draft. Campus
    // carries no name rule, so the operator types the name: the other half of
    // the same form is proven by the component case below.
    const name = `e2e-${Date.now()}`;
    const trouble = watchTrouble(page);
    // What the LIST will show for it. A shipped fleet renders every location's
    // label from its own name ({{title (words .Name)}}, ADR-0105), and a row
    // whose label is generated shows that label and no second line, so the raw
    // name is on the detail and the label is on the list. Derived from the name
    // here rather than hard-coded, so the two stay one fact.
    const label = name.split("-").map((w) => w.charAt(0).toUpperCase() + w.slice(1)).join(" ");
    await page.getByRole("button", { name: "New", exact: true }).click();
    await page.getByRole("button", { name: "Location", exact: true }).click();
    await page.getByLabel("Location type").selectOption("campus");
    await page.getByLabel("Name", { exact: true }).fill(name);
    await page.getByRole("button", { name: /create location/i }).click();

    // Create lands on the new location's Overview with a "created" notice, not
    // in its editor (#2465), and the whole walk raised no failed request and no
    // console error: the nameless :renderLabel ask for a type with no name rule
    // used to answer 422 on every location create.
    await page.waitForURL(/\/web\/locations\/[0-9a-f-]{36}$/);
    await expect(page.getByText("Location created.")).toBeVisible();
    await expect(page.getByRole("heading", { name: label })).toBeVisible();
    await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0);

    // The edit is deep-linkable: ?edit=1 lands the Configure tab editing
    // directly, no clicks involved.
    await page.goto(page.url().split("?")[0] + "?edit=1");
    await expect(page.getByRole("button", { name: "Save", exact: true })).toBeVisible();
    await page.getByRole("button", { name: /^cancel$/i }).first().click();
    await expect(page).not.toHaveURL(/edit=1/);
    expect(trouble, "failed requests or console errors during the create").toEqual([]);

    // It appears as a new top-level location in the outline, under the label the
    // rule rendered from the name typed above.
    await page.goto("/web/explore");
    const row = page.getByRole("treeitem").filter({ has: page.locator("[data-label]", { hasText: label }) });
    await expect(row).toBeVisible();

    // Confirm-delete it from its blade: a row opens the blade (#799), the
    // location's detail body (#2423), whose Configure footer carries Delete
    // behind a confirm.
    await row.click();
    await expect(page.locator("aside[data-blade]")).toBeVisible();
    await page.locator("aside[data-blade]").getByRole("tab", { name: "Configure" }).click();
    await deleteFrom(page, page.locator('aside[data-blade] [data-testid="tab-rail"]'));
    await confirmInDialog(page);

    // It is gone from the outline.
    await expect(row).toHaveCount(0);
  });

  // #2465, and the system half of #1972: creating a location under a parent and
  // a blank system at it ends on each row's Overview with a notice, the back link
  // names the parent place, and neither create raised a failed request or a
  // console error.
  test("creates a location and a system from a place, clean, landing on Overview", async ({ page }) => {
    const trouble = watchTrouble(page);
    const stamp = Date.now();
    const campus = await page.request.post("/api/v1/locations", { data: { name: `e2e-camp-${stamp}`, location_type: "campus" } });
    expect(campus.ok(), `create campus: ${campus.status()}`).toBeTruthy();
    const { id: campusId } = (await campus.json()) as { id: string };
    const campusLabel = `E2e Camp ${stamp}`;
    try {
      await page.goto(`/web/locations/create?under=${campusId}`);
      await expect(page.getByRole("button", { name: `\u2190 ${campusLabel}` })).toBeVisible();
      await page.getByLabel("Location type").selectOption("building");
      await page.getByLabel("Name", { exact: true }).fill(`e2e-bldg-${stamp}`);
      await page.getByRole("button", { name: /create location/i }).click();
      await page.waitForURL(/\/web\/locations\/[0-9a-f-]{36}$/);
      await expect(page.getByText("Location created.")).toBeVisible();
      const buildingId = page.url().split("/").pop()!;

      await page.goto(`/web/systems/create?under=${buildingId}`);
      await page.getByLabel("Name", { exact: true }).fill(`e2e-sys-${stamp}`);
      await page.getByRole("button", { name: /create system/i }).click();
      await page.waitForURL(/\/web\/systems\/[0-9a-f-]{36}$/);
      await expect(page.getByText("System created.")).toBeVisible();
      expect(trouble, "failed requests or console errors during the creates").toEqual([]);
    } finally {
      await page.request.delete(`/api/v1/locations/${campusId}`);
    }
  });

  // The acceptance of #688, #699 and #702, and the only tier that can witness
  // any of them.
  //
  // The console shows the name and the label the platform is about to write,
  // both drafted by the server against a row that does not exist yet; the
  // gateway then mints and stamps the real ones inside the create's own
  // transaction. Nothing below this tier can prove the pair agrees: a page test
  // asserts what the form rendered and a storage test asserts what the gateway
  // wrote, and each is blind to the other.
  //
  // Since #702 the comparison is EXACT on both fields. It used to substitute an
  // ordinal into the shown value, because the name carried the token "n" and
  // the label carried it too: the ordinal is read from the placement bucket
  // before either is rendered, so the form shows the name the row lands with,
  // digits and all, and posts that number back as the create's precondition.
  test("a component created with both fields locked lands with the name and the label the console showed", async ({ page }) => {
    await page.goto("/web/components/create");

    // Choose what it is. Generic Device is the classification floor's fallback
    // and ships in every install, so this needs no fixture of its own.
    await page.getByLabel("Product").selectOption({ label: "Generic Device" });

    // Both identity fields are LOCKED on what the platform will use, and a
    // locked field posts nothing but the precondition (#699, #702). Locked is
    // READONLY and not disabled (#657), which a real browser is the only tier
    // that can check properly: the field is not editable, and it is still
    // focusable, so the value the row is about to carry has a keyboard path.
    const nameField = page.getByLabel("Name", { exact: true });
    await expect(nameField).toHaveValue(/^[a-z0-9-]+-\d+$/);
    await expect(nameField).not.toBeEditable();
    await expect(nameField).toBeEnabled();
    await nameField.focus();
    await expect(nameField).toBeFocused();
    const drafted = (await nameField.inputValue()).trim();
    // The number is real, which is the whole of #702: the field used to read
    // "device-n" here and the row then landed "device-1".
    expect(drafted).not.toContain("-n");

    const labelField = page.getByLabel("Label", { exact: true });
    await expect(labelField).not.toBeEditable();
    await expect(labelField).toBeEnabled();
    await expect(labelField).not.toHaveValue("");
    const draftedLabel = (await labelField.inputValue()).trim();

    // The override action is an icon button in each field, always present and
    // never hover-only, and focusing a locked field does not claim its pen: both
    // fields are still locked on the platform's answer after the focus above.
    await expect(page.getByRole("button", { name: "Override the name" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Override the label" })).toBeVisible();
    await expect(nameField).toHaveValue(drafted);

    await page.getByRole("button", { name: /create component/i }).click();
    // Create lands on the new leaf's Overview with a notice (#2465), where the
    // identity is rendered rather than typed.
    await page.waitForURL(/\/web\/components\/[0-9a-f-]{36}$/);
    await expect(page.getByText("Component created.")).toBeVisible();

    // What the row actually got, compared with what the operator was shown, on
    // both fields and with nothing substituted into either. A drift between the
    // draft's read of the bucket and the allocator's mint fails here and nowhere
    // else.
    await expect(page.getByText(drafted, { exact: true }).first()).toBeVisible();
    await expect(page.getByRole("heading", { level: 1 })).toContainText(draftedLabel);

    // Clean up after the run, and prove on the way that a component placed
    // nowhere is still findable: it sits in the outline's "Not placed" group,
    // whose row blade carries the confirm-delete (#799).
    await page.goto("/web/explore");
    await page.getByRole("button", { name: "Expand Not placed" }).click();
    const row = page.getByRole("treeitem").filter({ has: page.locator("[data-label]", { hasText: draftedLabel }) });
    await row.first().click();
    await expect(page.locator("aside[data-blade]")).toBeVisible();
    await page.locator("aside[data-blade]").getByRole("tab", { name: "Configure" }).click();
    await deleteFrom(page, page.locator('aside[data-blade] [data-testid="tab-rail"]'));
    await confirmInDialog(page);
    await expect(row).toHaveCount(0);
  });

  // A LAYOUT, so only a browser can witness it (#690, #861). The outline's
  // Name column is the identifier an operator scans; on a narrow window the
  // other columns give way (Standard or product, then Type, then Detail) before it
  // does, and the page itself never scrolls sideways to make room. The
  // columns follow the outline's own width, which the sidebar shares.
  for (const width of [640, 900, 1280]) {
    test(`the outline keeps its Name column readable at ${width}px`, async ({ page }) => {
      // A place to measure, made through the API and removed after: a campus
      // of one building, so the row is a folded chain with a long outer name
      // and a short location of its own.
      const made = await page.request.post("/api/v1/locations", { data: { name: `e2e-squeeze-${width}-${Date.now()}`, location_type: "campus" } });
      expect(made.ok(), `create: ${made.status()}`).toBeTruthy();
      const { id } = (await made.json()) as { id: string };
      const inner = await page.request.post("/api/v1/locations", { data: { name: `wing-${width}`, location_type: "building", parent: id } });
      expect(inner.ok(), `create: ${inner.status()}`).toBeTruthy();
      const { id: innerId } = (await inner.json()) as { id: string };
      try {
        await page.setViewportSize({ width, height: 800 });
        await page.goto("/web/explore");
        const row = page.getByRole("treeitem").filter({ has: page.locator("[data-label]", { hasText: new RegExp(`^Wing ${width}$`) }) });
        await expect(row).toBeVisible();
        // The location's own name is what a folded row exists to show: the outer
        // path gives way before it does.
        const clipped = await row.locator("[data-label]").evaluate((el) => el.scrollWidth > el.clientWidth);
        expect(clipped, `the row's own name is cut short at ${width}px`).toBe(false);
        // The Name cell is the row's first grid cell.
        const box = await row.locator(":scope > *").first().boundingBox();
        expect(box, `no Name cell at ${width}px`).not.toBeNull();
        expect(box!.width, `Name is ${Math.round(box!.width)}px at ${width}px`).toBeGreaterThanOrEqual(100);
        const tree = (await page.getByRole("tree").boundingBox())!;
        const health = (await row.getByTestId("health").boundingBox())!;
        expect(health.x + health.width, `Health runs past the card at ${width}px`).toBeLessThanOrEqual(tree.x + tree.width);
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
        expect(overflow, `the page scrolls sideways at ${width}px`).toBeLessThanOrEqual(0);
      } finally {
        await page.request.delete(`/api/v1/locations/${innerId}`);
        await page.request.delete(`/api/v1/locations/${id}`);
      }
    });
  }

  // #2438: a component serving two systems wears an "also in" chip; the chip
  // gives way first, so the component's own name stays whole beside it.
  for (const width of [1320, 1024]) {
    test(`the outline keeps a shared component's name readable beside its also-in chip at ${width}px`, async ({ page }) => {
      const stamp = Date.now();
      const made: { kind: string; name: string }[] = [];
      const post = async (kind: string, data: Record<string, unknown>) => {
        const res = await page.request.post(`/api/v1/${kind}`, { data });
        expect(res.ok(), `create ${kind}: ${res.status()}`).toBeTruthy();
        made.push({ kind, name: data.name as string });
        return (await res.json()) as { id: string };
      };
      try {
        await post("locations", { name: `e2e-shared-${width}-${stamp}`, location_type: "campus" });
        const sysA = `boardroom-conference-system-${stamp}`;
        const sysB = `auditorium-presentation-system-${stamp}`;
        const comp = `lifecycle-hub-${width}-${stamp}`;
        for (const n of [sysA, sysB]) await post("systems", { name: n, location: `e2e-shared-${width}-${stamp}` });
        const { id } = await post("components", { name: comp, product: "generic-device", location: `e2e-shared-${width}-${stamp}` });
        for (const n of [sysA, sysB]) {
          const put = await page.request.put(`/api/v1/systems/${n}/members/${comp}`);
          expect(put.ok(), `bind ${n}: ${put.status()}`).toBeTruthy();
        }
        await page.setViewportSize({ width, height: 800 });
        await page.goto(`/web/explore?node=${id}`);
        // The component's label is its product's ("Generic Device"); the chip is what finds it.
        const row = page.getByRole("treeitem").filter({ has: page.locator("[data-also-in]") }).first();
        await expect(row).toBeVisible();
        await expect(row.locator("[data-also-in]")).toBeVisible();
        const name = row.locator("[data-label]");
        const box = (await name.boundingBox())!;
        expect(box.width, `the name is ${Math.round(box.width)}px beside the chip at ${width}px`).toBeGreaterThanOrEqual(64);
        // Wide, the whole name fits beside the full chip; narrow, the chip is a count and the name keeps its minimum.
        if (width >= 1320) {
          const clipped = await name.evaluate((el) => el.scrollWidth > el.clientWidth);
          expect(clipped, `the component's name is cut short at ${width}px`).toBe(false);
        }
      } finally {
        for (const m of made.reverse()) await page.request.delete(`/api/v1/${m.kind}/${m.name}`);
      }
    });
  }

  test("explore: create where you stand, the outline shows it, a link reveals it, a row opens it", async ({ page }) => {
    // The e2e database starts with the boot seed only, so the locations under
    // test are created here: a campus, two buildings under it from the row's
    // own +, and a system in the first.
    const stamp = Date.now();
    const campus = `e2e-fleet-${stamp}`;
    // A shipped fleet renders a location's label from its name
    // ({{title (words .Name)}}, ADR-0105).
    const titled = (n: string) => n.split("-").map((w) => w.charAt(0).toUpperCase() + w.slice(1)).join(" ");
    const campusLabel = titled(campus);
    const buildingLabel = titled(`${campus}-b`);
    const rowOf = (label: string) => page.getByRole("treeitem").filter({ has: page.locator("[data-label]", { hasText: new RegExp(`^${label}$`) }) });

    await page.goto("/web/locations/create");
    await page.getByLabel("Location type").selectOption("campus");
    await page.getByLabel("Name", { exact: true }).fill(campus);
    await page.getByRole("button", { name: /create location/i }).click();
    await page.waitForURL(/\/web\/locations\/[0-9a-f-]{36}/);
    const campusId = page.url().match(/locations\/([0-9a-f-]{36})/)![1];

    // Create where you stand: the row's + places the new row under it. Once
    // the campus holds one building the two fold into one row ("Campus /
    // Building"), and its + still offers the campus as its own section, which
    // is how the second building lands beside the first.
    const buildingIds: string[] = [];
    for (const suffix of ["b", "c"]) {
      await page.goto("/web/explore");
      await page.getByRole("button", { name: new RegExp(`^Add under ${campusLabel}( / |$)`) }).click();
      await page.getByRole("group", { name: `Under ${campusLabel}`, exact: true }).getByRole("button", { name: "Location", exact: true }).click();
      await page.waitForURL(/\/web\/locations\/create\?under=/);
      await page.getByLabel("Location type").selectOption("building");
      await page.getByLabel("Name", { exact: true }).fill(`${campus}-${suffix}`);
      await page.getByRole("button", { name: /create location/i }).click();
      await page.waitForURL(/\/web\/locations\/[0-9a-f-]{36}$/);
      buildingIds.push(page.url().match(/locations\/([0-9a-f-]{36})/)![1]);
    }
    const [buildingId, secondId] = buildingIds;

    // Prove the placement through the API before judging the render: both
    // buildings must actually sit under the campus, or the outline is being
    // asked the wrong question.
    for (const id of buildingIds) {
      const body = (await (await page.request.get(`/api/v1/locations/${id}`)).json()) as { parent_id?: string; location_type?: string };
      expect(body.parent_id, `location ${id} parent`).toBe(campusId);
      expect(body.location_type, `location ${id} type`).toBe("building");
    }

    // The system goes in the first building, from that row's +.
    await page.goto(`/web/explore?node=${buildingId}`);
    await rowOf(buildingLabel).getByRole("button", { name: `Add under ${buildingLabel}` }).click();
    await page.getByRole("button", { name: "System", exact: true }).click();
    await page.waitForURL(/\/web\/systems\/create\?under=/);
    await page.getByLabel("Name", { exact: true }).fill(`${campus}-sys`);
    await page.getByRole("button", { name: /create system/i }).click();
    await page.waitForURL(/\/web\/systems\/[0-9a-f-]{36}$/);
    const systemId = page.url().match(/systems\/([0-9a-f-]{36})/)![1];

    // The outline: the campus says what it holds in the catalog's words, and
    // expanding it shows both buildings. Expansion persists per browser by
    // design, and the reveal above opened the campus, so start collapsed.
    await page.evaluate(() => localStorage.removeItem("explore-open"));
    await page.goto("/web/explore");
    await expect(rowOf(campusLabel)).toContainText("2 buildings");
    await rowOf(campusLabel).getByRole("button", { name: `Expand ${campusLabel}` }).click();
    await expect(rowOf(buildingLabel)).toBeVisible();
    await expect(rowOf(titled(`${campus}-c`))).toBeVisible();

    // A name-shaped link reveals the row, expanded down to it and selected.
    await page.goto(`/web/explore?node=${campus}-b`);
    await expect(rowOf(buildingLabel)).toHaveAttribute("aria-selected", "true");

    // A location holding one system opens as that system.
    await rowOf(buildingLabel).click();
    await expect(page.locator("aside[data-blade]")).toHaveAttribute("aria-labelledby", `blade-title-system-${systemId}`);

    // Its address opens the location all the same (#4154), which lists the one
    // system there; that card opens the system.
    await page.goto(`/web/locations/${buildingId}`);
    await expect(page.getByTestId("location-subject")).toBeVisible();
    await expect(page).toHaveURL(new RegExp(`/web/locations/${buildingId}$`));
    await page.getByTestId(`system-summary-${systemId}`).click();
    await page.waitForURL(new RegExp(`/web/systems/${systemId}$`));
    // The title is the location's label, with the system's own name beside it
    // since the label alone does not name the system (#3314).
    const title = page.getByRole("heading", { level: 1 });
    await expect(title).toContainText(buildingLabel);
    await expect(title.locator("[data-system-address]")).toHaveText(`${campus}-sys`);
    await expect(page.getByTestId("location-card")).toBeVisible();
    // The Explore crumb goes back up to where you were: the outline opened
    // down to this row and selected. The crumb is a link (#875), its
    // address in the DOM.
    const exploreCrumb = page.getByTestId("breadcrumb").getByRole("link", { name: "Explore" });
    await expect(exploreCrumb).toHaveAttribute("href", `/web/explore?node=${systemId}`);
    await exploreCrumb.click();
    // The outline adds what it has opened to the address (#3893).
    await page.waitForURL(new RegExp(`/web/explore\\?node=${systemId}(&expanded=|$)`));
    await expect(rowOf(buildingLabel)).toHaveAttribute("aria-selected", "true");

    // The campus holds two buildings and no system: a folder, its own card
    // and the outline beneath it. And it settles: the live console once
    // re-read the fleet view hundreds of times a second on a location's view.
    let fleetReads = 0;
    page.on("request", (r) => { if (r.url().includes("/api/v1/views/fleet")) fleetReads++; });
    await page.goto(`/web/locations/${campusId}`);
    await expect(page.getByTestId("location-subject")).toBeVisible();
    await expect(page.getByTestId("beneath").getByRole("treeitem")).toHaveCount(2);
    await page.waitForTimeout(1500);
    expect(fleetReads, "fleet view reads while the folder sat open").toBeLessThan(5);

    // The retired canvas address lands on the outline.
    await page.goto("/web/fleet");
    await page.waitForURL(/\/web\/explore(\?expanded=[^&]*)?$/);
    await expect(page.getByRole("tree", { name: "Locations" })).toBeVisible();

    // Clean up: the system through its blade (the blade delete under test),
    // then the locations through the API on the browser's own session.
    await page.goto(`/web/explore?node=${buildingId}`);
    await rowOf(buildingLabel).click();
    await page.locator("aside[data-blade]").getByRole("tab", { name: "Configure" }).click();
    // The system's own face, and its only Delete.
    await deleteFrom(page, page.locator('aside[data-blade] [data-testid="tab-rail"]'));
    await confirmInDialog(page);
    await expect(page.locator("aside[data-blade]")).toHaveCount(0);
    await expect.poll(async () => (await page.request.get(`/api/v1/systems/${systemId}`)).status()).toBe(404);
    for (const id of [buildingId, secondId, campusId]) {
      const res = await page.request.delete(`/api/v1/locations/${id}`);
      expect(res.ok(), `delete location ${id}: ${res.status()}`).toBeTruthy();
    }
    await page.goto("/web/explore");
    await expect(rowOf(campusLabel)).toHaveCount(0);
  });
  // #1346: an admin makes a target, tests it and reads the receiver's answer,
  // reveals its masked URL, then writes the action rule that sends to it in the
  // expression editor, switches it off and on, and removes both. The e2e
  // server names no egress allow list and has no route to the world, so the
  // target's host never resolves: the test's answer is the honest reason.
  // #2463: each tree tier deletes from its own page, and a refused delete
  // names its blockers in the confirm, each with its own Delete, so the
  // cleanup finishes in the same dialog. (The blade deletes are driven above.)
  test("delete from the page: the confirm names what is in the way and clears it in place", async ({ page }) => {
    const stamp = Date.now();
    const site = `e2e-del-site-${stamp}`;
    const sys = `e2e-del-sys-${stamp}`;
    const comp = `e2e-del-comp-${stamp}`;
    expect((await page.request.post("/api/v1/locations", { data: { name: site, location_type: "campus" } })).ok()).toBeTruthy();
    expect((await page.request.post("/api/v1/systems", { data: { name: sys, location: site } })).ok()).toBeTruthy();
    const made = await page.request.post("/api/v1/components", { data: { name: comp, product: "generic-device", location: site } });
    expect(made.ok()).toBeTruthy();
    const compId = ((await made.json()) as { id: string }).id;
    expect((await page.request.post("/api/v1/endpoints", { data: { transport: "icmp", component: comp, params: { target: "127.0.0.1" } } })).ok()).toBeTruthy();
    const dialog = page.getByRole("alertdialog");
    const blockers = dialog.getByTestId("delete-blockers");

    // The component owns an endpoint: refused, the endpoint named, deleted in
    // place, and the retry from the same dialog succeeds.
    await page.goto(`/web/components/${comp}?tab=configure`);
    await deleteFrom(page, page.getByTestId("tab-rail"));
    await expect(dialog).toHaveAccessibleName(`Delete component "${comp}"?`);
    await dialog.locator("footer").getByRole("button", { name: "Delete component" }).click();
    await expect(blockers.locator("[data-blocker^='endpoint:']")).toHaveCount(1);
    await blockers.getByRole("button", { name: /^Delete endpoint/ }).click();
    await blockers.getByRole("button", { name: /^Confirm delete endpoint/ }).click();
    await expect(blockers).toContainText("Nothing left in the way");
    await dialog.locator("footer").getByRole("button", { name: "Delete component" }).click();
    await expect(dialog).toHaveCount(0);
    await expect.poll(async () => (await page.request.get(`/api/v1/components/${compId}`)).status()).toBe(404);

    // The location has its own page though it holds one system (#4154), with
    // its own Delete. Refused: the system is named as a link to its own page,
    // deleted in place, and the location goes on the retry.
    await page.goto(`/web/locations/${site}?tab=configure`);
    await expect(page).toHaveURL(new RegExp(`/web/locations/`));
    await deleteFrom(page, page.getByTestId("tab-rail"));
    await dialog.locator("footer").getByRole("button", { name: "Delete location" }).click();
    await expect(blockers.locator(`[data-blocker="system:${sys}"]`).getByRole("link")).toBeVisible();
    await blockers.getByRole("button", { name: /^Delete system/ }).click();
    await blockers.getByRole("button", { name: /^Confirm delete system/ }).click();
    await expect(blockers).toContainText("Nothing left in the way");
    await dialog.locator("footer").getByRole("button", { name: "Delete location" }).click();
    await expect(dialog).toHaveCount(0);

    // A system deletes from its own page too.
    const lone = `e2e-del-lone-${stamp}`;
    expect((await page.request.post("/api/v1/systems", { data: { name: lone } })).ok()).toBeTruthy();
    await page.goto(`/web/systems/${lone}?tab=configure`);
    await deleteFrom(page, page.getByTestId("tab-rail"));
    await confirmInDialog(page);
    await expect.poll(async () => (await page.request.get(`/api/v1/systems/${lone}`)).status()).toBe(404);
    await expect.poll(async () => (await page.request.get(`/api/v1/locations/${site}`)).status()).toBe(404);
  });

  test("notifications: a target is made, tested and revealed; an action rule sends to it", async ({ page }) => {
    const stamp = Date.now();
    const target = `e2e-hook-${stamp}`;
    const rule = `e2e-page-${stamp}`;
    const blade = page.locator("aside[data-blade]");

    await page.goto("/web/notification-targets");
    await page.getByRole("button", { name: "New target" }).click();
    await page.getByPlaceholder("ops-chat").fill(target);
    await page.getByPlaceholder("https://chat.example.com/hooks/ops").fill(`https://hooks.example.invalid/ops?token=${stamp}`);
    await page.getByRole("button", { name: /create target/i }).click();

    // Create opens the new target's blade; its URL reads masked to scheme and host.
    await expect(blade.getByTestId("target-url")).toHaveText("https://hooks.example.invalid/…");
    await blade.getByRole("button", { name: "Reveal" }).click();
    await expect(blade.getByTestId("target-url")).toHaveText(`https://hooks.example.invalid/ops?token=${stamp}`);
    await blade.getByRole("button", { name: "Send a test" }).click();
    const result = blade.getByTestId("target-test-result");
    await expect(result).toHaveAttribute("data-ok", "false");
    await expect(result).toContainText("Not delivered");

    // The rule: the when is checked as it is typed, then saved.
    await page.goto("/web/action-rules");
    await page.getByRole("button", { name: "New action rule" }).click();
    await page.getByPlaceholder("page-ops").fill(rule);
    await page.locator(".cm-content").click();
    await page.keyboard.type("severity_rank >= 40");
    await expect(page.getByText("Compiles; yields bool.")).toBeVisible();
    await page.getByRole("group", { name: "Send to" }).getByLabel(target).check();
    await page.getByRole("button", { name: /create action rule/i }).click();
    await expect(blade.getByTestId("action-rule-when")).toHaveText("severity_rank >= 40");

    // The enabled switch, from the blade footer.
    await blade.getByRole("button", { name: "Disable" }).click();
    await expect(blade.getByTestId("action-rule-status")).toHaveText("disabled");
    await blade.getByRole("button", { name: "Enable" }).click();
    await expect(blade.getByTestId("action-rule-status")).toHaveText("enabled");

    // A target a rule sends to cannot be deleted; the rule goes first.
    expect((await page.request.delete(`/api/v1/notification-targets/${target}`)).status()).toBe(409);
    await blade.getByRole("button", { name: "More actions" }).click();
    await blade.locator(".dropdown-content").getByRole("button", { name: "Delete" }).click();
    await confirmInDialog(page);
    await expect(blade).toHaveCount(0);
    await expect.poll(async () => (await page.request.get(`/api/v1/action-rules/local/${rule}`)).status()).toBe(404);
    expect((await page.request.delete(`/api/v1/notification-targets/${target}`)).ok()).toBeTruthy();
  });

  // #3257: a rule binds where it applies and is overridden there, one model
  // for every kind. A rule made bound nowhere says so on its blade and binds to
  // a product from it; the product's blade then lists it, a field overridden
  // there reads overridden here, and Inherit hands it back.
  test("rules: bind a rule to a product from its blade, then override and inherit a field on the product", async ({ page }) => {
    const trouble = watchTrouble(page);
    const rule = `e2e-bind-${Date.now()}`;
    const blade = page.locator("aside[data-blade]");
    const created = await page.request.post("/api/v1/event-rules", {
      data: { name: rule, sample_key: "endpoint-reachable", fire_criteria: { expr: 'value == "down"' }, fire_event_type: "rule-fired", severity: "warning" },
    });
    expect(created.ok()).toBeTruthy();
    const products = (await (await page.request.get("/api/v1/products")).json()).products as { name: string; namespace: string; label?: string }[];
    const product = products[0];
    const productLabel = product.label || product.name;

    await page.goto(`/web/event-rules?open=local/${rule}`);
    const bindings = blade.getByTestId("rule-bindings");
    await expect(bindings.getByTestId("bindings-empty")).toContainText("Bound nowhere");
    await bindings.getByRole("button", { name: "Bind", exact: true }).click();
    await bindings.getByLabel("Bind to product").fill(productLabel);
    await page.getByRole("option").filter({ hasText: product.name }).first().click();
    await bindings.getByTestId("bind-form").getByRole("button", { name: "Bind", exact: true }).click();
    await expect(bindings.getByTestId(`binding-product:${product.name}`)).toBeVisible();

    await page.goto(`/web/products?open=${product.namespace}/${product.name}`);
    const row = blade.getByTestId(`effective-rule-${rule}`);
    // On the row, or once under the list when every rule here is bound the same
    // way, as it is when a shipped rule is bound to the same product.
    await expect(row).toBeVisible();
    await expect(row.getByTestId("rule-via").or(blade.getByTestId("effective-component-event").getByTestId("rule-via-shared"))).toHaveText(/^(Each )?bound here\.?$/);
    await row.getByRole("button", { name: `Show how ${rule} applies here` }).click();
    await row.getByRole("button", { name: `Override Severity for ${rule}` }).click();
    await row.getByLabel(`Severity for ${rule}`, { exact: true }).selectOption("high");
    await row.getByRole("button", { name: `Save Severity for ${rule}` }).click();
    const severity = row.locator('[data-field="severity"]');
    await expect(severity).toHaveAttribute("data-origin", "overridden");
    await row.getByRole("button", { name: `Inherit Severity for ${rule}` }).click();
    await expect(severity).toHaveAttribute("data-origin", "inherited");

    expect((await page.request.delete(`/api/v1/event-rules/local/${rule}`)).ok()).toBeTruthy();
    expect(trouble).toEqual([]);
  });

  // #3257: what the console offers on rules is the server's answer, not whether
  // the person holds the permission somewhere. Deploy at another location and
  // Viewer here reads this system and may not change it, so its rules show with
  // no write. With Deploy here, the writes are offered (ADR-4464).
  test("rules: a deploy grant is offered a rule write only on the systems at its own location", async ({ page, browser, baseURL }) => {
    const stamp = Date.now();
    const site = `e2e-deploy-site-${stamp}`;
    const other = `e2e-deploy-other-${stamp}`;
    const sys = `e2e-deploy-sys-${stamp}`;
    const user = `e2e-deploy-${stamp}`;
    const password = "Deploy-pass-3257-xyz";
    const loc = await page.request.post("/api/v1/locations", { data: { name: site, location_type: "campus" } });
    expect(loc.ok()).toBeTruthy();
    const locId = ((await loc.json()) as { id: string }).id;
    expect((await page.request.post("/api/v1/locations", { data: { name: other, location_type: "campus" } })).ok()).toBeTruthy();
    const made = await page.request.post("/api/v1/systems", { data: { name: sys, location: site } });
    expect(made.ok()).toBeTruthy();
    const sysId = ((await made.json()) as { id: string }).id;
    const u = await page.request.post("/api/v1/users", { data: { username: user, label: "E2E Deploy", password } });
    expect(u.ok()).toBeTruthy();
    const userId = ((await u.json()) as { id: string }).id;
    const grant = async (role: string, at: string) =>
      expect((await page.request.post(`/api/v1/users/${userId}/grants`, { data: { role, scope_kind: "location", scope_id: at } })).ok()).toBeTruthy();
    await grant("deploy", other);
    await grant("viewer", locId);

    await page.goto(`/web/systems/${sysId}`);
    await expect(page.getByTestId("system-rules").getByRole("button", { name: /^Bind an? .* here$/ }).first()).toBeVisible();

    const ctx = await browser.newContext({ baseURL });
    const as = await ctx.newPage();
    await as.goto("/web/login");
    await as.locator("#login-username").fill(user);
    await as.locator("#login-password").fill(password);
    await as.getByRole("button", { name: "Sign in", exact: true }).click();
    await as.waitForURL((url) => !url.pathname.endsWith("/login"));
    // Watched once signed in: the login page's own session probe answers 401.
    const trouble = watchTrouble(as);
    await as.goto(`/web/systems/${sysId}`);
    const rules = as.getByTestId("system-rules");
    // Every system has the shipped health rules (#3697): they read here, with
    // nothing to change them by on this system, opened or closed.
    const shipped = rules.getByTestId("effective-rule-component-outage");
    await shipped.getByRole("button", { name: "Show how component-outage applies here" }).click();
    await expect(shipped.locator('[data-field="severity"]')).toBeVisible();
    await expect(rules.getByRole("button", { name: /^(Bind an? .* here|Unbind|Override|Inherit|Disable|Enable)/ })).toHaveCount(0);

    await grant("deploy", locId);
    await as.reload();
    await expect(rules.getByRole("button", { name: /^Bind an? .* here$/ }).first()).toBeVisible();
    expect(trouble).toEqual([]);
    await ctx.close();
    await page.request.delete(`/api/v1/users/${userId}`);
  });

  test("platform health: the Home tile opens the page, which names the build, its verdict and a row per outpost", async ({ page }) => {
    await page.goto("/web/");
    const tile = page.getByTestId("home-platform");
    await expect(tile).toContainText(/not up/);
    await tile.click();
    await page.waitForURL(/\/web\/platform$/);
    // One name: the sidebar door, the top bar and the heading (#2446).
    await expect(page.getByRole("heading", { level: 1, name: "Platform health" })).toBeVisible();
    await expect(page.locator("aside").getByRole("link", { name: "Platform health" })).toBeVisible();

    // The header: the build the server booted, how long it has been up, and the
    // platform system's health, all read from the platform's own components.
    const header = page.getByTestId("platform-header");
    await expect(header.getByTestId("platform-version").first()).not.toHaveText(/not reported/);
    await expect(header.getByTestId("platform-uptime").first()).not.toHaveText(/not reported/);
    await expect(header.getByTestId("platform-health")).toContainText(/healthy|degraded|outage/);
    // The banner says "Lab instance"; the page does not say it a second time.
    await expect(page.getByTestId("platform-lab")).toHaveCount(0);

    // The sections open folded; the outposts open on demand and the open state is
    // the URL's, so it survives a reload.
    await expect(page.getByTestId("platform-outposts")).toHaveCount(0);
    await page.getByTestId("section-outposts").getByRole("button", { expanded: false }).click();
    await expect(page).toHaveURL(/open=outposts/);
    await page.reload();
    await expect(page.getByTestId("platform-outposts")).toBeVisible();

    // A row for every enrolled outpost, and a checkin figure on each that has
    // checked in (the empty scenario enrolls none; the read-platform-health
    // walkthrough drives a live row).
    const outposts = (await (await page.request.get("/api/v1/outposts")).json()) as {
      outposts?: { name: string; enrolled: boolean; last_heartbeat_at?: string }[];
    };
    for (const n of (outposts.outposts ?? []).filter((x) => x.enrolled)) {
      const row = page.getByTestId(`platform-outpost-${n.name}`);
      await expect(row).toBeVisible();
      if (n.last_heartbeat_at) await expect(row.locator("[data-figure=checkin-age]")).not.toHaveText(/not reported/);
    }
  });

  // The closed loop (#1647), on the second lab run.sh brings up: the dev fleet
  // with its outpost and the simulator beside it, its seeded faults impaired
  // (#2434). Once the ring holds a window the section reads measured for every
  // outpost, and the lab loses nothing it did not break on purpose: every gap
  // reads 0 (or no figure, where the sim does not observe the hop) unless the
  // console reads it as expected under an applied impairment, and no gap reads
  // as a fault. Every protocol with a poll target
  // reached the simulator: requests it received, or, for a probe that only
  // connects or logs in and asks nothing (ssh, telnet), connections its
  // listener accepted.
  test("platform health @simulator: every simulated outpost reads measured, no gap open, every polled protocol reached", async ({ page }) => {
    test.skip(!process.env.OG_E2E_SIMULATOR, "needs a lab with a simulator (run.sh's second phase)");
    test.setTimeout(150_000);
    await page.goto("/web/platform?open=simulation");
    const section = page.getByTestId("platform-simulation");
    await expect(section).toBeVisible({ timeout: 30_000 });
    const cards = section.locator("[data-testid^=platform-sim-][data-state]");
    await expect(cards.first()).toBeVisible({ timeout: 30_000 });

    // The ring fills: a window and the bracket after it, at the lab's bracket,
    // over a fleet the scenario has finished seeding (a window bracketed
    // before its poll tasks existed counts no target).
    await expect
      .poll(
        async () =>
          (
            await cards.evaluateAll((els) =>
              els.map((e) => {
                const polled = [...e.querySelectorAll("[data-testid=platform-sim-protocol]")].some((r) => Number(r.getAttribute("data-poll-targets")) > 0);
                return `${e.getAttribute("data-state")}${polled ? " polled" : ""}`;
              }),
            )
          ).join(","),
        { timeout: 120_000, intervals: [2_000] },
      )
      .toMatch(/^measured polled(,measured polled)*$/);

    for (const card of await cards.all()) {
      const outpost = await card.getAttribute("data-testid");
      const gaps = await card.getByTestId("platform-sim-gap").evaluateAll((els) =>
        els.map((e) => ({ gap: e.getAttribute("data-gap"), protocol: e.getAttribute("data-protocol"), ratio: e.getAttribute("data-ratio"), tone: e.getAttribute("data-tone") })),
      );
      expect(gaps.length, `${outpost} reads its gaps`).toBeGreaterThan(0);
      for (const g of gaps) {
        expect(g.tone, `${outpost} ${g.gap} ${g.protocol} reads as a fault`).not.toBe("fault");
        if (g.tone !== "expected") expect(["0", ""], `${outpost} ${g.gap} ${g.protocol} ratio`).toContain(g.ratio);
      }

      const polled = await card.getByTestId("platform-sim-protocol").evaluateAll((els) =>
        els.map((e) => ({
          protocol: e.getAttribute("data-protocol"),
          targets: Number(e.getAttribute("data-poll-targets")),
          accepted: Number(e.getAttribute("data-accepted")),
          received: Number(e.getAttribute("data-received")),
        })),
      );
      expect(polled.filter((p) => p.targets > 0).length, `${outpost} has a polled protocol`).toBeGreaterThan(0);
      expect(polled.some((p) => p.targets > 0 && p.received > 0), `${outpost} received a polled request`).toBe(true);
      for (const p of polled.filter((x) => x.targets > 0)) expect(p.received + p.accepted, `${outpost} ${p.protocol} received or accepted`).toBeGreaterThan(0);
    }
  });

  test("platform health: lost work draws every hop the view serves, its ratio 0 for every kind it carried, and lists each hop's components", async ({ page }) => {
    type Figure = { in: number; out: number; loss?: number };
    type Pipeline = {
      hops: { id: string; label: string; kinds: { kind: string; last_hour: Figure }[] | null; total: { last_hour: Figure }; by_component: { name: string }[] | null }[] | null;
    };
    await page.goto("/web/platform?open=pipeline");
    const flow = page.getByTestId("pipeline");
    await expect(flow).toBeVisible();

    // The hops are the view's, in its order; the empty scenario enrolls no outpost,
    // so a hop here may carry nothing yet (not reported, never a fake 0) and the
    // find-where-work-is-lost walkthrough drives the live figures on the dev lab.
    const view = (await (await page.request.get("/api/v1/views/platform")).json()) as { pipeline?: Pipeline };
    const hops = view.pipeline?.hops ?? [];
    expect(hops.length).toBeGreaterThan(0);
    await expect(flow.locator("[data-hop]")).toHaveCount(hops.length);
    for (const [i, h] of hops.entries()) {
      const button = flow.locator("[data-hop]").nth(i);
      await expect(button).toHaveAttribute("data-hop", h.id);
      await expect(button).toContainText(h.label);
      const carried = (h.kinds ?? []).filter((k) => k.last_hour.in > 0);
      if (carried.length === 0) {
        await expect(button.getByTestId("hop-loss")).toHaveText(/not reported|nothing in/);
        continue;
      }
      // A hop that took work in shows a nonzero in and a 0% ratio, for all kinds
      // summed and for each kind it carried.
      await expect(button.getByTestId("hop-in")).not.toHaveText("0");
      await expect(button.getByTestId("hop-loss")).toHaveText("0%");
      for (const k of carried) {
        await flow.getByRole("group", { name: "Kind" }).getByRole("button", { name: new RegExp(`^${k.kind}$`, "i") }).click();
        await expect(button.getByTestId("hop-loss")).toHaveText("0%");
      }
      await flow.getByRole("group", { name: "Kind" }).getByRole("button", { name: "All" }).click();

      // Selecting the hop opens its explainer, a row per component that records it.
      await button.click();
      const detail = flow.getByTestId("pipeline-hop-detail");
      await expect(detail).toContainText(h.label);
      for (const c of h.by_component ?? []) await expect(detail.getByTestId(`pipeline-component-${c.name}`)).toBeVisible();
      await button.click();
      await expect(detail).toHaveCount(0);
    }
  });

  test("platform health: after a report window each server panel shows a figure and the ingest lag sparkline has points", async ({ page }) => {
    // A report window is a minute by default; the first lands one window after
    // boot, the ingest lag one window after a batch commits.
    test.setTimeout(240_000);

    // The empty scenario runs no outpost, so nothing is ingested on its own: push
    // one sample through the ingest lane, a few seconds old, so the server has a
    // lag to report.
    const name = `e2e-ingest-${Date.now()}`;
    expect((await page.request.post("/api/v1/components", { data: { name, product: "generic-device" } })).ok()).toBeTruthy();
    const pushed = await page.request.post("/api/v1/telemetry:push", {
      data: {
        owner: { kind: "component", ref: name },
        metrics: [{ name: "room-temperature", value: 21.5, ts: new Date(Date.now() - 3_000).toISOString() }],
      },
    });
    expect(pushed.status()).toBe(202);

    // Wait out the window on the view the page reads, not on the page.
    type View = { servers?: { groups?: { name: string; figures?: { key: string }[] }[] }[] };
    await expect
      .poll(
        async () => {
          const v = (await (await page.request.get("/api/v1/views/platform")).json()) as View;
          const groups = v.servers?.[0]?.groups ?? [];
          const reported = (g: string) => (groups.find((x) => x.name === g)?.figures ?? []).length > 0;
          const lag = (groups.find((x) => x.name === "ingest")?.figures ?? []).some((f) => f.key === "ingest-lag");
          return ["requests", "ingest", "queues", "retention"].every(reported) && lag;
        },
        { timeout: 200_000, intervals: [5_000] },
      )
      .toBe(true);

    await page.goto("/web/platform");
    const set = page.locator("[data-testid^=server-panels-]").first();
    // The server's section opens on demand (#2446), and says so in the address.
    await set.getByRole("button", { expanded: false }).click();
    await expect(page).toHaveURL(/open=server-/);
    for (const panel of ["requests", "ingest", "queues", "retention"]) {
      const rows = set.getByTestId(`server-panel-${panel}`).locator("tr[data-testid^=panel-row-]");
      await expect(rows.filter({ hasNotText: /not reported/ }).first()).toBeVisible();
    }
    await expect(set.locator("tr[data-testid=panel-row-ingest-lag] [data-testid=sparkline]")).toBeVisible();

    expect((await page.request.delete(`/api/v1/components/${name}`)).ok()).toBeTruthy();
  });
});
