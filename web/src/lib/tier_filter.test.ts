import { describe, it, expect } from "vitest";
import { tierOf, withTier } from "./tier_filter";

describe("tier filter", () => {
  it("reads one tier chip as its tier, and anything else as All", () => {
    expect(tierOf([])).toBe("all");
    expect(tierOf([{ key: "tier", op: "eq", values: ["system"] }])).toBe("system");
    expect(tierOf([{ key: "name", op: "contains", values: ["x"] }, { key: "tier", op: "eq", values: ["component"] }])).toBe("component");
    expect(tierOf([{ key: "tier", op: "eq", values: ["component", "system"] }])).toBe("all");
    expect(tierOf([{ key: "tier", op: "neq", values: ["system"] }])).toBe("all");
  });

  it("sets a tier as one chip in place of any other, keeping the rest", () => {
    const name = { key: "name", op: "contains" as const, values: ["x"] };
    expect(withTier([name, { key: "tier", op: "neq", values: ["system"] }], "system")).toEqual([name, { key: "tier", op: "eq", values: ["system"] }]);
    expect(withTier([name, { key: "tier", op: "eq", values: ["system"] }], "all")).toEqual([name]);
  });
});
