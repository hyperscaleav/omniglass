import { describe, it, expect } from "vitest";
import { groupByCause, healthRoot } from "./caused";
import { uuidFor } from "./testids";

// One alarm causing others (#3102, #3671): a list folds what an alarm caused
// under it, and an owner pulled down only by such alarms reads impacted by the
// cause.

const al = (id: string, cause?: string, clearedAt?: string) => ({ id, caused: cause !== undefined, root: cause ? { id: cause } : null, clearedAt });
const shape = (g: ReturnType<typeof groupByCause<ReturnType<typeof al>>>) => g.map((x) => [x.alarm.id, x.caused.map((c) => c.id)]);

describe("groupByCause", () => {
  it("puts each alarm under the one that caused it, in the list's order", () => {
    expect(shape(groupByCause([al("codec", "port"), al("fan"), al("port"), al("display", "port")]))).toEqual([["fan", []], ["port", ["codec", "display"]]]);
  });

  it("keeps an alarm whose cause is not in the list where it was, as its own", () => {
    expect(shape(groupByCause([al("codec", "port"), al("fan"), al("mic", "")]))).toEqual([["codec", []], ["fan", []], ["mic", []]]);
  });

  it("keeps an alarm whose cause the reader may not open as its own: that cause has no id", () => {
    const hidden = { id: "codec", caused: true, root: { id: undefined as string | undefined, component: "pdu-1", component_label: "Main PDU" }, clearedAt: undefined };
    expect(groupByCause([hidden, al("fan")]).map((x) => [x.alarm.id, x.caused.map((c) => c.id)])).toEqual([["codec", []], ["fan", []]]);
  });

  it("puts those after the rest when asked", () => {
    expect(shape(groupByCause([al("codec", "port"), al("fan"), al("belt", "fan")], "last"))).toEqual([["fan", ["belt"]], ["codec", []]]);
  });

  it("gathers a chain under its first cause", () => {
    expect(shape(groupByCause([al("c", "b"), al("a"), al("b", "a")]))).toEqual([["a", ["c", "b"]]]);
  });

  it("never folds an open alarm under one that cleared", () => {
    const at = "2026-08-15T14:00:00Z";
    expect(shape(groupByCause([al("port", undefined, at), al("codec", "port"), al("fan", "port", at)]))).toEqual([["port", ["fan"]], ["codec", []]]);
  });

  it.each([
    ["two that name each other", [al("a", "b"), al("b", "a")]],
    ["one that names itself", [al("a", "a")]],
    ["a loop with one hanging off it", [al("x", "a"), al("a", "b"), al("b", "a")]],
  ])("never loses an alarm: %s", (_, list) => {
    const g = groupByCause(list);
    expect(g.flatMap((x) => [x.alarm.id, ...x.caused.map((c) => c.id)]).sort()).toEqual(list.map((a) => a.id).sort());
  });
});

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

  it("says upstream when no root is named", () => {
    expect(healthRoot(sys({ cause: "impacted" }))).toEqual({ lead: "impacted by", kind: "words", name: "an upstream outage" });
  });

  it("names a root the reader may not open as plain words: its component, with no link", () => {
    const hidden = { component: "switch-1", component_label: "Core Switch" };
    expect(healthRoot(sys({ cause: "impacted", root_alarm: hidden }))).toEqual({ lead: "impacted by", kind: "words", name: "Core Switch" });
    expect(healthRoot(sys({ cause: "own", root_alarm: hidden }))).toEqual({ lead: "caused by", kind: "words", name: "Core Switch" });
  });

  it("names no cause on a component's own report: its root is its own alarm", () => {
    expect(healthRoot(sys({ owner_kind: "component", cause: "own", root_alarm: sw }))).toBeNull();
  });
});
