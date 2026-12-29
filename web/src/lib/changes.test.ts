import { describe, expect, it } from "vitest";
import { changedFields, hasChanges } from "./changes";

describe("changedFields", () => {
  const opened = { label: "Old", stem: "av", applies_to: ["system"], reduce: { expr: "a" }, rank: 2 as number | null };

  it("is empty for a form nobody touched", () => {
    const out = changedFields(opened, { ...opened, applies_to: ["system"], reduce: { expr: "a" } });
    expect(out).toEqual({});
    expect(hasChanges(out)).toBe(false);
  });

  it("keeps only what changed", () => {
    expect(changedFields(opened, { ...opened, label: "New" })).toEqual({ label: "New" });
  });

  it("keeps a cleared field, in the empty form the server clears on", () => {
    expect(changedFields(opened, { ...opened, stem: "", applies_to: [], rank: null })).toEqual({ stem: "", applies_to: [], rank: null });
  });

  it("compares lists and objects by value, whatever the key order", () => {
    expect(changedFields({ m: { a: 1, b: 2 } }, { m: { b: 2, a: 1 } })).toEqual({});
    expect(changedFields({ l: ["a", "b"] }, { l: ["b", "a"] })).toEqual({ l: ["b", "a"] });
  });

  it("tells false and zero from empty", () => {
    expect(changedFields<{ on: boolean; n: number | null }>({ on: true, n: null }, { on: false, n: 0 })).toEqual({ on: false, n: 0 });
  });

  it("leaves out a field the form does not state", () => {
    expect(changedFields<{ window?: number }>({ window: 5 }, { window: undefined })).toEqual({});
  });
});
