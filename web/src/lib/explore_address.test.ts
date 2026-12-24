import { describe, expect, it } from "vitest";
import { EXPANDED_LIMIT, expandedFromParam, expandedParam } from "./explore_address";

const id = (n: number) => `01a2a46e-9ff4-7715-a13f-${String(n).padStart(12, "0")}`;

describe("the opened places in Explore's address", () => {
  it("round trips through a short code per place", () => {
    const param = expandedParam(new Set([id(1), id(2), "unplaced"]));
    expect(param).toBe("000000000001,000000000002,unplaced");
    expect(expandedFromParam(param!, [id(1), id(2), id(3), "unplaced"])).toEqual(new Set([id(1), id(2), "unplaced"]));
  });
  it("ignores codes that name no place", () => {
    expect(expandedFromParam("zzz,000000000001", [id(1)])).toEqual(new Set([id(1)]));
  });
  it("is absent when nothing is open", () => {
    expect(expandedParam(new Set())).toBeUndefined();
  });
  it("leaves the address alone past the limit, so a reload is never refused as too long", () => {
    const many = (n: number) => new Set(Array.from({ length: n }, (_, i) => id(i)));
    expect(expandedParam(many(EXPANDED_LIMIT))).toBeDefined();
    expect(expandedParam(many(EXPANDED_LIMIT + 1))).toBeUndefined();
  });
});
