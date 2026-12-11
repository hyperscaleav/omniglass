import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

// Every component test renders through the one helper in web/src/testing/render
// (#3443). The Solid 2 move (#2595) swaps what that helper wraps, so it has to be
// the only file that names @solidjs/testing-library. This guard keeps a direct
// import out of the rest of web/src, tests and test kits included.

const SRC = join(__dirname);
const HELPER_DIR = join(SRC, "testing");
const DIRECT = /["']@solidjs\/testing-library["']/;

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) return p === HELPER_DIR ? [] : sources(p);
    return /\.(ts|tsx)$/.test(f) && p !== __filename ? [p] : [];
  });
}

describe("one render helper", () => {
  it("no file outside web/src/testing imports @solidjs/testing-library", () => {
    const hits: string[] = [];
    for (const file of sources(SRC)) {
      readFileSync(file, "utf8")
        .split("\n")
        .forEach((line, i) => {
          if (/^\s*\/\//.test(line)) return;
          if (DIRECT.test(line)) hits.push(`${relative(SRC, file)}:${i + 1}: ${line.trim()}`);
        });
    }
    expect(hits).toEqual([]);
  });

  it("the pattern catches an import, a mock and a dynamic import, and spares the helper", () => {
    expect(DIRECT.test('import { render } from "@solidjs/testing-library";')).toBe(true);
    expect(DIRECT.test("import { screen } from '@solidjs/testing-library'")).toBe(true);
    expect(DIRECT.test('vi.mock("@solidjs/testing-library", () => ({}));')).toBe(true);
    expect(DIRECT.test('await import("@solidjs/testing-library")')).toBe(true);
    expect(DIRECT.test('import { render } from "../testing/render";')).toBe(false);
    expect(DIRECT.test('import "@testing-library/jest-dom/vitest";')).toBe(false);
  });
});
