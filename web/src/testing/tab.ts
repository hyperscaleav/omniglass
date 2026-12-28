// What a tab switch does to a page on screen: it is hidden, then shown, and
// every read that follows the tab goes out again (lib/read.ts).
import { vi } from "vitest";
import type { Server } from "./server";

/** comeBack leaves the browser tab and returns to it, and waits for the reads that sends. */
export async function comeBack(server: Server): Promise<void> {
  let state: DocumentVisibilityState = "hidden";
  const vis = vi.spyOn(document, "visibilityState", "get").mockImplementation(() => state);
  try {
    document.dispatchEvent(new Event("visibilitychange"));
    state = "visible";
    const before = server.calls.length;
    document.dispatchEvent(new Event("visibilitychange"));
    await server.settle();
    // A page that read nothing would pass a test about reading again.
    if (server.calls.length === before) throw new Error("testing/tab: coming back to the tab read nothing");
  } finally {
    vis.mockRestore();
  }
}
