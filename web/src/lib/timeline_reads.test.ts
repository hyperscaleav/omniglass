import { describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/solid-query";
import { commandsOver, commandsOverKey, commandsOverPrefix } from "./timeline_reads";
import { serve } from "../testing/server";

describe("commandsOverPrefix", () => {
  it("invalidates every window of one component's commands lane and no other", async () => {
    const server = serve({ "/components/{name}/commands": { commands: [] } });
    const qc = new QueryClient();
    const read = (component: string, from: number, to: number) =>
      qc.fetchQuery({ queryKey: commandsOverKey(component, from, to), queryFn: () => commandsOver(component, from, to) });
    await read("c1", 1, 2);
    await read("c1", 3, 4);
    await read("c2", 1, 2);
    expect(server.calls).toHaveLength(3);
    await qc.invalidateQueries({ queryKey: commandsOverPrefix("c1") });
    expect(qc.getQueryState(commandsOverKey("c1", 1, 2))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(commandsOverKey("c1", 3, 4))?.isInvalidated).toBe(true);
    expect(qc.getQueryState(commandsOverKey("c2", 1, 2))?.isInvalidated).toBe(false);
  });
});
