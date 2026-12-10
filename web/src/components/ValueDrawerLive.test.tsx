import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "../testing/render";
import ValueDrawer from "./ValueDrawer";
import { type Me } from "../lib/auth";
import { DEFAULT_RANGE } from "../lib/time_range";
import { keyRows, type TelemetryItem } from "../lib/telemetry";
import { serve, type Req } from "../testing/server";
import { historyTime } from "../lib/value_drawer";
import { freezeClock, FROZEN_NOW } from "../testing/clock";

// A topic notice on an open metric drawer reads one page, not the whole range
// again (#3111): the older pages stay held and the newest page merges in.

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

const root: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
// The clock stands still (#3499), so every age below is exact.
freezeClock();
const NOW = FROZEN_NOW;
const cpu: TelemetryItem = {
  id: "cpu@", key: "cpu-utilization", label: "CPU Utilization", lane: "metric", instance: "", value: 0.2, presence: "live", isDefault: false, unit: "ratio",
  observed: { at: new Date(NOW - 5000).toISOString(), exact: true },
};
const pt = (minAgo: number) => ({ ts: new Date(NOW - minAgo * 60_000).toISOString(), value: 0.1, provenance: "observed" });

describe("the drawer's live metric read", () => {
  it("walks the range once, then a notice issues exactly one request and appends without duplicates", async () => {
    const calls: URL[] = [];
    // The stream the page follows its topic on: the test writes the notice into it.
    let stream: ReadableStreamDefaultController<Uint8Array> | undefined;
    const server = serve({
      "/auth/me": root,
      "/views:watch": () => new Response(new ReadableStream<Uint8Array>({ start: (c) => (stream = c) }), { status: 200, headers: { "content-type": "text/event-stream" } }),
      "/components/{name}/metrics/{metric}/samples": (req: Req) => {
        calls.push(new URL(`http://x/?${req.query}`));
        const first = calls.length <= 2;
        return !first
          ? { samples: [pt(0), pt(10), pt(11), pt(20)] }
          : req.query.get("cursor")
            ? { samples: [pt(20), pt(30)] }
            : { samples: [pt(10), pt(11)], next_cursor: "c1" };
      },
    });
    const row = keyRows([cpu])[0];
    window.history.pushState({}, "", "/web/components/c-pdu");
    render(
      () => (
        <ValueDrawer
          target={{ row, focus: row.own }} owner="components" id="c-pdu" componentId="u" range={DEFAULT_RANGE} now={NOW}
          colorOf={() => 0} canAlarm={false} canViews open onClose={() => {}} onFocus={() => {}} onTimeline={() => {}}
        />
      ),
      { base: "/web" },
    );
    await waitFor(() => expect(calls).toHaveLength(2));
    await screen.findByRole("dialog");
    await server.settle();
    const notice = { topic: "component:c-pdu", kind: "component", id: "x", op: "update", v: 1 };
    await waitFor(() => expect(stream).toBeDefined());
    stream!.enqueue(new TextEncoder().encode(`id: b.2\nevent: changed\ndata: ${JSON.stringify(notice)}\n\n`));
    await waitFor(() => expect(calls).toHaveLength(3));
    expect(calls[2].searchParams.get("cursor")).toBeNull();
    expect(Date.parse(calls[2].searchParams.get("from")!)).toBe(Date.parse(pt(20).ts));
    // Newest first, each sample once.
    const times = () => screen.getAllByTestId("history-row").map((r) => r.querySelector("td")!.textContent);
    await waitFor(() => expect(times()).toEqual([0, 10, 11, 20, 30].map((m) => historyTime(NOW - m * 60_000, NOW))));
  });
});
