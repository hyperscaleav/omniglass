import { afterEach, beforeAll } from "vitest";
import { resetConfirm } from "./lib/confirm_store";
import { resetAnswers } from "./lib/confirm.testkit";
import { sweepTimeouts, trackTimeouts } from "./test-timers";
import { tableProblems, type CellProblem } from "./testing/cellwords";

// A failed read shows its error at once in a test; the app tries it again first.
// Imported once the test file has loaded, not here: a setup import is
// loaded before the test file's vi.mock calls, so lib/read would keep the
// real router while the test mocks it.
beforeAll(async () => {
  (await import("./lib/read")).readDefaults.retry = false;
});

trackTimeouts();

// Every test leaves the URL where it found it. A list's open drawer is a search
// param (`?open=`, #2429), so a test that opens a row would otherwise hand the
// next test in its file a page that mounts with that drawer already open.
//
// The one destructive confirm (#2463) self-mounts a host on document.body the
// first time a test asks; drop it, any open request, and any scripted
// answers between tests, so one test's dialog never answers the next one's.
afterEach(() => {
  if (typeof window !== "undefined") window.history.pushState({}, "", "/");
  resetAnswers();
  resetConfirm();
  // Registered first, so it runs after the render helper's own cleanup (hooks
  // run in reverse): the timers an unmount sets are swept too (#2637).
  sweepTimeouts();
  // Last, because it throws: the next test starts clean either way.
  failOnWordyTables();
});

// jsdom has no scrollIntoView; Kobalte 2's menus call it on open.
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {};

// Words on screen (design-system.md): a table cell is a value, not a sentence,
// and nothing repeats down a column. Every table any component test draws is
// checked as it changes, and the test fails if one broke the rule. A column of
// text a person or a device wrote says so with `freeText` (FlatColumn).
const wordy: CellProblem[] = [];
if (typeof document !== "undefined" && typeof MutationObserver !== "undefined") {
  const tables = new Set<Element>();
  let queued = false;
  new MutationObserver((records) => {
    for (const r of records) {
      const el = r.target.nodeType === 1 ? (r.target as Element) : r.target.parentElement;
      const t = el?.closest("table");
      if (t) tables.add(t);
      r.addedNodes.forEach((n) => {
        if (n.nodeType === 1) (n as Element).querySelectorAll("table").forEach((x) => tables.add(x));
      });
    }
    if (queued) return;
    queued = true;
    queueMicrotask(() => {
      queued = false;
      for (const t of tables) for (const p of tableProblems(t)) if (!wordy.some((w) => w.text === p.text && w.column === p.column)) wordy.push(p);
      tables.clear();
    });
  }).observe(document, { childList: true, subtree: true, characterData: true });
}

function failOnWordyTables() {
  if (wordy.length === 0) return;
  const lines = wordy.map((p) => `  ${p.why === "repeats" ? "repeats down" : "sentence in"} column "${p.column}": ${p.text}`);
  wordy.length = 0;
  throw new Error(`A table cell reads as a sentence, or repeats down its column. A cell is a value; move the words to the hint, or set freeText on a column of text a person wrote.\n${lines.join("\n")}`);
}
