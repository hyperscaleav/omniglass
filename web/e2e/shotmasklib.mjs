// The docs capture's masks, extracted from docs-shots.mjs so the code that paints
// a baseline is the code web/e2e/shotmask.spec.ts tests (#773, #1081).
//
// A mask entry in a page's `screenshots` frontmatter is one of two things:
//
//   "<selector>"                  painted at the bounding box of every element the
//                                 selector resolves to.
//   { selector: "<s>", width: N } a DECLARED box: painted at each resolved
//                                 element's top-left, as tall as the element and N
//                                 CSS pixels wide, whatever the element's own width.
//   { selector: "<s>", width: N, align: "right" }
//                                 the same box anchored at each element's RIGHT edge
//                                 instead, for a right-aligned value (#1482).
//   { selector: "<s>", width: N, pin: true }
//                                 the same declared box, and the BASELINE also pins
//                                 each resolved element to N pixels wide while it is
//                                 shot, for a value that other content follows on its
//                                 line (#2827). The box then covers the whole span the
//                                 value takes up, so what follows it holds still
//                                 instead of sitting half under the box and half live.
//   { selector: "<s>", pad: N }   a PADDED box: each resolved element's bounding box
//                                 grown by N CSS pixels on every side, for an element
//                                 whose varying part overflows it, such as a badge
//                                 pinned to its corner (#2196).
//
// What a selector mask resolves to is the whole contract, because a mask is
// painted at the size of what it resolves to. A selector on a value's own span
// paints a box the size of the value, and a capture-relative value (a timestamp,
// an age) changes width with the clock, so the box moves and every recapture
// rewrites the baseline. A selector mask over such a value names a container the
// layout pins (a table cell, `>> xpath=ancestor::td[1]`). Where the only pinned
// container also holds what the shot is there to show (a since-line beside the
// verdict it qualifies), the box is declared instead: the value's left edge is
// deterministic, its width is not, so the frontmatter fixes the width. That holds
// only for a value whose LEFT edge stays put as its width changes (it starts its
// own run of the line and ends it): a right-aligned or centered value moves its
// left edge with its text, and a top-left declared box over it moves too. A
// right-aligned value holds its RIGHT edge instead, so it declares `align: right`
// and the box is anchored there. A value wider
// than its declared box would leave its tail live, so the capture refuses it by
// name rather than writing a baseline that moves.
//
// A declared box alone holds still only for a value that ENDS its line. Content
// after the value (the tag pill that follows a header's since-line) sits where
// the text ends, so a different width moves it a pixel or more, and a box wider
// than the text covers part of it and leaves the rest live: a baseline that moves
// with the clock (#2827). `pin: true` fixes that in the capture and not in the
// console: the baseline render sets each resolved element to the declared width
// for the length of the shot, so everything after it is laid out from the same x
// whatever the text reads, and the element's own box is the box that is painted.
// The check above runs on the element's natural width, before it is pinned, so a
// value wider than its box still fails the capture by name.

// A DELIBERATE redaction panel over the baseline, the console's own neutral
// surface (--color-neutral in web/src/app.css), so a diff artifact viewed by a
// human still reads as a block placed over a value.
export const MASK_COLOR = '#1a2336';

// Masks every shot gets wherever the element renders, with no frontmatter entry.
// They cover console chrome that shows a count of the catalog's rows: a value
// that belongs to the seed, not to the page being photographed, so a release that
// adds a driver or a type moves it on every page that wears the chrome, and
// without this a PR that touched no UI failed the gate on each of them (#1482).
// Declared per page, the same entry would be copied onto every shot under the
// Catalog shell, and the next shot added there would forget it.
//
// The rail's counts are right-aligned at the end of a row of fixed width, so the
// box is anchored at the right edge. 40px holds five digits of the rail's
// 12px mono face (the widest, "10000", is 36px) and leaves the label live.
//
// The top bar's inbox bell carries the unread count, which belongs to the run,
// not the page: the lab raises a notification partway through a capture, so a
// shot taken before it lands has no badge and one taken after has a "1", and a
// shot near that moment flips between runs (platform-health-hop did, red on
// main, #2196). The badge is pinned outside the bell's own 32px box (-right-1.5,
// -top-1, InboxIndicator.tsx), so a selector mask on the bell would leave its
// edge live, and a mask on the badge would paint nothing when there is none.
// The bell's box grown by 8px covers the badge at any count (it is 16px tall,
// at most 6px past the right edge and 4px above), and stays clear of the
// omnibot button 12px to its left.
export const STANDING_MASKS = [
  { selector: '[data-testid="catalog-entry-count"]', width: 40, align: 'right' },
  { selector: '[data-testid="inbox-indicator"]', pad: 8 },
];

const DECLARED_BOX = 'data-og-mask-box';
const PINNED = 'data-og-mask-pinned';

/** @param {unknown} entry */
export function normalizeMask(entry) {
  if (typeof entry === 'string' && entry.length > 0) return { selector: entry };
  if (entry && typeof entry === 'object' && !Array.isArray(entry)) {
    const keys = Object.keys(entry).sort().join(',');
    const { selector, width, align, pin } = /** @type {{ selector?: unknown, width?: unknown, align?: unknown, pin?: unknown }} */ (entry);
    const declared = typeof selector === 'string' && selector.length > 0 && Number.isInteger(width) && width > 0;
    if (declared && keys === 'selector,width') return { selector, width };
    if (declared && keys === 'pin,selector,width' && pin === true) return { selector, width, pin };
    if (declared && keys === 'align,selector,width' && align === 'right') return { selector, width, align };
    const { pad } = /** @type {{ pad?: unknown }} */ (entry);
    if (keys === 'pad,selector' && typeof selector === 'string' && selector.length > 0 && Number.isInteger(pad) && pad > 0) {
      return { selector, pad };
    }
  }
  throw new Error(
    `invalid mask entry ${JSON.stringify(entry)}: a selector string, { selector, width } with a whole-pixel width` +
      ` (and optionally align: right, or pin: true), or { selector, pad } with a whole-pixel pad`,
  );
}

// The viewport rect of every element a mask's selector matches, measured now.
// Throws, naming the selector, when it matches nothing (the mask would hide
// nothing, and the region it was written for would render live and fail the gate
// somewhere else) or when a value renders wider than its declared box.
async function measure(mask, locator) {
  const rects = await locator.evaluateAll((els) =>
    els.map((el) => {
      const r = el.getBoundingClientRect();
      return { tag: el.tagName.toLowerCase(), x: r.left, y: r.top, width: r.width, height: r.height };
    }),
  );
  if (rects.length === 0) throw new Error(`mask matched no element: ${mask.selector}`);
  if (mask.width !== undefined) {
    const widest = Math.max(...rects.map((r) => r.width));
    if (widest > mask.width) {
      throw new Error(`${mask.selector} renders ${Math.ceil(widest)}px wide, wider than its declared ${mask.width}px box`);
    }
  }
  return rects;
}

// Resolve every entry against the settled page: the locator a selector mask
// paints through, and the rects of the elements it matches (for the log, and for
// a test to inspect; the baseline measures again when it is shot).
export async function planMasks(page, entries) {
  const plan = [];
  for (const entry of entries) {
    const mask = normalizeMask(entry);
    const locator = page.locator(mask.selector);
    plan.push({ ...mask, locator, rects: await measure(mask, locator) });
  }
  return plan;
}

// The standing masks the settled page renders: only those whose element is on it,
// since a page without the chrome has nothing to mask (unlike a frontmatter entry,
// whose selector matching nothing is a mistake).
export async function planStandingMasks(page) {
  const present = [];
  for (const entry of STANDING_MASKS) {
    if ((await page.locator(entry.selector).count()) > 0) present.push(entry);
  }
  return planMasks(page, present);
}

// A mask the baseline paints as its own box (declared or padded), rather than
// through Playwright's mask at the element's bounding box.
const paintsBox = (m) => m.width !== undefined || m.pad !== undefined;

// The boxes a baseline paints, in viewport CSS pixels: a selector mask's element
// rects, a declared box anchored at each element it matches (at its left edge,
// or its right when the mask is `align: right`), or each element's rect grown by
// a padded mask's pad on every side.
export function paintedBoxes(plan) {
  return plan.flatMap((m) =>
    m.rects.map((r) => {
      if (m.pad !== undefined) {
        return { x: r.x - m.pad, y: r.y - m.pad, width: r.width + 2 * m.pad, height: r.height + 2 * m.pad };
      }
      return m.width === undefined
        ? { x: r.x, y: r.y, width: r.width, height: r.height }
        : { x: m.align === 'right' ? r.x + r.width - m.width : r.x, y: r.y, width: m.width, height: r.height };
    }),
  );
}

// One log line per entry, so a mask that lands on the wrong element is visible in
// the capture output rather than only in the raster. A selector mask prints what
// it resolved to; a box that is as wide as its text is the tell of a mask that
// will move with it.
export function describeMask(m) {
  const shapes = m.rects.map((r) =>
    m.pad !== undefined
      ? `${r.tag} ${Math.round(r.width)}x${Math.round(r.height)} padded ${m.pad}`
      : m.width === undefined
        ? `${r.tag} ${Math.round(r.width)}x${Math.round(r.height)}`
        : `box ${m.width}x${Math.round(r.height)}${m.pin ? ' pinned' : ''} over ${r.tag} ${Math.round(r.width)}`,
  );
  const distinct = [...new Set(shapes)];
  return (
    `  mask ${String(m.rects.length).padStart(2)}x ${distinct.slice(0, 3).join(' | ')}` +
    `${distinct.length > 3 ? ` | +${distinct.length - 3} more` : ''}  <- ${m.selector}`
  );
}

// Chromium can drop one capture under runner load ("Protocol error
// (Page.captureScreenshot): Unable to capture screenshot", #1177, seen once in CI
// with a green re-run). The cause is in the browser, not the page: Chromium
// returns that error only when its copy of the compositor surface comes back
// empty, after it has already forced the renderer to redraw and retried the copy
// five times back to back (RenderWidgetHostImpl::OnSnapshotFromSurfaceReceived).
// Playwright always passes a clip, which resizes the view for the shot and so
// asks for a new surface; a starved, GPU-less compositor that has not produced it
// by the last copy attempt drops the capture. The forced redraw already waits for
// the page to commit a frame, so waiting on the page (load state, a
// requestAnimationFrame) cannot reach this, and a loaded or CPU-throttled host
// did not induce it from page state either. So the capture is retried ONCE, on
// exactly that protocol error, which reruns the whole redraw-and-copy, and each
// retry logs the failing call and the page's state so a recurrence is visible.
// Any other error, and a second failure, propagate. This is deliberately not
// Playwright's `retries`, which would also mask a real assertion flake.
export const CAPTURE_DROPPED = /Protocol error \(Page\.captureScreenshot\): Unable to capture screenshot/;

export async function withCaptureRetry(page, capture, { log = console.warn } = {}) {
  try {
    return await capture();
  } catch (e) {
    if (!CAPTURE_DROPPED.test(String(e?.message ?? e))) throw e;
    const state = await pageState(page);
    log(`shotmask: capture dropped, retrying once: ${String(e.message).split('\n')[0]} | page ${JSON.stringify(state)}`);
    return await capture();
  }
}

// What the page looked like when a capture failed: enough to tell a page
// mid-navigation from one that never committed a frame. Never throws, since it
// runs on the failure path.
async function pageState(page) {
  try {
    return await page.evaluate(() => ({
      url: location.href,
      readyState: document.readyState,
      visibility: document.visibilityState,
      viewport: `${innerWidth}x${innerHeight}`,
      scroll: `${document.documentElement.scrollWidth}x${document.documentElement.scrollHeight}`,
    }));
  } catch (err) {
    return { unreadable: String(err?.message ?? err).split('\n')[0] };
  }
}

// The masked BASELINE render of the settled page: each declared box is measured
// again and laid over its value as a fixed element (no layout moves), every mask
// is painted through Playwright's own mask in MASK_COLOR, and the declared boxes
// are removed again so a later render of the same page (or a test reusing it)
// sees the page untouched. Measuring again matters because the clean shot is
// taken between planning and this render, and a page can reflow in between: a
// selector mask re-resolves through its locator at the screenshot, and a declared
// box planted where the value used to be would leave the value's tail live.
export async function shootBaseline(page, plan, { path, log } = {}) {
  const declared = plan.filter(paintsBox);
  // A value wider than its box fails here, on its natural width, before a pin
  // would hide it.
  for (const m of declared) await measure(m, m.locator);
  const boxes = [];
  try {
    await pinMasks(declared);
    for (const m of declared) boxes.push({ ...m, rects: await measure(m, m.locator) });
    await page.evaluate(
      ({ attr, color, boxes }) => {
        for (const b of boxes) {
          const el = document.createElement('div');
          el.setAttribute(attr, '');
          Object.assign(el.style, {
            position: 'fixed',
            left: `${b.x}px`,
            top: `${b.y}px`,
            width: `${b.width}px`,
            height: `${b.height}px`,
            background: color,
            pointerEvents: 'none',
            zIndex: '2147483647',
          });
          document.body.appendChild(el);
        }
      },
      { attr: DECLARED_BOX, color: MASK_COLOR, boxes: paintedBoxes(boxes) },
    );
    const mask = plan.filter((m) => !paintsBox(m)).map((m) => m.locator);
    if (boxes.length > 0) mask.push(page.locator(`[${DECLARED_BOX}]`));
    return await withCaptureRetry(
      page,
      () => page.screenshot({ path, animations: 'disabled', caret: 'hide', mask, maskColor: MASK_COLOR }),
      log ? { log } : {},
    );
  } finally {
    await page.evaluate((box) => document.querySelectorAll(`[${box}]`).forEach((el) => el.remove()), DECLARED_BOX);
    await unpinMasks(page);
  }
}

// Pin the element every `pin: true` mask in plan resolves to at its declared width,
// for the baseline render, remembering each element's own inline style so
// unpinMasks puts the page back as it was.
export async function pinMasks(plan) {
  for (const m of plan.filter((p) => p.pin)) await pinWidth(m.locator, m.width);
}

export async function unpinMasks(page) {
  await page.evaluate((pinned) => {
    document.querySelectorAll(`[${pinned}]`).forEach((el) => {
      const prior = el.getAttribute(pinned);
      if (prior) el.setAttribute('style', prior);
      else el.removeAttribute('style');
      el.removeAttribute(pinned);
    });
  }, PINNED);
}

async function pinWidth(locator, width) {
  await locator.evaluateAll(
    (els, { attr, width }) => {
      for (const el of els) {
        if (!el.hasAttribute(attr)) el.setAttribute(attr, el.getAttribute('style') ?? '');
        Object.assign(el.style, {
          display: 'inline-block',
          boxSizing: 'border-box',
          width: `${width}px`,
          minWidth: `${width}px`,
          maxWidth: `${width}px`,
          flexShrink: '0',
          whiteSpace: 'nowrap',
        });
      }
    },
    { attr: PINNED, width },
  );
}
