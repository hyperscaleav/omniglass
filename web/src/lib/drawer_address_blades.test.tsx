import { it, expect } from "vitest";
import { render, flush, waitFor } from "../testing/render";
import { createBladeController } from "./blades";
import { useDrawerAddress } from "./drawer_address";

// The address re-roots the blade stack with a close and a push in one step
// (#3957). Before the controller's calls saw each other, the push put the old
// root back and the address snapped back to the row it had left.
it("an address that moves to another row re-roots the stack on that row", async () => {
  const blades = createBladeController();
  let addr!: ReturnType<typeof useDrawerAddress>;
  render(() => {
    addr = useDrawerAddress({ exists: () => true, blades, rootRef: (id) => ({ kind: "k", id }) });
    return <p>list</p>;
  });
  addr.open("a");
  await waitFor(() => expect(blades.stack().map((r) => r.id)).toEqual(["a"]));
  addr.open("b");
  await waitFor(() => expect(addr.address()).toBe("b"));
  await waitFor(() => expect(blades.stack().map((r) => r.id)).toEqual(["b"]));
  flush();
  expect(addr.address()).toBe("b");
});
