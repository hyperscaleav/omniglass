import { describe, it, expect } from "vitest";
import { groupByCause } from "./caused";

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
