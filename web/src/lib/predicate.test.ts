import { describe, it, expect } from "vitest";
import { buildPredicate, toggleFacet, facetActive, matchOp, tokenToChip, type FilterKey, type Chip, parseChips } from "./predicate";

type Row = { name: string; type: string; ports: number };
const rows: Row[] = [
  { name: "av-1", type: "display", ports: 2 },
  { name: "av-2", type: "camera", ports: 1 },
  { name: "lab-1", type: "display", ports: 4 },
];
const keys: FilterKey<Row>[] = [
  { key: "name", type: "string", hint: "substring", get: (r) => r.name },
  { key: "type", type: "string", hint: "exact", get: (r) => r.type },
  { key: "ports", type: "number", get: (r) => r.ports },
];

const apply = (chips: Chip[]) => rows.filter(buildPredicate(keys, chips));

describe("buildPredicate resolve", () => {
  it("matches a typed value through what it resolves to", () => {
    const keys = [{ key: "kind", type: "string" as const, get: (r: { k: string }) => r.k, resolve: (v: string) => (v === "old" ? ["a", "b"] : [v]) }];
    const rows = [{ k: "a" }, { k: "b" }, { k: "c" }];
    expect(rows.filter(buildPredicate(keys, [{ key: "kind", op: "eq", values: ["old"] }]))).toEqual([{ k: "a" }, { k: "b" }]);
    expect(rows.filter(buildPredicate(keys, [{ key: "kind", op: "eq", values: ["c"] }]))).toEqual([{ k: "c" }]);
  });
});

describe("faceted predicate", () => {
  it("within a key, values are OR", () => {
    // type = display OR camera -> all three
    const chips: Chip[] = [{ key: "type", op: "eq", values: ["display", "camera"] }];
    expect(apply(chips).map((r) => r.name)).toEqual(["av-1", "av-2", "lab-1"]);
  });

  it("across keys, chips are AND", () => {
    const chips: Chip[] = [
      { key: "type", op: "eq", values: ["display"] },
      { key: "name", op: "contains", values: ["av"] },
    ];
    expect(apply(chips).map((r) => r.name)).toEqual(["av-1"]); // display AND name~av
  });

  it("an unknown key never excludes rows", () => {
    expect(apply([{ key: "ghost", op: "eq", values: ["x"] }])).toHaveLength(3);
  });

  it("numeric operators compare as numbers", () => {
    expect(apply([{ key: "ports", op: "gte", values: ["2"] }]).map((r) => r.name)).toEqual(["av-1", "lab-1"]);
  });
});

describe("toggleFacet (within-key OR, click-to-remove, empty-drop)", () => {
  it("adds a value as a new chip", () => {
    expect(toggleFacet([], "type", "display")).toEqual([{ key: "type", op: "eq", values: ["display"] }]);
  });
  it("adds a second value to the same key (OR), not a second chip", () => {
    const a = toggleFacet([], "type", "display");
    const b = toggleFacet(a, "type", "camera");
    expect(b).toHaveLength(1);
    expect(b[0].values).toEqual(["display", "camera"]);
  });
  it("toggling an active value removes it", () => {
    const a: Chip[] = [{ key: "type", op: "eq", values: ["display", "camera"] }];
    expect(toggleFacet(a, "type", "display")[0].values).toEqual(["camera"]);
  });
  it("removing the last value drops the chip", () => {
    const a: Chip[] = [{ key: "type", op: "eq", values: ["display"] }];
    expect(toggleFacet(a, "type", "display")).toEqual([]);
  });
  it("facetActive reflects membership", () => {
    const a: Chip[] = [{ key: "type", op: "eq", values: ["display"] }];
    expect(facetActive(a, "type", "display")).toBe(true);
    expect(facetActive(a, "type", "camera")).toBe(false);
  });
});

describe("matchOp + tokenToChip", () => {
  it("eq matches string case-insensitively and numerically", () => {
    expect(matchOp("eq", "Display", "display")).toBe(true);
    expect(matchOp("eq", 2, "2")).toBe(true);
  });
  it("contains / starts / ends", () => {
    expect(matchOp("contains", "av-1", "v-")).toBe(true);
    expect(matchOp("starts", "av-1", "av")).toBe(true);
    expect(matchOp("ends", "av-1", "-1")).toBe(true);
  });
  it("parses a bare token against the fallback key", () => {
    expect(tokenToChip("av", keys, "name")).toEqual({ key: "name", op: "contains", values: ["av"] });
  });
  it("parses key:op:value with a glyph prefix", () => {
    expect(tokenToChip("ports:>=2", keys, "name")).toEqual({ key: "ports", op: "gte", values: ["2"] });
  });
  it("rejects an empty value", () => {
    expect(tokenToChip("name:", keys, "name")).toBeNull();
  });
});

import { opsFor, valueless, tagFilterKeys, tagKeysOf } from "./predicate";

type Tagged = { name: string; tags: Record<string, string> };
const tagged: Tagged[] = [
  { name: "codec-1", tags: { environment: "prod", vendor: "cisco" } },
  { name: "codec-2", tags: { environment: "staging" } },
  { name: "display-1", tags: {} },
];

describe("presence operators (exists / absent)", () => {
  it("opsFor offers exists/absent only for a presence-capable key", () => {
    expect(opsFor("string")).not.toContain("exists");
    expect(opsFor("string", true)).toContain("exists");
    expect(opsFor("string", true)).toContain("absent");
  });

  it("matchOp exists is true for a set value, false for empty", () => {
    expect(matchOp("exists", "prod", "")).toBe(true);
    expect(matchOp("exists", "", "")).toBe(false);
    expect(matchOp("absent", "", "")).toBe(true);
    expect(matchOp("absent", "prod", "")).toBe(false);
  });

  it("valueless flags the presence operators", () => {
    expect(valueless("exists")).toBe(true);
    expect(valueless("absent")).toBe(true);
    expect(valueless("eq")).toBe(false);
  });
});

describe("tag facets", () => {
  const tagKeys = tagFilterKeys<Tagged>(tagKeysOf(tagged), new Set(["name"]));
  const withStatic = [{ key: "name", type: "string" as const, get: (r: Tagged) => r.name }, ...tagKeys];
  const apply = (chips: Chip[]) => tagged.filter(buildPredicate(withStatic, chips));

  it("derives one facet per tag key present on the rows, sorted", () => {
    expect(tagKeys.map((k) => k.key)).toEqual(["environment", "vendor"]);
  });

  it("excludes a tag key that collides with a static facet", () => {
    const keys = tagFilterKeys<Tagged>(["name", "environment"], new Set(["name"]));
    expect(keys.map((k) => k.key)).toEqual(["environment"]);
  });

  it("filters rows by a tag value (eq)", () => {
    expect(apply([{ key: "environment", op: "eq", values: ["prod"] }]).map((r) => r.name)).toEqual(["codec-1"]);
  });

  it("filters by tag presence (exists) and absence (absent)", () => {
    expect(apply([{ key: "vendor", op: "exists", values: [] }]).map((r) => r.name)).toEqual(["codec-1"]);
    expect(apply([{ key: "environment", op: "absent", values: [] }]).map((r) => r.name)).toEqual(["display-1"]);
  });

  it("autocompletes the distinct values in use for a key", () => {
    const env = tagKeys.find((k) => k.key === "environment")!;
    expect(env.values!(tagged)).toEqual(["prod", "staging"]);
  });

  it("tokenToChip parses value-less presence tokens on a presence key", () => {
    expect(tokenToChip("environment:?", withStatic, "name")).toEqual({ key: "environment", op: "exists", values: [] });
    expect(tokenToChip("vendor:!?", withStatic, "name")).toEqual({ key: "vendor", op: "absent", values: [] });
  });

  it("does not treat a presence token as value-less on a non-presence key", () => {
    // "name:?" on the non-presence name key parses "?" as a literal value, not exists.
    const c = tokenToChip("name:?", withStatic, "name");
    expect(c).toEqual({ key: "name", op: "contains", values: ["?"] });
  });
});

describe("parseChips", () => {
  // Chips ride the address so a link carries a filter, which makes the param
  // input from somebody else: a pasted, truncated or hand-edited link must
  // yield no filter, never a page that throws while reading it.
  it("round-trips what the bar wrote", () => {
    const chips = [{ key: "health", op: "eq", values: ["outage", "degraded"] }];
    expect(parseChips(JSON.stringify(chips))).toEqual(chips);
  });

  it("reads an absent or empty param as no filter", () => {
    expect(parseChips(undefined)).toEqual([]);
    expect(parseChips("")).toEqual([]);
  });

  it("reads anything that is not a list of chips as no filter", () => {
    expect(parseChips("{not json")).toEqual([]);
    expect(parseChips("5")).toEqual([]);
    expect(parseChips("null")).toEqual([]);
    expect(parseChips('{"key":"health"}')).toEqual([]);
  });

  it("drops a malformed chip and keeps the well-formed ones beside it", () => {
    const raw = JSON.stringify([
      { key: "path", op: "contains", values: ["West"] },
      { key: "health" },
      { key: 7, op: "eq", values: ["x"] },
      { key: "health", op: "no-such-op", values: ["outage"] },
      { key: "health", op: "eq", values: "outage" },
      { key: "health", op: "eq", values: [1, "outage"] },
      null,
    ]);
    expect(parseChips(raw)).toEqual([{ key: "path", op: "contains", values: ["West"] }]);
  });
});

// A field made of several texts (a row's every column, #3894): a chip matches any
// one of them, and "not equal" means none of them is the value.
describe("a many-valued field", () => {
  type R = { texts: string[] };
  const keys: FilterKey<R>[] = [{ key: "any", type: "string", plain: true, get: (r) => r.texts }];
  const row: R = { texts: ["alice", "outpost", ""] };
  const match = (op: Chip["op"], v: string) => buildPredicate(keys, [{ key: "any", op, values: [v] }])(row);

  it("matches any one of its texts, never two run together", () => {
    expect(match("contains", "OUT")).toBe(true);
    expect(match("eq", "outpost")).toBe(true);
    expect(match("starts", "ali")).toBe(true);
    expect(match("contains", "aliceoutpost")).toBe(false);
  });

  it("is not equal only when none of its texts is the value", () => {
    expect(match("neq", "alice")).toBe(false);
    expect(match("neq", "bob")).toBe(true);
  });

  it("takes a plain word whole, colon and all", () => {
    expect(tokenToChip("10:02", keys, "any")).toEqual({ key: "any", op: "contains", values: ["10:02"] });
    expect(tokenToChip("any:outpost", keys, "any")).toEqual({ key: "any", op: "contains", values: ["outpost"] });
  });

  it("reads a key typed with capitals as that key", () => {
    expect(tokenToChip("Any:bob", keys, "any")).toEqual({ key: "any", op: "contains", values: ["bob"] });
  });
});

// The address is somebody else's text (#3894): a name every object inherits is
// neither a key nor an operator.
describe("chips from a crafted link", () => {
  it("drops an inherited name as an operator and ignores it as a key", () => {
    expect(parseChips(JSON.stringify([{ key: "name", op: "toString", values: ["x"] }]))).toEqual([]);
    const keys: FilterKey<{ name: string }>[] = [{ key: "name", type: "string", get: (r) => r.name }];
    expect(buildPredicate(keys, [{ key: "toString", op: "eq", values: ["x"] }])({ name: "a" })).toBe(true);
  });
});
