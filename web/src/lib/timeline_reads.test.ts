import { describe, expect, it, vi } from "vitest";
import { commandsOverPrefix, commandsOverQuery, logsOver } from "./timeline_reads";
import { runView } from "./binding";

vi.mock("./binding", () => ({
  runView: vi.fn(async (b: { kind: string }) => ({ logs: [{ entity: b.kind, message: `${b.kind} line` }] })),
}));

describe("logsOver", () => {
  // A line a service sent about a system is the system's own (#3772).
  it("reads a system's own lines beside its members'", async () => {
    const { logs } = await logsOver("systems", "s1", 0, 60_000, "warning");
    expect(logs.map((l) => l.message)).toEqual(["system line", "component line"]);
    expect(vi.mocked(runView).mock.calls.map(([b]) => [b.primitive, b.kind, b.severity])).toEqual([["log", "system", "warning"], ["log", "component", "warning"]]);
  });
});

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
