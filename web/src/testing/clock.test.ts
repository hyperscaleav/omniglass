import { describe, it, expect } from "vitest";
import { ago, freezeClock, FROZEN_NOW } from "./clock";

describe("freezeClock", () => {
  freezeClock();

  it("holds Date at the frozen now however long the test takes", async () => {
    expect(Date.now()).toBe(FROZEN_NOW);
    await new Promise((r) => setTimeout(r, 30));
    expect(Date.now()).toBe(FROZEN_NOW);
    expect(new Date().getTime()).toBe(FROZEN_NOW);
  });

  it("leaves timers real, so a wait still finishes", async () => {
    const t0 = performance.now();
    await new Promise((r) => setTimeout(r, 20));
    expect(performance.now() - t0).toBeGreaterThanOrEqual(15);
  });

  it("ago() stamps a time that many ms before the frozen now", () => {
    expect(Date.now() - Date.parse(ago(134_000))).toBe(134_000);
    expect(ago(0)).toBe("2026-12-09T12:00:00.000Z");
  });
});
