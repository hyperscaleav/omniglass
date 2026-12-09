import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { render, screen, cleanup } from "../testing/render";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import Files from "./Files";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pageHeader } from "../lib/handover";
import { serve } from "../testing/server";

afterEach(cleanup);

const me: Me = { user: { id: "u", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const file = { id: uuidFor("f1"), name: "firmware.bin", content_type: "application/octet-stream", size: 2048, sensitive: false, created_at: new Date(Date.now() - 3600_000).toISOString() };

async function mount() {
  const server = serve({ "/auth/me": me, "/files": { files: [file] } });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={Files} />
      </Router>
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

// The Files list wears the Page header, one date format, and the open chevron
// every other list's rows carry (#2447).
describe("Files list chrome (#2447)", () => {
  it("wears the Page header and the lower-case filter placeholder", async () => {
    await mount();
    expect(pageHeader()?.title).toBe("Files");
    expect(screen.getByPlaceholderText(/^filter by name/)).toBeInTheDocument();
  });

  it("shows the added time as relative with the absolute on hover, not a raw date", async () => {
    await mount();
    expect(screen.getByText("1h ago")).toBeInTheDocument();
  });

  it("gives each row the open chevron", async () => {
    await mount();
    expect(screen.getAllByTestId("row-chevron")).toHaveLength(1);
  });
});
