import { describe, expect, it } from "vitest";
import { readFileSync, readdirSync, statSync } from "node:fs";
import { join } from "node:path";

// Guard (#3720): Solid's development build halts the page when onCleanup runs
// inside a ref callback, and a ResizeObserver built in a ref wants exactly
// that. So a ref watches size through createSizeWatch (lib/size_watch.ts),
// which registers its cleanup in the component body.
//
// Two files build a ResizeObserver themselves, and are fine: they do it in
// onSettled and return the disconnect from it, which Solid allows. A new file
// that needs a size should use the helper, not join this list.
const ALLOWED = new Set(["lib/size_watch.ts", "components/SystemMap.tsx", "components/TopBar.tsx"]);
const BUILDS = /\bnew\s+ResizeObserver\b/;

function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) walk(p, out);
    else if (/\.tsx?$/.test(name) && !/\.test\.tsx?$/.test(name) && !/\.gen\.ts$/.test(name)) out.push(p);
  }
  return out;
}

const stripComments = (src: string) => src.replace(/\/\*[\s\S]*?\*\//g, "").replace(/(^|[^:])\/\/.*$/gm, "$1");

describe("only the size helper builds a ResizeObserver", () => {
  it("sees a construction and ignores a comment", () => {
    expect(BUILDS.test(stripComments("const ro = new ResizeObserver(() => {});"))).toBe(true);
    expect(BUILDS.test(stripComments("// new ResizeObserver is not allowed here"))).toBe(false);
  });

  it("no other file builds one", () => {
    const found: string[] = [];
    for (const f of walk(__dirname)) {
      const rel = f.replace(__dirname + "/", "");
      if (ALLOWED.has(rel)) continue;
      if (BUILDS.test(stripComments(readFileSync(f, "utf8")))) found.push(rel);
    }
    expect(found, "use createSizeWatch from lib/size_watch.ts").toEqual([]);
  });

  it("the two onSettled files still return their disconnect", () => {
    for (const rel of ["components/SystemMap.tsx", "components/TopBar.tsx"]) {
      const src = stripComments(readFileSync(join(__dirname, rel), "utf8"));
      expect(src, rel).toMatch(/onSettled\(/);
      expect(src, rel).toMatch(/return\s*\(\)\s*=>\s*ro\.disconnect\(\)/);
    }
  });
});
