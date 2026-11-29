import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import InstanceTable from "./InstanceTable";
import { ME_KEY, type Me } from "../lib/auth";
import { answerConfirms, resetAnswers } from "../lib/confirm.testkit";
import { sparkLines, type ComponentKeyInstances, type SparkLine } from "../lib/component_instances";

// The instance table on a component's page (#2889, ADR-2877): one row per
// live instance in the order a reader counts them, each missing row dimmed
// with the sentence that says since when and when it ends, no ended row, and
// the end action for an operator alone, behind a confirm.
const now = Date.parse("2026-11-29T15:00:00Z");
const at = (m: number) => new Date(now + m * 60_000).toISOString();

const outlets: ComponentKeyInstances = {
  key: "outlet-state",
  lane: "property",
  label: "Outlet State",
  data_type: "string",
  table: true,
  static: false,
  tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 7 * 86400, read_at: at(-1) }], polls: [{ endpoint: "snmp", poll: "outlets" }],
  instances: [
    { instance: "1", value: "on", ts: at(-60), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", table_endpoint: "snmp", table_poll: "outlets", last_observed_at: at(-1) },
    { instance: "2", value: "off", ts: at(-60), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", table_endpoint: "snmp", table_poll: "outlets", last_observed_at: at(-1) },
    { instance: "4", value: "on", ts: at(-90), source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing", table_endpoint: "snmp", table_poll: "outlets",
      last_observed_at: at(-58), missing_since: at(-58), expiry_seconds: 7 * 86400, ends_at: new Date(Date.parse(at(-58)) + 7 * 86400_000).toISOString() },
  ],
};

const operator: Me = { user: { id: "op", kind: "person" }, permissions: [">"], grants: [] };

function mount(opts: { entry?: ComponentKeyInstances; canEnd?: boolean; onEnd?: (i: string) => Promise<unknown>; series?: Map<string, SparkLine> } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], operator);
  const onEnd = opts.onEnd ?? vi.fn(async () => {});
  const result = render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route
          path="*"
          component={() => (
            <InstanceTable
              entry={opts.entry ?? outlets}
              series={opts.series}
              componentId="pdu-1"
              seriesHours={24}
              seriesNow={now}
              now={now}
              canEnd={opts.canEnd ?? true}
              onEnd={onEnd}
            />
          )}
        />
      </Router>
    </QueryClientProvider>
  ));
  return { ...result, onEnd };
}

describe("InstanceTable", () => {
  afterEach(() => {
    resetAnswers();
    vi.restoreAllMocks();
  });

  it("lists one row per instance, live first, with its value and its sparkline", () => {
    // Outlet 1 flipped in the window; 2 and 4 held their state across it.
    const series = sparkLines([{ ts: at(-120), value: "off", instance: "1" }, { ts: at(-60), value: "on", instance: "1" }], "property", outlets.instances);
    const q = mount({ series });
    const rows = q.getAllByTestId(/^instance-row-/);
    expect(rows.map((r) => r.dataset.testid)).toEqual(["instance-row-1", "instance-row-2", "instance-row-4"]);
    expect(within(q.getByTestId("instance-row-2")).getByText("off")).toBeTruthy();
    expect(q.getByTestId("instances-count").textContent).toBe("2 live · 1 missing");
    // A row's series is the sparkline primitive, one per row.
    expect(q.getAllByTestId("sparkline").length).toBe(3);
  });

  it("dims a missing row and says since when and when it ends", () => {
    const q = mount();
    const row = q.getByTestId("instance-row-4");
    expect(row.dataset.presence).toBe("missing");
    expect(within(row).getByText("4").classList.contains("text-base-content/45")).toBe(true);
    expect(q.getByTestId("instance-row-1").dataset.presence).toBe("live");
    const words = q.getByTestId("instance-missing-4").textContent ?? "";
    expect(words).toMatch(/^Missing since .+\. Ends .+ \(7 days after last observed\) unless it returns\.$/);
    expect(q.queryByTestId("instance-missing-1")).toBeNull();
  });

  it("draws no ended row: the read leaves it out, and the table shows what it is given", () => {
    const q = mount({ entry: { ...outlets, instances: outlets.instances!.filter((i) => i.instance !== "4") } });
    expect(q.queryByTestId("instance-row-4")).toBeNull();
    expect(q.getByTestId("instances-count").textContent).toBe("2 live");
  });

  it("offers no end to a caller who may not update the component", () => {
    const q = mount({ canEnd: false });
    expect(q.queryByRole("button", { name: /^End instance/ })).toBeNull();
  });

  it("offers the end on a missing row alone, and ends it only once confirmed", async () => {
    const asked = answerConfirms(true);
    const q = mount();
    expect(within(q.getByTestId("instance-row-1")).queryByRole("button", { name: /^End/ })).toBeNull();
    fireEvent.click(q.getByRole("button", { name: "End instance 4" }));
    await waitFor(() => expect(q.onEnd).toHaveBeenCalledWith("4"));
    // :end ends the row on the component, every key its read emits (the
    // review of PR 2), so the confirm names the row, not this key alone.
    expect(asked).toHaveBeenCalledWith(expect.stringMatching(/^End instance 4\? Its row ends now instead of at its table's expiry .*: it leaves this table and every other one read from the same row/));
  });

  it("does not end the row when the confirm is cancelled", async () => {
    answerConfirms(false);
    const q = mount();
    fireEvent.click(q.getByRole("button", { name: "End instance 4" }));
    await Promise.resolve();
    expect(q.onEnd).not.toHaveBeenCalled();
  });

  // A value that is no table's row has no complete read to have seen it:
  // its time is when it last changed, said so (the review of #2889).
  it("says a value that is no table's row changed then, never that it was last observed then", () => {
    const probe: ComponentKeyInstances = {
      key: "endpoint-reachable", lane: "property", data_type: "string", table: false, static: false, tables: [], polls: [],
      instances: [{ instance: "snmp", value: "up", ts: at(-3 * 24 * 60), source: "snmp", sources: ["snmp"], endpoint: true, presence: "live" }],
    };
    const q = mount({ entry: probe });
    expect(q.getByTestId("instance-row-snmp").textContent).toContain("changed ");
    // A table's row keeps when a read last saw it.
    const rows = mount();
    expect(rows.getAllByTestId("instance-row-1")[0].textContent).not.toContain("changed");
  });

  // A metric lands every sample, so a static instance's time is when it was
  // last sampled, not when it changed (the review of PR 2).
  it("says a metric's static instance was sampled then, never that it changed", () => {
    const fans: ComponentKeyInstances = {
      key: "fan-speed", lane: "metric", data_type: "float", table: false, static: true, tables: [], polls: [{ endpoint: "http", poll: "fans" }],
      instances: [{ instance: "intake", value: 1200, ts: at(-1), source: "http", sources: ["http"], endpoint: false, presence: "live" }],
    };
    const q = mount({ entry: fans });
    expect(q.getByTestId("instance-row-intake").textContent).toContain("sampled ");
    expect(q.getByTestId("instance-row-intake").textContent).not.toContain("changed");
  });

  it("says when its table's reads are failing", () => {
    const q = mount({ entry: { ...outlets, tables: [{ ...outlets.tables![0], stale_since: at(-5) }] } });
    expect(q.getByTestId("instances-stale").textContent).toMatch(/^The reads of outlets on snmp are failing since .+: these rows are as the read at .+ left them\.$/);
  });
});
