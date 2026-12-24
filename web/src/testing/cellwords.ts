// The "Words on screen" rule for table cells (design-system.md): a cell is a
// value, not a sentence. These are the pure checks; test-setup.ts runs them
// over every table a component test draws. Nothing here is imported by app
// code, so none of it is in the production bundle.

// A line this long that repeats down a column is a sentence in disguise, even
// with no period. A shorter repeat is a value ("First match", "Dec 8, 12:02 PM",
// a criteria expression) and is fine: the check cannot tell a short sentence
// from a short value, so it stays quiet on them.
const REPEAT_WORDS = 8;

const words = (s: string) => s.split(/\s+/).filter(Boolean).length;

// isSentence: several words that end in a period, or a period followed by the
// start of another sentence. "Serial number SN4" and "First match" are values.
// A dotted value (v1.2.3, 10.0.0.4, e.g.) is not a sentence end: the period
// must be followed by a space and a capital, or be the last character.
export function isSentence(text: string): boolean {
  const t = text.replace(/\s+/g, " ").trim();
  if (words(t) < 3) return false;
  return /[.!?]$/.test(t) || /[a-z0-9)][.!?] [A-Z]/.test(t);
}

// blocks: the lines of a cell. Each element with no child element is one line,
// as is each loose text node, so a name with a sub-line under it is two lines
// and a long cell is checked line by line, not as one run of text.
export function blocks(cell: Element): string[] {
  const out: string[] = [];
  const walk = (el: Element) => {
    if (el.getAttribute("data-free-text") != null) return;
    if (el.children.length === 0) {
      const t = (el.textContent ?? "").replace(/\s+/g, " ").trim();
      if (t) out.push(t);
      return;
    }
    for (const n of Array.from(el.childNodes)) {
      if (n.nodeType === 3) {
        const t = (n.textContent ?? "").replace(/\s+/g, " ").trim();
        if (t) out.push(t);
      } else if (n.nodeType === 1) walk(n as Element);
    }
  };
  walk(cell);
  return out;
}

export type CellProblem = { column: string; text: string; why: "sentence" | "repeats" };

// tableProblems checks one table: no line in a cell is a sentence, and no
// sentence-length line repeats down one column. A column marked freeText
// (data-free-text on its cells: FlatColumn.freeText) holds what a person or a
// device wrote, and is skipped.
export function tableProblems(table: Element): CellProblem[] {
  const problems: CellProblem[] = [];
  const heads = Array.from(table.querySelectorAll("thead th")).map((th) => (th.textContent ?? "").trim());
  const seen = new Map<string, number>();
  const reported = new Set<string>();
  for (const tr of Array.from(table.querySelectorAll("tbody > tr"))) {
    const cells = Array.from(tr.children).filter((c) => c.tagName === "TD");
    if (cells.length < 2) continue; // a heading row or a lone fallback cell
    cells.forEach((td, i) => {
      const column = heads[i] || `column ${i + 1}`;
      for (const text of blocks(td)) {
        if (isSentence(text)) {
          problems.push({ column, text, why: "sentence" });
          continue;
        }
        if (words(text) < REPEAT_WORDS) continue;
        const k = `${i}\u0000${text}`;
        seen.set(k, (seen.get(k) ?? 0) + 1);
        if (seen.get(k) === 2 && !reported.has(k)) {
          reported.add(k);
          problems.push({ column, text, why: "repeats" });
        }
      }
    });
  }
  return problems;
}
