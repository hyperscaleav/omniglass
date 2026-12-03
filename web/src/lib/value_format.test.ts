import { describe, it, expect } from "vitest";
import { displayUnit, formatValue, valueWords, ratioTickLabels } from "./value_format";

describe("displayUnit", () => {
  it("shows a ratio as a percent and any other unit as it is", () => {
    expect(displayUnit("ratio")).toBe("%");
    expect(displayUnit(" ratio ")).toBe("%");
    expect(displayUnit("ms")).toBe("ms");
    expect(displayUnit("")).toBeUndefined();
    expect(displayUnit(undefined)).toBeUndefined();
  });
});

describe("formatValue", () => {
  it("reads a ratio as a percent: one decimal under 10%, none at or above", () => {
    expect(formatValue(0.04, "ratio")).toEqual({ text: "4", unit: "%" });
    expect(formatValue(0.045, "ratio")).toEqual({ text: "4.5", unit: "%" });
    expect(formatValue(0.0999, "ratio")).toEqual({ text: "10", unit: "%" });
    expect(formatValue(0.1, "ratio")).toEqual({ text: "10", unit: "%" });
    expect(formatValue(1 / 3, "ratio")).toEqual({ text: "33", unit: "%" });
    expect(formatValue(1, "ratio")).toEqual({ text: "100", unit: "%" });
    expect(formatValue(0, "ratio")).toEqual({ text: "0", unit: "%" });
  });

  // Under 1% a ratio keeps two significant figures, as platform health's loss
  // always read: one decimal would read 0.06% as 0.1% and 0.123% as 0.1%.
  it("keeps two significant figures under 1%", () => {
    expect(formatValue(0.0006, "ratio").text).toBe("0.06");
    expect(formatValue(0.00123, "ratio").text).toBe("0.12");
    expect(formatValue(0.0049, "ratio").text).toBe("0.49");
    expect(formatValue(0.0123, "ratio").text).toBe("1.2");
  });

  it("never rounds a small nonzero ratio to a healthy 0", () => {
    expect(formatValue(0.0002, "ratio").text).toBe("0.02");
    expect(formatValue(0.000012, "ratio").text).toBe("0.0012");
  });

  it("keeps a negative ratio's sign", () => {
    expect(formatValue(-0.04, "ratio")).toEqual({ text: "-4", unit: "%" });
  });

  it("renders a non-ratio value unchanged", () => {
    expect(formatValue(0.1527895, "ms")).toEqual({ text: "0.15", unit: "ms" });
    expect(formatValue(42, "dB")).toEqual({ text: "42", unit: "dB" });
    expect(formatValue(7, undefined)).toEqual({ text: "7", unit: undefined });
  });

  it("shows a non-number as it came, even under a ratio unit", () => {
    expect(formatValue("up", "ratio")).toEqual({ text: "up", unit: "ratio" });
  });
});

describe("valueWords", () => {
  it("joins a percent without a space and any other unit after one", () => {
    expect(valueWords(0.04, "ratio")).toBe("4%");
    expect(valueWords(0.5, "ms")).toBe("0.5 ms");
    expect(valueWords(3)).toBe("3");
  });
});

describe("ratioTickLabels", () => {
  it("labels axis ticks as percents, adding decimals until they differ", () => {
    expect(ratioTickLabels([0, 0.5, 1])).toEqual(["0", "50", "100"]);
    expect(ratioTickLabels([0, 0.0005, 0.001])).toEqual(["0.00", "0.05", "0.10"]);
  });
});
