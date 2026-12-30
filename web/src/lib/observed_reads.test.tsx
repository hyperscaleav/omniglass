import { afterEach, describe, expect, it, vi } from "vitest";
import { render } from "../testing/render";
import { ViewHub } from "./live";
import { systemPropertiesLive } from "./owner_properties";
import { useRead } from "./read";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

// #4433: a system's values show when each was last observed, and an unchanged
// one moves no topic. The read asks the stream for the checks too.
describe("a system's properties read", () => {
  it("follows the checks of its system", async () => {
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ properties: [] }), { status: 200, headers: { "content-type": "application/json" } }));
    const watch = vi.spyOn(ViewHub.prototype, "watch");
    function Probe() {
      const q = useRead(systemPropertiesLive, () => ["mr-1"] as const);
      return <p>{q.data?.length}</p>;
    }
    render(() => <Probe />);
    await vi.waitFor(() => expect(watch).toHaveBeenCalled());
    const [topics, listener] = watch.mock.calls[0]!;
    expect(topics).toEqual(["system:mr-1"]);
    expect(listener.observed).toBeTypeOf("function");
  });
});
