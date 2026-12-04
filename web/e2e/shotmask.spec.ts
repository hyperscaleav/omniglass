import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test, expect, type Page } from "@playwright/test";
import { load } from "js-yaml";
import { normalizeMask, paintedBoxes, pinMasks, planMasks, planStandingMasks, shootBaseline, withCaptureRetry, type MaskEntry } from "./shotmasklib.mjs";

// The mask-geometry contract behind the docs screenshot gate (#773, #1081).
//
// docs-shots.mjs paints each `mask` sidecar entry into the baseline, and a
// selector mask is painted at the bounding box of the element it RESOLVES to. So
// a mask that names the element holding a value paints a box the size of that
// value. The console does not render every capture-relative value at one width
// (a relative age reads 9m or 11h, format.ts's fmtTime leaves the day bare and
// prints a month name and AM or PM, durationText reads 9s,
// 45s or 12m), so the same unchanged UI paints a narrower box at one hour than
// another. A moved box is changed pixels, which every recapture rewrites into the
// baseline on a PR that changed no UI.
//
// A mask over a value of varying width therefore paints a box the value cannot
// move, one of two ways: it names a container the layout pins (the table cell its
// column descriptor pins, #773), or it declares the box, `{ selector, width }`,
// painted at the value's top-left as tall as the value and as wide as declared
// (#1081), for a value whose only fixed container also holds what the shot is
// there to show. These tests drive the capture's own mask code (shotmasklib.mjs)
// against synthetic markup, so they can change the value on demand: the shots'
// own proof is a clock-shifted recapture (DOCS_SHOTS_TZ with the gate),
// which cannot reach a single-digit day on most days of the month. No server
// needed, so this spec runs wherever Playwright does.
//
// The masks are READ from the docs pages' sidecar recipes, never copied here, so the
// tests judge the masks the capture actually uses: a page that loosens a mask back
// onto its text fails this spec.
//
// The comparison is BYTE equality, the property a mask owes the gate: the gate's
// compareShot is exact too (#774), and byte equality is its fast path.

// A page's recipes: docs/src/content/shots/<page path>.yaml (e2e/shotrecipes.mjs).
const SHOTS = fileURLToPath(new URL("../../docs/src/content/shots/", import.meta.url));

type Shot = { id: string; mask?: MaskEntry[] };
const selectorOf = (m: MaskEntry) => (typeof m === "string" ? m : m.selector);

// The mask a page declares for one value: the entry whose selector is the value's
// own, alone or followed by ` >> ` and the hop to its container.
function declaredMask(page: string, shotId: string, valueSelector: string): MaskEntry {
  const data = load(readFileSync(`${SHOTS}/${page.replace(/\.mdx?$/, ".yaml")}`, "utf8")) as { screenshots?: unknown[] };
  const shot = ((data.screenshots ?? []) as Shot[]).find((s) => s.id === shotId);
  if (!shot) throw new Error(`${page} declares no screenshot "${shotId}"`);
  const mask = (shot.mask ?? []).find((m) => {
    const sel = selectorOf(m);
    return sel === valueSelector || sel.startsWith(`${valueSelector} >> `);
  });
  if (!mask) throw new Error(`${page}'s "${shotId}" declares no mask over ${valueSelector}`);
  return mask;
}

const baseStyle = `
  body { margin: 0; background: #0c1320; color: #cbd5e1; font: 14px/20px sans-serif; }
  .badge { display: inline-flex; align-items: center; justify-content: center; width: 80px; height: 20px;
           border-radius: 6px; background: #12302a; color: #4ade80; font-size: 12px; }
  .num { white-space: nowrap; font-variant-numeric: tabular-nums; }
  .pill { display: inline-flex; align-items: center; height: 20px; padding: 0 8px; border-radius: 10px;
          background: #1e293b; color: #94a3b8; font-size: 12px; }
`;

// A cut-down copy of each masked surface's markup: the nesting the selector has to
// see through and what fixes the box, the way the console fixes it. The type is
// small and the boxes generous so a value fits on any font stack; the declared
// widths' own margin over the console's widest capture text is measured in the
// pages' sidecar comments.

// The audit trail and the files directory: the value in its own <span> inside a
// cell whose column declares its width (Audit.tsx's `when` column declares
// "190px", Files.tsx's `created_at` declares 170).
const tableRow = (cellWidth: number) => (value: string) => `
<style>${baseStyle}
  table { width: 720px; table-layout: fixed; border-collapse: collapse; font-size: 11px; }
  th, td { padding: 8px 12px; text-align: left; overflow: hidden; }
</style>
<table>
  <colgroup><col style="width: ${cellWidth}px" /><col /><col style="width: 150px" /></colgroup>
  <thead><tr><th>When</th><th>Who</th><th>Action</th></tr></thead>
  <tbody><tr><td><span class="num">${value}</span></td><td>dev</td><td>create</td></tr></tbody>
</table>`;

// The location header's row (LocationDetail.tsx, EntityBlade.tsx): the verdict,
// the since span, then the tag pill, which follows the since span on its line and
// so sits where the span's text ends.
const bladeRow = (value: string) => `
<style>${baseStyle}</style>
<aside style="width: 448px; padding: 20px; box-sizing: border-box">
  <div style="display: flex; flex-direction: column; gap: 16px">
    <div style="display: flex; flex-wrap: wrap; align-items: center; gap: 8px">
      <span class="badge">healthy</span>
      <span data-testid="since-line" class="num" style="font-size: 12px; line-height: 16px">${value}</span>
      <span class="pill">env=prod</span>
    </div>
    <div>2 buildings</div>
  </div>
</aside>`;

// SystemSummary.tsx's card: the name, the verdict and the since span in one
// wrapping row, in a card the grid track keeps narrow enough that the since span
// always takes the row's second line.
const summaryCard = (value: string) => `
<style>${baseStyle}</style>
<button type="button" style="display: flex; flex-direction: column; gap: 8px; width: 316px; padding: 16px;
        box-sizing: border-box; border: 1px solid #1f2937; background: #0f172a; color: inherit; text-align: left; font: inherit">
  <span style="display: flex; flex-wrap: wrap; align-items: center; column-gap: 12px; row-gap: 4px">
    <span class="name" style="font-weight: 600">Media Lab Classroom</span>
    <span class="badge">healthy</span>
    <span data-testid="summary-since" class="num">${value}</span>
  </span>
  <span>Classroom · 3 components</span>
</button>`;

// Each masked value, the page and shot that declare its mask, and a pair of values
// a clock moves between: one character apart for the timestamps; for the
// since-lines, a single-digit day, PM and a short age against a two-digit day, AM
// and a longer age.
const cases: {
  name: string;
  page: string;
  shot: string;
  value: string;
  markup: (value: string) => string;
  narrow: string;
  wide: string;
  pinned?: number; // the box width the layout or the sidecar fixes
  keeps?: string[]; // what the shot exists to show, which the mask must leave live
}[] = [
  {
    name: "audit's When column (a relative age that counts up)",
    page: "admin-guide/access/audit.md",
    shot: "audit",
    value: "text=/\\d+[smhd] ago/",
    markup: tableRow(190),
    narrow: "9m ago",
    wide: "11h ago",
    pinned: 190,
  },
  {
    name: "files' Added column (a relative age that counts up)",
    page: "admin-guide/values/files.md",
    shot: "files",
    value: "text=/\\d+[smhd] ago/",
    markup: tableRow(170),
    narrow: "9m ago",
    wide: "11h ago",
    pinned: 170,
  },
  {
    name: "the entity blade's since-line",
    page: "user-guide/fleet-setup/entities.md",
    shot: "entity-blade",
    value: "[data-testid=since-line]",
    markup: bladeRow,
    narrow: "since Oct 4, 06:59 PM · 9s",
    wide: "since Oct 24, 01:57 AM · 17s",
    keeps: [".badge", ".pill"],
  },
  // The other three shots mask the same since-line the same way, on the location
  // header every one of them renders.
  ...(
    [
      ["the entity edit face's since-line", "user-guide/fleet-setup/entities.md", "entity-edit-face"],
      ["the location view's since-line", "user-guide/basics/fleet.md", "fleet-location"],
      ["the location view's since-line beside its system cards", "user-guide/basics/fleet.md", "fleet-location-systems"],
    ] as const
  ).map(([name, page, shot]) => ({
    name,
    page,
    shot,
    value: "[data-testid=since-line]",
    markup: bladeRow,
    narrow: "since Oct 4, 06:59 PM · 9s",
    wide: "since Oct 24, 01:57 AM · 17s",
    keeps: [".badge", ".pill"],
  })),
  {
    name: "a system summary card's since-line",
    page: "user-guide/basics/fleet.md",
    shot: "fleet-location-systems",
    value: "[data-testid=summary-since]",
    markup: summaryCard,
    narrow: "since Oct 4, 06:59 PM · 9s",
    wide: "since Oct 24, 01:57 AM · 17s",
    keeps: [".badge", ".name"],
  },
];

const valueBox = async (page: Page, selector: string) => {
  const box = await page.locator(selector).boundingBox();
  if (!box) throw new Error(`${selector} resolved to nothing`);
  return box;
};

test.describe("docs screenshot masks", () => {
  for (const c of cases) {
    const mask = declaredMask(c.page, c.shot, c.value);

    test(`the declared mask paints a box the value cannot move: ${c.name}`, async ({ page }) => {
      await page.setContent(c.markup(c.narrow));
      const narrowValue = await valueBox(page, c.value);
      const [narrowBox] = paintedBoxes(await planMasks(page, [mask]));
      await page.setContent(c.markup(c.wide));
      const wideValue = await valueBox(page, c.value);
      const [wideBox] = paintedBoxes(await planMasks(page, [mask]));

      // The two values really do render at different widths (otherwise the case
      // proves nothing), and the box the mask paints is the same for both.
      expect(wideValue.width).toBeGreaterThan(narrowValue.width);
      expect(wideBox).toEqual(narrowBox);
      const pinned = c.pinned ?? (typeof mask === "string" ? undefined : mask.width);
      if (pinned) expect(Math.round(wideBox.width)).toBe(pinned);
      // The value ends inside the box with room to spare, so the box covers it
      // whatever it reads.
      expect(wideValue.x + wideValue.width).toBeLessThan(wideBox.x + wideBox.width);
    });

    // The verdict beside a since-line (and a card's name) is what the shot is
    // there to show and renders the same every capture, so the gate must keep
    // seeing it: masking the whole row would hide the one place a baseline still
    // gates the verdict badge.
    if (c.keeps) {
      test(`the declared mask leaves what the shot shows live: ${c.name}`, async ({ page }) => {
        await page.setContent(c.markup(c.wide));
        // The baseline shoots a pinned mask's value at its declared width, so the
        // box is judged where the baseline lays the page out.
        await pinMasks(await planMasks(page, [mask]));
        const boxes = paintedBoxes(await planMasks(page, [mask]));
        for (const keep of c.keeps!) {
          const k = await valueBox(page, keep);
          for (const b of boxes) {
            const overlaps = k.x < b.x + b.width && b.x < k.x + k.width && k.y < b.y + b.height && b.y < k.y + k.height;
            expect(overlaps, `${keep} lies under the mask ${JSON.stringify(mask)}`).toBe(false);
          }
        }
      });
    }

    const shoot = (entry: MaskEntry) => async (page: Page, value: string) => {
      await page.setContent(c.markup(value));
      return shootBaseline(page, await planMasks(page, [entry]));
    };

    test(`a baseline under the declared mask survives the clock: ${c.name}`, async ({ page }) => {
      const narrow = await shoot(mask)(page, c.narrow);
      const wide = await shoot(mask)(page, c.wide);
      expect(narrow.equals(wide)).toBe(true);
    });

    test(`a mask on the value itself does not, which is the defect: ${c.name}`, async ({ page }) => {
      const narrow = await shoot(c.value)(page, c.narrow);
      const wide = await shoot(c.value)(page, c.wide);
      expect(narrow.equals(wide)).toBe(false);
    });
  }

  // A declared box is a promise about the widest the value renders. One the value
  // outgrows would paint over part of it and leave the rest live, so the capture
  // refuses it by name instead of writing a baseline that moves.
  test("a value wider than its declared box fails the capture by name", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    const value = await valueBox(page, "[data-testid=since-line]");
    const tight = { selector: "[data-testid=since-line]", width: Math.floor(value.width) - 1 };
    await expect(planMasks(page, [tight])).rejects.toThrow(
      `[data-testid=since-line] renders ${Math.ceil(value.width)}px wide, wider than its declared ${tight.width}px box`,
    );
  });

  // What follows a value on its line sits where the value's text ends (#2827), so
  // a box that only covers the value leaves it half under the box and half live,
  // and the baseline moves with the text. A pin sets the value to its declared
  // width for the shot: what follows is laid out from the same x on every capture
  // and is never under the box, and the page is put back afterwards.
  test("a pinned since-line holds what follows it still, and the page is put back", async ({ page }) => {
    const entry = { selector: "[data-testid=since-line]", width: 240, pin: true as const };
    const pill = async () => (await valueBox(page, ".pill")).x;
    const shoot = async (value: string) => {
      await page.setContent(bladeRow(value));
      const natural = await pill();
      const shot = await shootBaseline(page, await planMasks(page, [entry]));
      expect(await pill(), "the pill is back where the page laid it out").toBe(natural);
      expect(await page.locator("[data-testid=since-line]").getAttribute("style")).toBe("font-size: 12px; line-height: 16px");
      return { shot, natural };
    };
    const narrow = await shoot("since Oct 4, 06:59 PM · 9s");
    const wide = await shoot("since Oct 24, 01:57 AM · 3h 5m");
    expect(wide.natural).toBeGreaterThan(narrow.natural);
    expect(narrow.shot.equals(wide.shot)).toBe(true);
    const unpinned = { selector: entry.selector, width: 240 };
    await page.setContent(bladeRow("since Oct 4, 06:59 PM · 9s"));
    const a = await shootBaseline(page, await planMasks(page, [unpinned]));
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 3h 5m"));
    const b = await shootBaseline(page, await planMasks(page, [unpinned]));
    expect(a.equals(b), "without the pin the pill moves with the text").toBe(false);
  });

  test("a pinned value wider than its box still fails the capture by name", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 3h 5m"));
    const value = await valueBox(page, "[data-testid=since-line]");
    const tight = Math.floor(value.width) - 1;
    const planned = await planMasks(page, [{ selector: "[data-testid=since-line]", width: 400, pin: true }]);
    await expect(shootBaseline(page, planned.map((m) => ({ ...m, width: tight })))).rejects.toThrow(
      `wider than its declared ${tight}px box`,
    );
    expect(await page.locator("[data-testid=since-line]").getAttribute("style")).toBe("font-size: 12px; line-height: 16px");
  });

  // The clean shot is taken between planning and the baseline, and a page can
  // reflow in between (a late query, a poll). A selector mask re-resolves at the
  // baseline; a declared box must too, or it lands where the value was and leaves
  // the value's tail live.
  test("a declared box is measured when the baseline is shot, not when it was planned", async ({ page }) => {
    const entry = { selector: "[data-testid=since-line]", width: 184 };
    const moveValue = () => page.evaluate(() => ((document.querySelector(".badge") as HTMLElement).style.width = "120px"));

    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    const stale = await planMasks(page, [entry]);
    await moveValue();
    const late = await shootBaseline(page, stale);

    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    await moveValue();
    const fresh = await shootBaseline(page, await planMasks(page, [entry]));
    expect(late.equals(fresh)).toBe(true);
  });

  // Chromium can drop one capture under runner load (#1177). The capture is retried
  // once on exactly that protocol error, logging the call and the page state; a
  // second drop, or any other error, is not retried.
  const dropped = () => new Error("page.screenshot: Protocol error (Page.captureScreenshot): Unable to capture screenshot");

  test("a dropped capture is retried once and logs the page state", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    const lines: string[] = [];
    let calls = 0;
    const shot = await withCaptureRetry(
      page,
      async () => {
        if (++calls === 1) throw dropped();
        return page.screenshot();
      },
      { log: (l) => lines.push(l) },
    );
    expect(calls).toBe(2);
    expect(shot.length).toBeGreaterThan(0);
    expect(lines).toHaveLength(1);
    expect(lines[0]).toContain("Page.captureScreenshot");
    expect(lines[0]).toContain('"readyState":"complete"');
  });

  test("a capture that drops twice fails after one retry", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    let calls = 0;
    await expect(
      withCaptureRetry(
        page,
        async () => {
          calls++;
          throw dropped();
        },
        { log: () => {} },
      ),
    ).rejects.toThrow("Unable to capture screenshot");
    expect(calls).toBe(2);
  });

  for (const other of [
    "locator.screenshot: Timeout 30000ms exceeded",
    "page.screenshot: Protocol error (Page.captureScreenshot): Cannot take screenshot with 0 width.",
  ]) {
    test(`an error that is not a dropped capture is not retried: ${other}`, async ({ page }) => {
      await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
      let calls = 0;
      await expect(
        withCaptureRetry(
          page,
          async () => {
            calls++;
            throw new Error(other);
          },
          { log: () => {} },
        ),
      ).rejects.toThrow(other);
      expect(calls).toBe(1);
    });
  }

  // The seam both docs-shots renders go through: shootBaseline itself survives the
  // browser dropping its one capture, the failure the CI run hit, and still paints
  // the masks (the retried raster is the one a clean run writes).
  test("a baseline whose capture the browser drops once is shot on the retry", async ({ page }) => {
    const entry = { selector: "[data-testid=since-line]", width: 184 };
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    const clean = await shootBaseline(page, await planMasks(page, [entry]));

    const capture = page.screenshot.bind(page);
    let calls = 0;
    page.screenshot = async (opts) => {
      if (++calls === 1) throw dropped();
      return capture(opts);
    };
    const lines: string[] = [];
    const retried = await shootBaseline(page, await planMasks(page, [entry]), { log: (l) => lines.push(l) });
    expect(calls).toBe(2);
    expect(lines).toHaveLength(1);
    expect(retried.equals(clean)).toBe(true);
  });

  test("a value that outgrows its declared box after planning still fails by name", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    const value = await valueBox(page, "[data-testid=since-line]");
    const entry = { selector: "[data-testid=since-line]", width: Math.ceil(value.width) + 2 };
    const plan = await planMasks(page, [entry]);
    await page.evaluate(() => (document.querySelector("[data-testid=since-line]")!.textContent = "since Oct 24, 01:57 AM · 23h 59m"));
    await expect(shootBaseline(page, plan)).rejects.toThrow(`wider than its declared ${entry.width}px box`);
  });

  // CatalogShell.tsx's subrail: each catalog's entry is a label and, right-aligned
  // at the end of the row, the live count of the catalog's rows. The rail's width
  // is fixed, so the count's RIGHT edge holds still and its left edge moves with
  // its digits, which is what a declared box anchored at the top-left cannot
  // hold (#1482). A release that seeds one more driver or type moves a digit on
  // every page under the Catalog shell, and so did every shot of one.
  const railRow = (label: string, count: string) => `
<style>${baseStyle}
  nav { width: 210px; }
  a { display: flex; align-items: center; gap: 8px; padding: 6px 12px; color: inherit; text-decoration: none; }
  .count { margin-left: auto; font-size: 12px; font-variant-numeric: tabular-nums; }
</style>
<nav>
  <a><span style="flex: 1">Overview</span></a>
  <a><span style="flex: 1">${label}</span><span data-testid="catalog-entry-count" class="count">${count}</span></a>
</nav>`;

  test("the rail's counts are masked on every shot that renders them, without a sidecar entry", async ({ page }) => {
    await page.setContent(railRow("Drivers", "9"));
    const narrow = await valueBox(page, "[data-testid=catalog-entry-count]");
    const [narrowBox] = paintedBoxes(await planStandingMasks(page));
    await page.setContent(railRow("Drivers", "10"));
    const wide = await valueBox(page, "[data-testid=catalog-entry-count]");
    const [wideBox] = paintedBoxes(await planStandingMasks(page));

    expect(wide.width).toBeGreaterThan(narrow.width);
    expect(wide.x).toBeLessThan(narrow.x); // right-aligned: the left edge moves
    expect(wideBox).toEqual(narrowBox);
    // The box ends where the count does.
    expect(Math.round(wideBox.x + wideBox.width)).toBe(Math.round(wide.x + wide.width));
  });

  test("a baseline under the standing masks survives a count gaining a digit", async ({ page }) => {
    const shoot = async (count: string) => {
      await page.setContent(railRow("Drivers", count));
      return shootBaseline(page, await planStandingMasks(page));
    };
    expect((await shoot("9")).equals(await shoot("10"))).toBe(true);
  });

  test("the standing masks leave the label live, so a renamed entry still fails the gate", async ({ page }) => {
    const shoot = async (label: string) => {
      await page.setContent(railRow(label, "10"));
      return shootBaseline(page, await planStandingMasks(page));
    };
    expect((await shoot("Drivers")).equals(await shoot("Driver kinds"))).toBe(false);
  });

  test("a page without the rail has no standing masks, and does not fail for it", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    expect(await planStandingMasks(page)).toEqual([]);
  });

  // TopBar.tsx's inbox bell: a 32px link with the unread count as a badge pinned
  // past its top-right corner (InboxIndicator.tsx). The lab raises a notification
  // partway through a capture, so whether a shot shows the badge depends on when
  // it was taken, and platform-health-hop flipped between runs on main (#2196).
  const topBar = (unread: string) => `
<style>${baseStyle}
  header { display: flex; align-items: center; gap: 12px; height: 56px; padding: 0 24px; }
  .bell { position: relative; display: inline-flex; width: 32px; height: 32px; align-items: center; justify-content: center; }
  .unread { position: absolute; right: -6px; top: -4px; height: 16px; min-width: 16px; padding: 0 4px;
    border-radius: 4px; background: #14b8a6; color: #04130f; font-size: 10px; line-height: 16px; text-align: center; }
</style>
<header>
  <span style="flex: 1">Platform</span>
  <button style="width: 32px; height: 32px">B</button>
  <a class="bell" data-testid="inbox-indicator">&#9881;${unread ? `<span class="unread" data-testid="inbox-unread">${unread}</span>` : ""}</a>
</header>`;

  test("a baseline under the standing masks is the same with or without an unread badge", async ({ page }) => {
    const shoot = async (unread: string) => {
      await page.setContent(topBar(unread));
      return shootBaseline(page, await planStandingMasks(page));
    };
    const none = await shoot("");
    expect(none.equals(await shoot("1"))).toBe(true);
    expect(none.equals(await shoot("99+"))).toBe(true);
  });

  test("the bell's padded box covers its badge and stops short of the button beside it", async ({ page }) => {
    await page.setContent(topBar("99+"));
    const badge = await valueBox(page, "[data-testid=inbox-unread]");
    const button = await valueBox(page, "button");
    const [box] = paintedBoxes(await planMasks(page, [{ selector: "[data-testid=inbox-indicator]", pad: 8 }]));
    expect(box.x).toBeLessThanOrEqual(badge.x);
    expect(box.y).toBeLessThanOrEqual(badge.y);
    expect(box.x + box.width).toBeGreaterThanOrEqual(badge.x + badge.width);
    expect(box.y + box.height).toBeGreaterThanOrEqual(badge.y + badge.height);
    expect(box.x).toBeGreaterThan(button.x + button.width);
  });

  test("a right-anchored declared box ends where its value does", async ({ page }) => {
    await page.setContent(railRow("Drivers", "10"));
    const entry = { selector: "[data-testid=catalog-entry-count]", width: 40, align: "right" as const };
    const value = await valueBox(page, entry.selector);
    const [box] = paintedBoxes(await planMasks(page, [entry]));
    expect(box.width).toBe(40);
    expect(Math.round(box.x + box.width)).toBe(Math.round(value.x + value.width));
    const tight = { ...entry, width: Math.floor(value.width) - 1 };
    await expect(planMasks(page, [tight])).rejects.toThrow("wider than its declared");
  });

  test("a mask that matches nothing fails the capture by name", async ({ page }) => {
    await page.setContent(bladeRow("since Oct 24, 01:57 AM · 17s"));
    await expect(planMasks(page, ["[data-testid=nowhere]"])).rejects.toThrow(
      "mask matched no element: [data-testid=nowhere]",
    );
  });

  test("a mask entry is a selector or a selector with a whole-pixel width, nothing else", () => {
    expect(normalizeMask("[data-testid=x]")).toEqual({ selector: "[data-testid=x]" });
    expect(normalizeMask({ selector: "[data-testid=x]", width: 180 })).toEqual({ selector: "[data-testid=x]", width: 180 });
    expect(normalizeMask({ selector: "[data-testid=x]", width: 40, align: "right" })).toEqual({
      selector: "[data-testid=x]",
      width: 40,
      align: "right",
    });
    expect(normalizeMask({ selector: "[data-testid=x]", width: 240, pin: true })).toEqual({ selector: "[data-testid=x]", width: 240, pin: true });
    expect(normalizeMask({ selector: "[data-testid=x]", pad: 8 })).toEqual({ selector: "[data-testid=x]", pad: 8 });
    for (const bad of [42, null, {}, { width: 10 }, { selector: "x" }, { selector: "x", width: 0 }, { selector: "x", width: 1.5 }, { selector: "x", width: 10, widht: 12 }, { selector: "x", width: 10, align: "middle" }, { selector: "x", align: "right" }, { selector: "x", pad: 0 }, { selector: "x", pad: 2.5 }, { selector: "x", pad: 8, width: 40 }, { selector: "x", pin: true }, { selector: "x", width: 10, pin: false }, { selector: "x", width: 10, pin: true, align: "right" }, { selector: "x", pad: 8, pin: true }]) {
      expect(() => normalizeMask(bad as never)).toThrow("invalid mask entry");
    }
  });
});
