import { describe, expect, it } from "vitest";
import { niceStep, niceTicks, timeStep, timeTickLabel, timeTicks } from "./axis";

// The value drawer's axes (#3095): a value axis on nice steps, a time axis on
// whole minutes, hours or days.

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

describe("niceStep", () => {
  it("rounds a raw step up the 1, 2, 2.5, 5, 10 ladder", () => {
    expect(niceStep(0.3, 4)).toBeCloseTo(0.1);
    expect(niceStep(100, 4)).toBe(25);
    expect(niceStep(7, 4)).toBe(2);
    expect(niceStep(900, 4)).toBe(250);
  });

  it("falls back to one on a span with no size", () => {
    expect(niceStep(0, 4)).toBe(1);
    expect(niceStep(Number.NaN, 4)).toBe(1);
  });
});

describe("niceTicks", () => {
  it("reads 0, 10%, 20%, 30% for a ratio from 9.6% to 30.4%, never the raw ends", () => {
    expect(niceTicks(0.096, 0.304, 4)).toEqual([0, 0.1, 0.2, 0.3, 0.4]);
  });

  it("covers the data's range with exact steps", () => {
    const t = niceTicks(12, 87, 4);
    expect(t[0]).toBeLessThanOrEqual(12);
    expect(t.at(-1)).toBeGreaterThanOrEqual(87);
    expect(t).toEqual([0, 20, 40, 60, 80, 100]);
  });

  it("pads a flat series so its line sits mid-axis", () => {
    const t = niceTicks(1000, 1000, 4);
    expect(t[0]).toBeLessThan(1000);
    expect(t.at(-1)).toBeGreaterThan(1000);
  });

  it("never runs a non-negative series below zero: a flat zero count reads 0 up", () => {
    expect(niceTicks(0, 0, 4)).toEqual([0, 0.25, 0.5, 0.75, 1]);
    expect(niceTicks(0.5, 0.5, 4)[0]).toBeGreaterThanOrEqual(0);
  });

  it("gives nothing for a value that is not a number", () => {
    expect(niceTicks(Number.NaN, 1)).toEqual([]);
  });
});

describe("timeTicks", () => {
  // A local hour boundary, so the expectations hold in any time zone.
  const base = new Date(2026, 11, 3, 17, 0, 0).getTime();

  it("steps an hour's window in whole ten minutes, aligned to the clock", () => {
    const t = timeTicks(base + 3 * MIN, base + HOUR + 3 * MIN, 6);
    expect(timeStep(base, base + HOUR, 6)).toBe(10 * MIN);
    expect(t[0]).toBe(base + 10 * MIN);
    expect(t.every((x, i) => i === 0 || x - t[i - 1] === 10 * MIN)).toBe(true);
    expect(t.length).toBeLessThanOrEqual(6);
  });

  it("steps a day's window in whole hours", () => {
    const step = timeStep(base, base + DAY, 6);
    expect(step % HOUR).toBe(0);
    expect(timeTicks(base, base + DAY, 6).length).toBeLessThanOrEqual(6);
  });

  it("steps thirty days in whole days, at most the asked count", () => {
    const step = timeStep(base, base + 30 * DAY, 6);
    expect(step % DAY).toBe(0);
    expect(timeTicks(base, base + 30 * DAY, 6).length).toBeLessThanOrEqual(6);
  });

  it("gives nothing for an empty window", () => {
    expect(timeTicks(base, base, 6)).toEqual([]);
  });
});

describe("timeTickLabel", () => {
  it("says a time of day under a day's step, the day at a day's step", () => {
    const t = new Date(2026, 11, 3, 17, 0, 0).getTime();
    expect(timeTickLabel(t, 10 * MIN)).toMatch(/05:00|17:00/);
    expect(timeTickLabel(t, DAY)).toBe("Dec 3");
  });
});
