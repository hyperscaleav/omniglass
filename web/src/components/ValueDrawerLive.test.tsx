import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@solidjs/testing-library";
import { Route, Router } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import ValueDrawer from "./ValueDrawer";
import { ME_KEY, type Me } from "../lib/auth";
import { DEFAULT_RANGE } from "../lib/time_range";
import { keyRows, type TelemetryItem } from "../lib/telemetry";

// A topic notice on an open metric drawer reads one page, not the whole range
// again (#3111): the older pages stay held and the newest page merges in.

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const root: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const NOW = Date.now();
const cpu: TelemetryItem = {
  id: "cpu@", key: "cpu-utilization", label: "CPU Utilization", lane: "metric", instance: "", value: 0.2, presence: "live", isDefault: false, unit: "ratio",
  observed: { at: new Date(NOW - 5000).toISOString(), exact: true },
};
const pt = (minAgo: number) => ({ ts: new Date(NOW - minAgo * 60_000).toISOString(), value: 0.1, provenance: "observed" });

describe("the drawer's live metric read", () => {
  it("walks the range once, then a notice issues exactly one request and appends without duplicates", async () => {
    const calls: URL[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const u = new URL((input as Request).url);
      if (!u.pathname.endsWith("/samples")) return new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } });
      calls.push(u);
      const first = calls.length <= 2;
      const body = !first
        ? { samples: [pt(0), pt(10), pt(11), pt(20)] }
        : u.searchParams.get("cursor")
          ? { samples: [pt(20), pt(30)] }
          : { samples: [pt(10), pt(11)], next_cursor: "c1" };
      return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    });
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
    qc.setQueryData([...ME_KEY], root);
    const row = keyRows([cpu])[0];
    window.history.pushState({}, "", "/web/components/c-pdu");
    render(() => (
      <QueryClientProvider client={qc}>
        <Router base="/web">
          <Route
            path="/components/:id"
            component={() => (
              <ValueDrawer
                target={{ row, focus: row.own }} owner="components" id="c-pdu" componentId="u" range={DEFAULT_RANGE} now={NOW}
                colorOf={() => 0} canAlarm={false} canViews open onClose={() => {}} onFocus={() => {}} onTimeline={() => {}}
              />
            )}
          />
        </Router>
      </QueryClientProvider>
    ));
    await waitFor(() => expect(calls).toHaveLength(2));
    await screen.findByRole("dialog");
    await qc.invalidateQueries({ queryKey: ["value-drawer"] });
    await waitFor(() => expect(calls).toHaveLength(3));
    expect(calls[2].searchParams.get("cursor")).toBeNull();
    expect(Date.parse(calls[2].searchParams.get("from")!)).toBe(Date.parse(pt(20).ts));
    const data = qc.getQueriesData<{ points: Map<string, { t: number }[]> }>({ queryKey: ["value-drawer"] })[0][1]!;
    expect(data.points.get("")!.map((x) => x.t)).toEqual([30, 20, 11, 10, 0].map((m) => NOW - m * 60_000));
  });
});
