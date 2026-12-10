import { describe, expect, it } from "vitest";
import { commandsOverPrefix, commandsOverQuery } from "./timeline_reads";

describe("commandsOverPrefix", () => {
  it("reaches every window of one component's commands lane and no other", () => {
    const reaches = (component: string, from: number, to: number) => commandsOverQuery.keyFor(component, from, to).startsWith(commandsOverPrefix("c1"));
    expect(reaches("c1", 1, 2)).toBe(true);
    expect(reaches("c1", 3, 4)).toBe(true);
    expect(reaches("c2", 1, 2)).toBe(false);
    // A component whose name starts with another's is not that one's lane.
    expect(reaches("c10", 1, 2)).toBe(false);
  });
});
