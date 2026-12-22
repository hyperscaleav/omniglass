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

// balanced is the text from the first brace at or after start to the one that
// closes it.
function balanced(src: string, start: number): string {
  const open = src.indexOf("{", start);
  if (open < 0) return "";
  let depth = 0;
  for (let i = open; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}" && --depth === 0) return src.slice(open, i + 1);
  }
  return src.slice(open);
}

// cleanupsInRefs is every ref whose callback calls onCleanup, written in place
// or as a function of the same file the ref names.
// It reads text, so it does not follow a helper the callback calls; a helper that
// watches size builds a ResizeObserver, which the guard above catches.
function cleanupsInRefs(src: string): string[] {
  const found: string[] = [];
  for (const m of src.matchAll(/\bref=\{/g)) {
    const ref = balanced(src, m.index);
    const name = ref.match(/^\{\s*([A-Za-z_$][\w$]*)\s*\}$/)?.[1];
    const at = name ? src.search(new RegExp(`\\bfunction\\s+${name}\\s*\\(|\\b${name}\\s*=\\s*(?:\\([^)]*\\)|\\w+)\\s*(?::[^=]+)?=>\\s*\\{`)) : -1;
    const body = at < 0 ? ref : balanced(src, at);
    if (/\bonCleanup\s*\(/.test(body)) found.push(ref.slice(0, 60));
  }
  return found;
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

describe("no ref callback registers a cleanup", () => {
  it("sees one written in place and one the ref names, and passes a plain ref", () => {
    expect(cleanupsInRefs("<div ref={(el) => { on(el); onCleanup(() => off(el)); }} />")).toHaveLength(1);
    expect(cleanupsInRefs("const watch = (el: HTMLElement) => { onCleanup(() => off(el)); }; <div ref={watch} />")).toHaveLength(1);
    expect(cleanupsInRefs("function watch(el: HTMLElement) { onCleanup(() => off(el)); } <div ref={watch} />")).toHaveLength(1);
    expect(cleanupsInRefs("let el!: HTMLElement; onCleanup(() => off(el)); <div ref={el} /><p ref={(e) => (el = e)} />")).toEqual([]);
  });

  it("no file does", () => {
    const found = walk(__dirname).flatMap((f) => cleanupsInRefs(stripComments(readFileSync(f, "utf8"))).map((r) => `${f.replace(__dirname + "/", "")}: ${r}`));
    expect(found, "register the cleanup in the component body").toEqual([]);
  });
});
