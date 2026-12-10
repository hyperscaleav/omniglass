import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

// A test gets its data the way the app does, from fetch, through the fake
// server in testing/server.ts. It does not seed the query cache with
// setQueryData: the console reads through the router's query() (#3446), which
// keeps a value only five seconds, so a seeded test would turn flaky (#3445,
// #2595). The guard stays so the old habit does not come back.

const SRC = join(__dirname);
const SELF = "seed-guard.test.ts";

// Test files, their testkit helpers (testseverity.ts, *.testkit.ts) and testing/.
// A call of any client: qc.setQueryData(, queryClient.setQueryData(, client().setQueryData(.
const SEEDS = /\bsetQueryData\s*\(/;

/** seeds says whether a test source seeds the cache, ignoring comment lines. */
function seeds(src: string): boolean {
  return src.split("\n").some((line) => !/^\s*\/\//.test(line) && SEEDS.test(line));
}

function testFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) return f === "node_modules" ? [] : testFiles(p);
    return /\.(test|testkit)\.tsx?$/.test(f) || /^test[a-z_]*\.ts$/.test(f) || dir.endsWith("/testing") ? [p] : [];
  });
}

const seeding = () =>
  testFiles(SRC)
    .map((file) => ({ file: relative(SRC, file).split("\\").join("/"), src: readFileSync(file, "utf8") }))
    .filter((t) => t.file !== SELF && seeds(t.src))
    .map((t) => t.file);

describe("no seeded query cache", () => {
  it("no test file calls setQueryData", () => {
    expect(seeding()).toEqual([]);
  });

  it("the pattern catches a seed on any client and spares what is not one", () => {
    expect(seeds("qc.setQueryData([...ME_KEY], me);")).toBe(true);
    expect(seeds("client().setQueryData(\n  KEY,\n  rows)")).toBe(true);
    expect(seeds("queryClient.setQueryData (key, v)")).toBe(true);
    expect(seeds("// qc.setQueryData(key, v) used to seed this")).toBe(false);
    expect(seeds("const mySetQueryDataLater = 1;")).toBe(false);
    expect(seeds("qc.getQueryData(KEY)")).toBe(false);
  });
});
