import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { createStarredKeys } from "./driver_stars";
import { uuidFor } from "./testids";

// createStarredKeys reads the driver catalog for a component's running drivers
// (#3161); a caller without driver:read reads nothing and sees no error.
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function stub(permissions: string[]) {
  const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200, headers: { "content-type": "application/json" } });
  const fetch = vi.fn(async (input: RequestInfo | URL) => {
    const req = input instanceof Request ? input : new Request(String(input));
    const path = new URL(req.url).pathname.replace(/^\/api\/v1/, "");
    if (path === "/auth/me") return json({ username: "dev", permissions });
    if (path === "/drivers")
      return json({
        drivers: [
          { id: uuidFor("codec"), name: "codec", label: "Codec", namespace: "builtin", official: true, stars: [{ key: "call-state", lane: "property", namespace: "builtin" }] },
          { id: uuidFor("display"), name: "display", label: "Display", namespace: "builtin", official: true, stars: [{ key: "power-state", lane: "property", namespace: "builtin" }] },
        ],
      });
    return json({});
  });
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

function Probe(props: { running: string[] }) {
  const starred = createStarredKeys(() => props.running);
  return <output data-testid="starred">{starred().map((s) => s.key).join(",")}</output>;
}

function mount(running: string[]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(() => (
    <QueryClientProvider client={qc}>
      <Probe running={running} />
    </QueryClientProvider>
  ));
}

describe("createStarredKeys", () => {
  it("joins the running drivers' stars from the catalog read", async () => {
    stub(["*:read"]);
    mount([uuidFor("display"), uuidFor("codec")]);
    await waitFor(() => expect(screen.getByTestId("starred").textContent).toBe("power-state,call-state"));
  });

  it("reads nothing for a caller without driver:read", async () => {
    const fetch = stub(["component:read"]);
    mount([uuidFor("codec")]);
    await waitFor(() => expect(fetch.mock.calls.some(([i]) => String(i instanceof Request ? i.url : i).includes("/auth/me"))).toBe(true));
    await new Promise((r) => setTimeout(r, 50));
    expect(fetch.mock.calls.some(([i]) => String(i instanceof Request ? i.url : i).endsWith("/drivers"))).toBe(false);
    expect(screen.getByTestId("starred").textContent).toBe("");
  });
});
