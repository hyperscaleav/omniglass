import { describe, expect, it } from "vitest";
import { metricCardOptions, thresholdFor } from "./widget_options";

describe("metricCardOptions", () => {
  it("reads nothing from a widget with no options, and drops what it cannot read", () => {
    expect(metricCardOptions(undefined)).toEqual({ sparkline: false, thresholds: [] });
    expect(metricCardOptions({ sparkline: "yes", thresholds: "80" })).toEqual({ sparkline: false, thresholds: [] });
    expect(metricCardOptions({ sparkline: true, thresholds: [null, { value: "80", tone: "error" }, { value: 80, tone: "pink" }, { value: 80, tone: "warning", when: "sideways" }, { value: 80, tone: "warning" }] })).toEqual({
      sparkline: true,
      thresholds: [{ value: 80, tone: "warning", when: "above" }],
    });
  });
});

describe("thresholdFor", () => {
  const t = metricCardOptions({ thresholds: [{ value: 80, tone: "warning" }, { value: 90, tone: "error" }, { value: 10, tone: "warning", when: "below" }] }).thresholds;
  it("answers the worst threshold the value is past, or none", () => {
    expect(thresholdFor(50, t)).toBeUndefined();
    expect(thresholdFor(80, t)).toBeUndefined();
    expect(thresholdFor(85, t)?.tone).toBe("warning");
    expect(thresholdFor(95, t)?.tone).toBe("error");
    expect(thresholdFor(5, t)?.when).toBe("below");
    expect(thresholdFor(undefined, t)).toBeUndefined();
  });
});
