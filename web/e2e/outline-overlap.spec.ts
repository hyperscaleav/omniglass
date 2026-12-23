import { test, expect, type Locator, type Page } from "@playwright/test";
import { signIn, settleLayout } from "./drive.mjs";

// A LAYOUT, so only a browser can witness it (#3975). A row that shows a
// system's label beside a place's long label and a long path must keep every
// piece of text inside the Name column. Before the fix the place's own name
// refused to shrink, so it printed over the Type column and the system's label
// was squeezed to nothing. Run via `make test-e2e`.
const USER = process.env.OG_E2E_USER;
const PASSWORD = process.env.OG_E2E_PASSWORD;

type Box = { left: number; right: number; width: number };
const box = (l: Locator) => l.evaluate((el) => { const r = el.getBoundingClientRect(); return { left: r.left, right: r.right, width: r.width }; }) as Promise<Box>;

// The row's own cells: the Name column is the first, the next column starts where Name ends.
async function measure(row: Locator) {
  const cells = row.locator(":scope > *");
  const name = await box(cells.nth(0));
  // Text stops short of the cell's right padding, so it never touches the next column.
  const pad = await cells.nth(0).evaluate((el) => parseFloat(getComputedStyle(el).paddingRight));
  name.right -= pad;
  const next = await box(cells.nth(1));
  return {
    cell: name,
    next,
    system: await box(row.locator("[data-system-label]")),
    place: await box(row.locator("[data-label]")),
  };
}

async function expectInsideName(row: Locator, where: string) {
  const m = await measure(row);
  expect(m.place.right, `the place's name passes the Name column at ${where} (${Math.round(m.place.right)} > ${Math.round(m.cell.right)})`).toBeLessThanOrEqual(m.cell.right);
  expect(m.system.right, `the system's label passes the Name column at ${where}`).toBeLessThanOrEqual(m.cell.right);
  expect(m.system.width, `the system's label is squeezed to ${Math.round(m.system.width)}px at ${where}`).toBeGreaterThanOrEqual(96);
  return m;
}

test.describe("a long system label and a long place label stay in the Name column (#3975)", () => {
  test.skip(!USER || !PASSWORD, "set OG_E2E_USER/OG_E2E_PASSWORD (run via `make test-e2e`)");

  // A campus, a building and a room, each with a long label, and a system at
  // the room with its own long label. The three places fold into one row.
  async function build(page: Page, tag: string) {
    const made: { kind: string; name: string }[] = [];
    const labels = {
      system: `Fourth Floor Video Conferencing ${tag}`,
      place: `Mille Lacs East Wing Conference ${tag}`,
      campus: `Branch Office Campus Long Name ${tag}`,
      building: `Main Administration Building ${tag}`,
    };
    const post = async (kind: string, data: Record<string, unknown>) => {
      const res = await page.request.post(`/api/v1/${kind}`, { data });
      expect(res.ok(), `create ${kind}: ${res.status()}`).toBeTruthy();
      made.push({ kind, name: data.name as string });
    };
    try {
      await post("locations", { name: `e2e-ov-campus-${tag}`, label: labels.campus, location_type: "campus" });
      await post("locations", { name: `e2e-ov-bldg-${tag}`, label: labels.building, location_type: "building", parent: `e2e-ov-campus-${tag}` });
      await post("locations", { name: `e2e-ov-room-${tag}`, label: labels.place, location_type: "room", parent: `e2e-ov-bldg-${tag}` });
      await post("systems", { name: `e2e-ov-sys-${tag}`, label: labels.system, location: `e2e-ov-room-${tag}` });
    await post("components", { name: `e2e-ov-comp-${tag}`, product: "generic-device", location: `e2e-ov-room-${tag}` });
    } catch (e) {
      await clean(page, made);
      throw e;
    }
    return { labels, made };
  }

  async function clean(page: Page, made: { kind: string; name: string }[]) {
    for (const m of [...made].reverse()) await page.request.delete(`/api/v1/${m.kind}/${m.name}`);
  }

  test("a component's search row holds its whole address in one tooltip", async ({ page }) => {
    await signIn(page);
    const tag = `comp-${Date.now()}`;
    const { labels, made } = await build(page, tag);
    try {
      await page.setViewportSize({ width: 900, height: 800 });
      await page.goto("/web/explore");
      const filter = page.getByPlaceholder(/filter by name/);
      await filter.fill(`e2e-ov-comp-${tag}`);
      await filter.press("Enter");
      const row = page.getByRole("list", { name: "Matches" }).getByRole("listitem").first();
      await expect(row).toBeVisible();
      await settleLayout(page);
      await row.locator("[data-label]").hover();
      await expect(page.getByRole("tooltip")).toHaveCount(1);
      await expect(page.getByRole("tooltip")).toContainText(`${labels.place}`);
    } finally {
      await clean(page, made);
    }
  });

  for (const width of [1320, 900, 640]) {
    test(`the outline row keeps both names in the Name column at ${width}px`, async ({ page }) => {
      await signIn(page);
      const { labels, made } = await build(page, `${width}-${Date.now()}`);
      try {
        await page.setViewportSize({ width, height: 800 });
        await page.goto("/web/explore");
        const row = page.getByRole("treeitem").filter({ has: page.locator("[data-system-label]", { hasText: labels.system }) });
        await expect(row).toBeVisible();
        await settleLayout(page);
        const m = await expectInsideName(row, `${width}px`);
        // A narrow outline hides the Type column; when it shows, it starts where Name ends.
        if (m.next.width > 0) expect(m.next.left, "the next column starts inside the Name column").toBeGreaterThanOrEqual(m.cell.right);
        // The whole path stays in the tooltip.
        await row.locator("[data-label]").hover();
        await expect(page.getByRole("tooltip")).toContainText(`${labels.campus} / ${labels.building} / ${labels.place}`);
        // And the system's label is whole in its own tooltip.
        await row.locator("[data-system-label]").hover();
        await expect(page.getByRole("tooltip")).toHaveText(labels.system);
      } finally {
        await clean(page, made);
      }
    });

    test(`the search result row keeps both names in the Name column at ${width}px`, async ({ page }) => {
      await signIn(page);
      const { labels, made } = await build(page, `${width}-${Date.now()}`);
      try {
        await page.setViewportSize({ width, height: 800 });
        await page.goto("/web/explore");
        const filter = page.getByPlaceholder(/filter by name/);
        await filter.fill(labels.system);
        await filter.press("Enter");
        const row = page.getByRole("list", { name: "Matches" }).getByRole("listitem").filter({ has: page.locator("[data-system-label]", { hasText: labels.system }) });
        await expect(row.first()).toBeVisible();
        await settleLayout(page);
        await expectInsideName(row.first(), `${width}px`);
        // The system's label is whole in its own tooltip.
        // Exactly one tooltip shows: the label's, not the row's hint on top of it.
        await row.first().locator("[data-system-label]").hover();
        await expect(page.getByRole("tooltip")).toHaveCount(1);
        await expect(page.getByRole("tooltip")).toHaveText(labels.system);
        // The address (its path and name) is whole in its own tooltip.
        await row.first().locator("[data-label]").hover();
        await expect(page.getByRole("tooltip")).toHaveCount(1);
        await expect(page.getByRole("tooltip")).toContainText(`${labels.campus} / ${labels.building} / ${labels.place}`);
      } finally {
        await clean(page, made);
      }
    });
  }
});
