import { afterEach, beforeEach, vi } from "vitest";

// A clock that stands still, for a test that checks an age ("2m 14s ago"). On a
// busy machine a render can take seconds, so an age read from the real clock
// drifts and the test has to accept a range. Here the age is exact. Only Date
// is frozen: timers stay real, so waitFor, polling and debounces still run.
//
// Call freezeClock() inside a describe (or at the top of a file). Build the
// fixtures with ago() and not with Date.now(): a fixture made at import time
// would be stamped by the real clock, before the freeze begins.

/** The frozen "now": 2026-12-09 12:00:00 UTC. */
export const FROZEN_NOW = Date.UTC(2026, 11, 9, 12, 0, 0);

/** An ISO timestamp `ms` milliseconds before the frozen now (after it, if negative). */
export const ago = (ms: number): string => new Date(FROZEN_NOW - ms).toISOString();

/** Freeze Date at FROZEN_NOW for each test in the enclosing describe, and thaw it after. */
export function freezeClock(): void {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(FROZEN_NOW);
  });
  afterEach(() => {
    vi.useRealTimers();
  });
}
