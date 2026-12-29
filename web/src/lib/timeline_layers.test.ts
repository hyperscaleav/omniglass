import { describe, expect, it } from "vitest";
import { sampleReach } from "./timeline_layers";

describe("sampleReach", () => {
  it("reaches as far as the samples are apart, when that is more than a step", () => {
    expect(sampleReach([0, 30_000, 60_000, 90_000], 8000)).toBe(30_000);
  });

  it("is not widened by one long hole", () => {
    expect(sampleReach([0, 30_000, 60_000, 600_000], 8000)).toBe(30_000);
  });

  it("is a step for one sample or none", () => {
    expect(sampleReach([], 8000)).toBe(8000);
    expect(sampleReach([5], 8000)).toBe(8000);
  });
});
