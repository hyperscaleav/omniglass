import { describe, it, expect } from "vitest";
import { groupByRoot, impactedWords, rootWords, type QueueAlarm } from "./consequence";

// The storm's console words (#3102, ADR-2895): a consequence names its root,
// the queue groups consequences under their root, and an owner pulled down
// only by consequences reads impacted by the root.

const al = (id: string, over: Partial<QueueAlarm> = {}): QueueAlarm => ({
  id,
  component: `c-${id}`,
  component_id: `cid-${id}`,
  severity: "high",
  message: `m-${id}`,
  raised_at: "2026-12-03T14:02:00Z",
  consequential: false,
  ...over,
});
const root = (id: string) => ({ id, component: `c-${id}`, component_id: `cid-${id}`, message: `m-${id}`, raised_at: "2026-12-03T14:02:00Z" });

describe("groupByRoot", () => {
  it("puts each consequence under its root, every root first, in the queue's order", () => {
    const g = groupByRoot([
      al("kid-1", { consequential: true, root_alarm: root("sw") }),
      al("own"),
      al("sw"),
      al("kid-2", { consequential: true, root_alarm: root("sw") }),
    ]);
    expect(g.map((x) => [x.root?.id ?? x.header?.id, x.children.map((c) => c.id)])).toEqual([
      ["own", []],
      ["sw", ["kid-1", "kid-2"]],
    ]);
  });

  it("gives consequences whose root is not on the page a header naming it, after the roots", () => {
    const g = groupByRoot([al("kid-1", { consequential: true, root_alarm: root("sw") }), al("own")]);
    expect(g[0].root?.id).toBe("own");
    expect(g[1].root).toBeNull();
    expect(g[1].header?.component).toBe("c-sw");
    expect(g[1].children.map((c) => c.id)).toEqual(["kid-1"]);
  });

  it("groups consequences whose root the reader cannot open under one unnamed header", () => {
    const g = groupByRoot([al("a", { consequential: true }), al("b", { consequential: true })]);
    expect(g).toHaveLength(1);
    expect(g[0].header).toBeNull();
    expect(g[0].children.map((c) => c.id)).toEqual(["a", "b"]);
  });
});

describe("rootWords", () => {
  it("names the root and since when, or says upstream when it cannot", () => {
    expect(rootWords(root("sw"), (t) => t.slice(11, 16))).toBe("upstream c-sw: m-sw since 14:02");
    expect(rootWords({ ...root("sw"), message: "" }, (t) => t.slice(11, 16))).toBe("upstream c-sw down since 14:02");
    expect(rootWords(undefined, (t) => t)).toBe("upstream outage");
  });
});

describe("impactedWords", () => {
  it("reads only an impacted outage or degradation, naming its root", () => {
    expect(impactedWords({ health: "outage", cause: "impacted", root_alarm: root("sw") })).toBe("impacted by c-sw");
    expect(impactedWords({ health: "outage", cause: "impacted" })).toBe("impacted by an upstream outage");
    expect(impactedWords({ health: "outage", cause: "own", root_alarm: root("sw") })).toBeNull();
    expect(impactedWords({ health: "healthy" })).toBeNull();
  });
});

describe("a system's own alarm as the root (#3209)", () => {
  it("reads as what it says, with no component to name", () => {
    const root = { id: "r", component: "", component_id: "", message: "routing mismatch", raised_at: "2026-12-01T10:00:00Z" };
    expect(rootWords(root, () => "10:00")).toBe("routing mismatch since 10:00");
    expect(rootWords({ ...root, raised_at: undefined }, () => "10:00")).toBe("routing mismatch");
  });
});
