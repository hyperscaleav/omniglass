import { test, expect } from "@playwright/test";
import { normalizeStep } from "./shotsteps.mjs";

// A shot's declared steps (`hide`, `expect-count`, and the rest) are checked when
// the capture reads them, not when it runs them (#2707, #3098). The `fleet-history`
// shot that once pinned a lab-timed list with them now masks the Timeline whole,
// so what is left to test here is the grammar: a step names a known action and
// what it needs. No server needed.
test.describe("a shot's steps", () => {
  test("name a known action and what it needs", () => {
    expect(() => normalizeStep({ action: "scroll", selector: "x" })).toThrow("action must be one of");
    expect(() => normalizeStep({ action: "hide" })).toThrow("hide needs a selector");
    expect(() => normalizeStep({ action: "expect-count", selector: "x" })).toThrow("whole-number count");
    expect(normalizeStep({ action: "expect-count", selector: "x", count: 0 }).count).toBe(0);
  });
});
