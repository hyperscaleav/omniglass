import { describe, expect, it } from "vitest";
import { cursorText, snapCursor, stepCursor, laneTransitions } from "./plot_cursor";

// The value drawer's cursor (#3095): it snaps to a metric's samples and to a
// property's transitions, names the transition it lands on, and steps transition by
// transition or sample by sample from the keyboard.

const T0 = new Date(2026, 11, 3, 17, 0, 0).getTime();
const S = 1000;

describe("laneTransitions", () => {
  const lanes = [
    { label: "Outlet 4", spans: [{ value: "off", from: T0, to: T0 + 60 * S }, { value: "on", from: T0 + 60 * S, to: T0 + 120 * S }] },
    { label: "Outlet 1", spans: [{ value: "on", from: T0, to: T0 + 30 * S }, { value: "off", from: T0 + 30 * S, to: T0 + 120 * S }] },
  ];

  it("names each change by its lane in a swimlane plot, oldest first", () => {
    expect(laneTransitions(lanes, true)).toEqual([
      { t: T0 + 30 * S, text: "Outlet 1: on → off" },
      { t: T0 + 60 * S, text: "Outlet 4: off → on" },
    ]);
  });

  it("names a lone property's change by its values alone", () => {
    expect(laneTransitions([lanes[0]], false)).toEqual([{ t: T0 + 60 * S, text: "off → on" }]);
  });

  it("counts a first observation inside the range as no transition", () => {
    expect(laneTransitions([{ label: "x", spans: [{ value: "on", from: T0 + 5 * S, to: T0 + 9 * S }] }], false)).toEqual([]);
  });
});

describe("snapCursor", () => {
  const ts = [T0, T0 + 10 * S, T0 + 20 * S];

  it("lands on the nearest sample, however far", () => {
    expect(snapCursor(ts, T0 + 14 * S)).toBe(T0 + 10 * S);
    expect(snapCursor(ts, T0 + 99 * S)).toBe(T0 + 20 * S);
  });

  it("lands on a transition only within reach, else stays where the pointer is", () => {
    expect(snapCursor(ts, T0 + 11 * S, 2 * S)).toBe(T0 + 10 * S);
    expect(snapCursor(ts, T0 + 15 * S, 2 * S)).toBe(T0 + 15 * S);
  });

  it("stays put with nothing to snap to", () => {
    expect(snapCursor([], T0 + 3 * S)).toBe(T0 + 3 * S);
  });
});

describe("stepCursor", () => {
  const ts = [T0 + 10 * S, T0 + 20 * S, T0 + 30 * S];
  const from = T0;
  const to = T0 + 40 * S;

  it("steps to the next and the previous target", () => {
    expect(stepCursor(ts, T0 + 10 * S, "ArrowRight", from, to)).toBe(T0 + 20 * S);
    expect(stepCursor(ts, T0 + 20 * S, "ArrowLeft", from, to)).toBe(T0 + 10 * S);
  });

  it("starts from the ends with no cursor set", () => {
    expect(stepCursor(ts, undefined, "ArrowRight", from, to)).toBe(T0 + 10 * S);
    expect(stepCursor(ts, undefined, "ArrowLeft", from, to)).toBe(T0 + 30 * S);
  });

  it("holds at the last target rather than running off", () => {
    expect(stepCursor(ts, T0 + 30 * S, "ArrowRight", from, to)).toBe(T0 + 30 * S);
  });

  it("jumps to the range's ends on Home and End", () => {
    expect(stepCursor(ts, T0 + 20 * S, "Home", from, to)).toBe(from);
    expect(stepCursor(ts, T0 + 20 * S, "End", from, to)).toBe(to);
  });

  it("ignores any other key", () => {
    expect(stepCursor(ts, T0, "a", from, to)).toBeUndefined();
  });
});

describe("cursorText", () => {
  it("says the exact time, and the transition it sits on", () => {
    const text = cursorText(T0 + 60 * S + 42 * S, { t: 0, text: "Outlet 4: off → on" });
    expect(text).toMatch(/0?5:01:42 PM|17:01:42/);
    expect(text).toMatch(/ · Outlet 4: off → on$/);
    expect(cursorText(T0)).not.toContain("·");
  });
});
