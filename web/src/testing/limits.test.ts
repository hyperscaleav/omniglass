import { describe, it, expect } from "vitest";
import { getConfig } from "./render";
import { TEST_LIMIT_MS, WAIT_LIMIT_MS } from "./limits";

describe("test limits", () => {
  it("gives each wait WAIT_LIMIT_MS, not its 1 s default", () => {
    expect(getConfig().asyncUtilTimeout).toBe(WAIT_LIMIT_MS);
    expect(WAIT_LIMIT_MS).toBeGreaterThan(1_000);
  });

  it("lets a test run TEST_LIMIT_MS, longer than a wait", ({ task }) => {
    expect(task.timeout).toBe(TEST_LIMIT_MS);
    expect(TEST_LIMIT_MS).toBeGreaterThan(WAIT_LIMIT_MS);
  });
});
