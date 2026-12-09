import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

// A test gets its data the way the app does, from fetch, through the fake
// server in testing/server.ts. It does not seed the query cache with
// setQueryData: the console is leaving TanStack Query for the router's query(),
// which keeps a value only five seconds and cannot be seeded, so a seeded test
// would turn flaky or fail at the switch (#3445, #2595).
//
// seed-allowlist.json names the test files that still seed while they move
// over. It only shrinks: a test file not on it that seeds fails, and a file on
// it that no longer seeds fails until it is taken off.

const SRC = join(__dirname);
const STILL_SEEDING: string[] = JSON.parse(readFileSync(join(SRC, "seed-allowlist.json"), "utf8"));
const SELF = "seed-guard.test.ts";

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
    return /\.test\.tsx?$/.test(f) ? [p] : [];
  });
}

const seeding = () =>
  testFiles(SRC)
    .map((file) => ({ file: relative(SRC, file).split("\\").join("/"), src: readFileSync(file, "utf8") }))
    .filter((t) => t.file !== SELF && seeds(t.src))
    .map((t) => t.file);

describe("no seeded query cache", () => {
  it("no test file outside the allowlist calls setQueryData", () => {
    const listed = new Set(STILL_SEEDING);
    expect(seeding().filter((f) => !listed.has(f))).toEqual([]);
  });

  it("the allowlist names only files that still seed, so it only shrinks", () => {
    const still = new Set(seeding());
    expect(STILL_SEEDING.filter((f) => !still.has(f))).toEqual([]);
    expect([...STILL_SEEDING].sort()).toEqual(STILL_SEEDING);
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
