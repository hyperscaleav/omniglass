import { describe, it, expect } from "vitest";
import { glanceIntervals, orderMembers, starredOf, type Glance, type MemberGlance } from "./glance";

const g = (keys: Glance["keys"]): Glance => ({ keys, properties: [], metrics: [], instances: [] });
const m = (id: string, component: string): MemberGlance => ({ ...g([]), id, component });

describe("glance", () => {
  it("hands the Timeline the keys and their lanes, in the glance's order", () => {
    expect(starredOf(g([{ key: "power-state", lane: "property", every_seconds: 30 }, { key: "uptime", lane: "metric", every_seconds: 0 }]))).toEqual([
      { key: "power-state", lane: "property" },
      { key: "uptime", lane: "metric" },
    ]);
    expect(starredOf(undefined)).toEqual([]);
  });

  it("judges staleness against the producing driver's poll, and none where no poll emits the key", () => {
    const iv = glanceIntervals(g([{ key: "power-state", lane: "property", every_seconds: 30 }, { key: "call-state", lane: "property", every_seconds: 0 }]));
    expect(iv.get("power-state")).toBe(30_000);
    expect(iv.has("call-state")).toBe(false);
  });

  it("orders members as the Components section lists them, then the rest by name", () => {
    const out = orderMembers([m("c", "zeta"), m("x", "beta"), m("a", "alpha"), m("y", "aardvark")], ["a", "c"]);
    expect(out.map((x) => x.id)).toEqual(["a", "c", "y", "x"]);
  });
});
