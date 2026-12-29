import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

// A form is never built by a function written into the JSX (#4239). Solid runs
// such a function again each time something it read changes, so
//
//   {(() => { const row = r(); return <RuleForm rule={row} />; })()}
//
// builds a new, empty form on every read of the rules, and what a person typed
// is gone. Write it with <Show> or <Switch> and hand the form the live row as a
// prop; lib/follow_server keeps it in step until the person types.
//
// This catches that one shape. It does not catch every way to build a form
// again: a keyed <Show> or a <For> over rows that are read again, or a render
// function handed to a shared component and called in its JSX, do it too. Those
// are held by each form's own test: type, read again, look.

const here = dirname(fileURLToPath(import.meta.url));

function sourceFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) sourceFiles(full, out);
    else if (/\.tsx$/.test(entry) && !/\.test\.tsx$/.test(entry)) out.push(full);
  }
  return out;
}

// inlineFunctions returns the source of each function called where it is
// written in the JSX, from `{(() => {` to the brace that closes it.
export function inlineFunctions(src: string): string[] {
  const out: string[] = [];
  for (const m of src.matchAll(/\{\s*\(\(\)\s*=>\s*[{(]/g)) {
    let depth = 0;
    let i = m.index!;
    for (; i < src.length; i++) {
      if (src[i] === "{") depth++;
      else if (src[i] === "}" && --depth === 0) break;
    }
    out.push(src.slice(m.index!, i + 1));
  }
  return out;
}

const holdsAForm = (block: string) => /<([A-Z]\w*(Form|Fields)\b|input\b|textarea\b|select\b)/.test(block);

describe("no form is built by a function written into the JSX", () => {
  it("finds the shape that emptied the event rule's drawer", () => {
    const was = `<Drawer>{(() => { const row = r(); return row.x ? <RuleForm rule={row} /> : null; })()}</Drawer>`;
    expect(inlineFunctions(was).filter(holdsAForm)).toHaveLength(1);
  });

  it("holds for every component", () => {
    const found = sourceFiles(here).flatMap((f) => inlineFunctions(readFileSync(f, "utf8")).filter(holdsAForm).map(() => relative(here, f)));
    expect(found).toEqual([]);
  });
});
