import { describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/solid-query";
import { commandsOverKey, commandsOverPrefix } from "./timeline_reads";

describe("commandsOverPrefix", () => {
  it("invalidates every window of one component's commands lane and no other", async () => {
    const qc = new QueryClient();
    qc.setQueryData(commandsOverKey("c1", 1, 2), { commands: [], more: false });
    qc.setQueryData(commandsOverKey("c1", 3, 4), { commands: [], more: false });
    qc.setQueryData(commandsOverKey("c2", 1, 2), { commands: [], more: false });
    await qc.invalidateQueries({ queryKey: commandsOverPrefix("c1") });
    expect(qc.getQueryState(commandsOverKey("c1", 1, 2))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(commandsOverKey("c1", 3, 4))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(commandsOverKey("c2", 1, 2))?.isInvalidated).toBe(false);
  });
});
