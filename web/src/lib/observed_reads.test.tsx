import { afterEach, describe, expect, it, vi } from "vitest";
import { render } from "../testing/render";
import { ViewHub } from "./live";
import { systemGlanceLive } from "./glance";
import { systemPropertiesLive } from "./owner_properties";
import { useRead } from "./read";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// #4433: a system's values show when each was last observed, and an unchanged
// one moves no topic. The reads that show them ask the stream for the checks too.
describe.each([
  ["a system's properties read", systemPropertiesLive],
  ["a system's At a glance read", systemGlanceLive],
])("%s", (_, read) => {
  it("follows the checks of its system", async () => {
    vi.stubGlobal("fetch", async () => new Response("{}", { status: 200, headers: { "content-type": "application/json" } }));
    const watch = vi.spyOn(ViewHub.prototype, "watch");
    function Probe() {
      const q = useRead(read, () => ["mr-1"] as const);
      return <p>{String(!!q.data)}</p>;
    }
    render(() => <Probe />);
    await vi.waitFor(() => expect(watch).toHaveBeenCalled());
    const [topics, listener] = watch.mock.calls[0]!;
    expect(topics).toEqual(["system:mr-1"]);
    expect(listener.observed).toBeTypeOf("function");
  });
});
