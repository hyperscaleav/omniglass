import { describe, it, expect, vi } from "vitest";
import { render, fireEvent, waitFor } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ReachabilityPanel from "./ReachabilityPanel";
import { type Reachability } from "../lib/reachability";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import * as secrets from "../lib/secrets";
import { tipOf } from "../test-tip";

// A webhook endpoint (#1024) is a push endpoint: nothing is dialed, so its row
// carries no ladder and no health. It reads last heard, its scheme (or
// unsigned), and what its scheme refused; expanded, the URL a sender posts to,
// its token masked, revealed and copied only under secret:reveal.
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();

function hook(over: Partial<NonNullable<Reachability["endpoints"][number]["webhook"]>> = {}): Reachability {
  return {
    component: "ucc-1",
    endpoints: [{
      id: "ep-1", endpoint: "webhook", transport: "webhook", label: "Meeting webhooks",
      last_seen: ago(90_000), reachability: null, layers: [], history: [],
      webhook: { path: "/webhooks/••••••••", scheme: "hmac", signed: true, secret: "c-1/webhook-token", ...over },
    }],
  };
}

async function mount(data: Reachability, permissions: string[]) {
  const me = { user: { id: "p", kind: "person" }, permissions, grants: [] } as Me;
  const server = serve({ "/auth/me": me, "/components/{name}/reachability": data });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <ReachabilityPanel name={data.component} />
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("a webhook endpoint's row", async () => {
  it("reads last heard and its scheme, never a health or a ladder", async () => {
    const { getByText, queryByText } = await mount(hook(), []);
    expect(getByText(/last heard/).textContent).toMatch(/1m|90s|2m/);
    expect(getByText("hmac")).toBeTruthy();
    expect(getByText("push")).toBeTruthy();
    for (const word of ["responding", "down", "stale", "unknown"]) expect(queryByText(word)).toBeNull();
  });

  it("marks an unsigned endpoint and counts its refusals", async () => {
    const { getByText } = await mount(hook({ scheme: "none", signed: false, refused: { count: 3, at: ago(5_000), reason: "signature mismatch", source: "203.0.113.9" } }), []);
    expect(getByText("unsigned")).toBeTruthy();
    const refused = getByText("3 refused");
    expect(await tipOf(refused)).toContain("signature mismatch");
    expect(await tipOf(refused)).toContain("203.0.113.9");
  });

  it("never heard reads so, not down", async () => {
    const data = hook();
    data.endpoints[0].last_seen = undefined;
    const { getByText } = await mount(data, []);
    expect(getByText("never heard")).toBeTruthy();
  });

  it("reveals the URL under secret:reveal", async () => {
    const reveal = vi.spyOn(secrets, "revealSecret").mockResolvedValue({ token: "TOKEN22CHARSxxxxxxxxxx" });
    const { getByText, getByRole } = await mount(hook(), ["secret:reveal"]);
    fireEvent.click(getByText("Meeting webhooks"));
    expect(getByText(/\/api\/v1\/webhooks\/•+/)).toBeTruthy();
    fireEvent.click(getByRole("button", { name: "Reveal" }));
    await waitFor(() => expect(getByText(/\/api\/v1\/webhooks\/TOKEN22CHARSxxxxxxxxxx/)).toBeTruthy());
    expect(reveal).toHaveBeenCalledWith("c-1/webhook-token");
    reveal.mockRestore();
  });

  it("keeps the token masked without secret:reveal, naming the permission", async () => {
    const { getByText, queryByRole } = await mount(hook(), []);
    fireEvent.click(getByText("Meeting webhooks"));
    expect(queryByRole("button", { name: "Reveal" })).toBeNull();
    expect(getByText(/Requires secret:reveal/)).toBeTruthy();
  });
});
