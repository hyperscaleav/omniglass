import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { isSentence, tableProblems } from "./testing/cellwords";

// "Words on screen" (.claude/skills/assess-ui/references/design-system.md): a
// column heading names its content. It is not a question and does not start
// with Why, How or What followed by more words ("When" alone is fine). This
// guard reads the source for column definitions. A column is an object literal
// with a string `label` and a `cell`, `cellAt`, `sortVal`, `head` or `width`
// beside it: the shape FlatTable, FlatList and TreeList take. A label that is
// not a plain string literal (a template, a variable) is not seen.

const SRC = join(__dirname);

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) return sources(p);
    return /\.tsx?$/.test(f) && !/\.test\.tsx?$/.test(f) && !/\.gen\.ts$/.test(f) ? [p] : [];
  });
}

// objectAround returns the text of the innermost { ... } that contains index i,
// skipping braces inside string literals.
function objectAround(s: string, i: number): { start: number; text: string } | null {
  let depth = 0;
  let start = -1;
  for (let j = i; j >= 0; j--) {
    const c = s[j];
    if (c === "}") depth++;
    else if (c === "{") {
      if (depth === 0) {
        start = j;
        break;
      }
      depth--;
    }
  }
  if (start < 0) return null;
  let d = 0;
  let quote: string | null = null;
  for (let j = start; j < s.length; j++) {
    const c = s[j];
    if (quote) {
      if (c === "\\") j++;
      else if (c === quote) quote = null;
    } else if (c === '"' || c === "'" || c === "`") quote = c;
    else if (c === "{") d++;
    else if (c === "}" && --d === 0) return { start, text: s.slice(start, j + 1) };
  }
  return null;
}

// Strip nested braces/parens content so a top-level property test is not fooled
// by a `cell:` inside a nested object.
function topLevel(obj: string): string {
  let depth = 0;
  let out = "";
  let quote: string | null = null;
  for (let j = 0; j < obj.length; j++) {
    const c = obj[j];
    if (quote) {
      if (c === "\\") {
        j++;
        continue;
      }
      if (c === quote) quote = null;
      if (depth === 1) out += c;
      continue;
    }
    if (c === '"' || c === "'" || c === "`") {
      quote = c;
      if (depth === 1) out += c;
      continue;
    }
    if (c === "{" || c === "(" || c === "[") depth++;
    if (depth === 1) out += c;
    if (c === "}" || c === ")" || c === "]") depth--;
  }
  return out;
}

export type Column = { label: string; line: number };

export function columnLabels(src: string): Column[] {
  const found: Column[] = [];
  const seen = new Set<number>();
  const re = /\blabel:\s*"([^"\n]*)"/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(src))) {
    const obj = objectAround(src, m.index);
    if (!obj || seen.has(obj.start)) continue;
    const top = topLevel(obj.text);
    if (!/\blabel:\s*"/.test(top)) continue;
    if (!/\b(cell|cellAt|sortVal|head|width)\s*:/.test(top)) continue;
    seen.add(obj.start);
    found.push({ label: m[1], line: src.slice(0, m.index).split("\n").length });
  }
  return found;
}

const BAD_START = /^(why|how|what|where|which|who|when)\s+\S/i;

export function badHeading(label: string): string | null {
  const t = label.trim();
  if (t.endsWith("?")) return "ends with a question mark";
  if (BAD_START.test(t)) return "starts with Why, How, What, Where, Which, Who or When and more words";
  return null;
}

// A heading that is not a column: the `label` or `eyebrow` a component takes
// (Eyebrow, Card, a blade field, a group, a section, a segmented control, a
// hint's name), a Drawer's `title`, and the text of an h1 to h6, a legend, a th
// or an element with class "eyebrow" or "font-semibold". A confirmation's title may be a
// question, so ConfirmDialog is left out. A label that is not a plain string
// is not seen.
export type Heading = { text: string; line: number };

export function headingTexts(src: string): Heading[] {
  const found: Heading[] = [];
  const lineAt = (i: number) => src.slice(0, i).split("\n").length;
  const attr = /\b(label|eyebrow|title)="([^"\n]*)"/g;
  let m: RegExpExecArray | null;
  while ((m = attr.exec(src))) {
    const before = src.slice(0, m.index);
    const tag = /<([A-Za-z][\w.]*)(?![\s\S]*<[A-Za-z])/.exec(before.slice(Math.max(0, before.length - 600)));
    const name = tag?.[1] ?? "";
    if (!/^[A-Z]/.test(name)) continue;
    if (m[1] === "title" && !/^(Drawer|Card|Page|Section)$/.test(name)) continue;
    found.push({ text: m[2], line: lineAt(m.index) });
  }
  const el = /<(h[1-6]|legend|th|[a-z]+ [^<>]*class="[^"]*\b(?:eyebrow|font-semibold)\b[^"]*"[^<>]*)(?:\s[^<>]*)?>([^<>{}\n]+)</g;
  while ((m = el.exec(src))) found.push({ text: m[2].trim(), line: lineAt(m.index) });
  return found;
}

describe("column headings name their content", () => {
  it("flags a question, and Why, How or What with more words", () => {
    expect(badHeading("Why it waits")).not.toBeNull();
    expect(badHeading("How it links")).not.toBeNull();
    expect(badHeading("What it is")).not.toBeNull();
    expect(badHeading("What if")).not.toBeNull();
    expect(badHeading("Linked?")).not.toBeNull();
    expect(badHeading("When")).toBeNull();
    expect(badHeading("What")).toBeNull();
    expect(badHeading("Matched on")).toBeNull();
    expect(badHeading("Whatever")).toBeNull();
  });

  it("finds a column by its shape, not any label", () => {
    const src = [
      `const cols = [`,
      `  { key: "reason", label: "Why it waits", cell: (a) => a.reason },`,
      `  { key: "t", label: "Time", width: "90px", cell: (a) => a.t },`,
      `];`,
      `const menu = { label: "Why not", onClick: () => 1 };`,
      `const tree = { name: { label: "How much", width: 120 } };`,
    ].join("\n");
    expect(columnLabels(src).map((c) => c.label)).toEqual(["Why it waits", "Time", "How much"]);
  });

  it("no column heading under web/src is a question or starts Why, How or What", () => {
    const hits: string[] = [];
    let seen = 0;
    for (const file of sources(SRC)) {
      for (const c of columnLabels(readFileSync(file, "utf8"))) {
        seen++;
        const why = badHeading(c.label);
        if (why) hits.push(`${relative(SRC, file)}:${c.line} "${c.label}" ${why}`);
      }
    }
    expect(seen).toBeGreaterThan(100); // the finder still sees the columns
    expect(hits).toEqual([]);
  });
});

describe("table cells are values, not sentences", () => {
  const table = (head: string[], rows: string[][], free: number[] = []) => {
    const t = document.createElement("table");
    t.innerHTML =
      `<thead><tr>${head.map((h) => `<th>${h}</th>`).join("")}</tr></thead><tbody>` +
      rows.map((r) => `<tr>${r.map((c, i) => `<td${free.includes(i) ? " data-free-text" : ""}>${c}</td>`).join("")}</tr>`).join("") +
      `</tbody>`;
    return t;
  };

  it("reads a sentence as several words ending in a period, or one period then another sentence", () => {
    expect(isSentence("Same serial number, SN4. It links only if you approve.")).toBe(true);
    expect(isSentence("More than one component has serial number SN1.")).toBe(true);
    expect(isSentence("Same number. It links")).toBe(true);
    expect(isSentence("Serial number SN4")).toBe(false);
    expect(isSentence("First match")).toBe(false);
    expect(isSentence("healthy")).toBe(false);
    expect(isSentence("v1.2.3 on 10.0.0.4")).toBe(false);
    expect(isSentence("Done.")).toBe(false);
  });

  it("fails the old Approvals row and passes the plain one", () => {
    const old = table(["Why it waits"], [["Same serial number, SN4. It links only if you approve."]]);
    // one column is not a data row for the checker (a lone cell is a fallback), so add a name column
    const oldRow = table(["Name", "Why it waits"], [["SN4", "Same serial number, SN4. It links only if you approve."]]);
    expect(tableProblems(old)).toEqual([]);
    expect(tableProblems(oldRow).map((p) => p.why)).toEqual(["sentence"]);
    const plain = table(["Name", "Matched on"], [["SN4", "Serial number SN4"]]);
    expect(tableProblems(plain)).toEqual([]);
  });

  it("lets a column of text someone wrote be a sentence, when it says so", () => {
    const t = table(["Name", "Message"], [["a", "The projector lamp is nearly spent."]], [1]);
    expect(tableProblems(t)).toEqual([]);
  });

  it("checks each line of a cell on its own", () => {
    const t = table(["Name", "Reading"], [["a", "<div><span>Serial number SN4</span><span>It links only if you approve.</span></div>"]]);
    expect(tableProblems(t).map((p) => p.text)).toEqual(["It links only if you approve."]);
  });

  it("fails a long line that repeats down a column, and allows a repeated value", () => {
    const long = "Something else this service reports has serial number SN2 too so neither links";
    const t = table(["Name", "Note"], [["a", long], ["b", long]]);
    expect(tableProblems(t).map((p) => p.why)).toEqual(["repeats"]);
    const v = table(["Name", "State"], [["a", "First match"], ["b", "First match"]]);
    expect(tableProblems(v)).toEqual([]);
  });
});

// A form that asks in questions, worded so on its ticket (#3759). Exactly these,
// in this file: any other question still fails.
const ASKED = new Set(["What happens first?", "Then what happens?", "What should people hear?"].map((q) => `components/CorrelationForm.tsx ${q}`));

describe("card and section headings name their content", () => {
  it("finds a heading by the component that draws it", () => {
    const src = [
      `<Eyebrow label="What it is" hint="x" />`,
      `<ConfirmDialog title="Remove this?" />`,
      `<Drawer open title="What if" />`,
      `<h2 class="eyebrow">Where work is lost</h2>`,
      `<Card label="Queues" action={<Button>What if</Button>} />`,
      `<div title="Why not">x</div>`,
    ].join("\n");
    expect(headingTexts(src).map((h) => h.text)).toEqual(["What it is", "What if", "Queues", "Where work is lost"]);
  });

  it("no heading under web/src is a question or starts Why, How, What, Where, Which, Who or When with more words", () => {
    const hits: string[] = [];
    let seen = 0;
    for (const file of sources(SRC)) {
      for (const h of headingTexts(readFileSync(file, "utf8"))) {
        seen++;
        const why = badHeading(h.text);
        if (why && !ASKED.has(`${relative(SRC, file)} ${h.text}`)) hits.push(`${relative(SRC, file)}:${h.line} "${h.text}" ${why}`);
      }
    }
    expect(seen).toBeGreaterThan(100); // the finder still sees the headings
    expect(hits).toEqual([]);
  });
});
