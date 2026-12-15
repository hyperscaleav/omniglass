import { describe, it, expect } from "vitest";
import { groupByRoot, healthRoot, rootWords, type QueueAlarm } from "./consequence";
import { uuidFor } from "./testids";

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

describe("a system's own alarm as the root (#3209)", () => {
  it("reads as what it says, with no component to name", () => {
    const root = { id: "r", component: "", component_id: "", message: "routing mismatch", raised_at: "2026-12-01T10:00:00Z" };
    expect(rootWords(root, () => "10:00")).toBe("routing mismatch since 10:00");
    expect(rootWords({ ...root, raised_at: undefined }, () => "10:00")).toBe("routing mismatch");
  });
});

// The report names the root of a system's health (#3645). It is the server's
// answer; the console only finds what to link it to.
describe("healthRoot", () => {
  const sys = (over: object) => ({ owner_kind: "system", owner: "s1", health: "outage", reason: "alarm on slot display: A slot has fewer working members than it needs", ...over }) as never;
  const sw = { id: "r", component: "switch-1", component_id: uuidFor("switch-1"), message: "" };

  it("is the component the root alarm is on, for an own outage and an impacted one", () => {
    expect(healthRoot(sys({ cause: "own", root_alarm: sw }))).toEqual({ lead: "caused by", kind: "component", id: uuidFor("switch-1"), name: "switch-1" });
    expect(healthRoot(sys({ cause: "impacted", root_alarm: sw }))).toEqual({ lead: "impacted by", kind: "component", id: uuidFor("switch-1"), name: "switch-1" });
  });

  it("is the child system when the root alarm is on one", () => {
    const root_alarm = { id: uuidFor("al"), component: "", component_id: "", message: "No picture" };
    const members = [{ kind: "system", id: uuidFor("half-a"), name: "half-a", health: "outage", outside_slot: false, slot: "half", alarms: [{ id: uuidFor("al"), component: "", component_id: "", system: "half-a", system_id: uuidFor("half-a") }] }];
    expect(healthRoot(sys({ cause: "own", root_alarm, members }))).toEqual({ lead: "caused by", kind: "system", id: uuidFor("half-a"), name: "half-a" });
  });

  it("says nothing when the root is the system's own alarm, which the reason already reads out", () => {
    expect(healthRoot(sys({ cause: "own", root_alarm: { id: "r3", component: "", component_id: "", message: "" }, alarms: [{ id: "r3" }] }))).toBeNull();
    expect(healthRoot(sys({ cause: "own" }))).toBeNull();
    expect(healthRoot(sys({ health: "healthy", cause: "own", root_alarm: sw }))).toBeNull();
  });

  it("says upstream when the reader may not open the root", () => {
    expect(healthRoot(sys({ cause: "impacted" }))).toEqual({ lead: "impacted by", kind: "words", name: "an upstream outage" });
  });

  it("names no cause on a component's own report: its root is its own alarm", () => {
    expect(healthRoot(sys({ owner_kind: "component", cause: "own", root_alarm: sw }))).toBeNull();
  });
});
