import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, waitFor, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import InstanceTable from "./InstanceTable";
import { ME_KEY, type Me } from "../lib/auth";
import { answerConfirms, resetAnswers } from "../lib/confirm.testkit";
import { sparkLines, type ComponentKeyInstances, type SparkLine } from "../lib/component_instances";
import { instanceGroups } from "../lib/instance_groups";

// The instance table on a component's page (#2889, ADR-2877): one table per
// table read (the architect's rulings of 2026-11-29 on #2910), one row per
// live instance in the order a reader counts them, a column per key the read
// emits, each missing row dimmed with the sentence that says since when and
// when it ends, no ended row, and the remove action for an operator alone,
// behind a confirm. The column and its counts say the poll's row noun.
const now = Date.parse("2026-11-29T15:00:00Z");
const at = (m: number) => new Date(now + m * 60_000).toISOString();

const outlets: ComponentKeyInstances = {
  key: "outlet-state",
  lane: "property",
  label: "Outlet State",
  data_type: "string",
  table: true,
  static: false,
  tables: [{ endpoint: "snmp", poll: "outlets", expiry_seconds: 7 * 86400, read_at: at(-1) }], polls: [{ endpoint: "snmp", poll: "outlets", row: "outlet" }],
  instances: [
    { instance: "1", value: "on", ts: at(-60), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", table_endpoint: "snmp", table_poll: "outlets", last_observed_at: at(-1),
      value_origin: { kind: "polled", label: "ferrite-pdu-snmp, poll outlets", summary: "Read by ferrite-pdu-snmp's outlets poll over snmp.", driver: "ferrite-pdu-snmp", polls: ["outlets"], endpoint: "snmp" } },
    { instance: "2", value: "off", ts: at(-60), source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", table_endpoint: "snmp", table_poll: "outlets", last_observed_at: at(-1) },
    { instance: "4", value: "on", ts: at(-90), source: "snmp", sources: ["snmp"], endpoint: false, presence: "missing", table_endpoint: "snmp", table_poll: "outlets",
      last_observed_at: at(-58), missing_since: at(-58), expiry_seconds: 7 * 86400, ends_at: new Date(Date.parse(at(-58)) + 7 * 86400_000).toISOString() },
  ],
};

const operator: Me = { user: { id: "op", kind: "person" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

function mount(opts: { entry?: ComponentKeyInstances; entries?: ComponentKeyInstances[]; canEnd?: boolean; onEnd?: (i: string) => Promise<unknown>; series?: Map<string, SparkLine>; seriesByKey?: Map<string, Map<string, SparkLine>> } = {}) {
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
              group={instanceGroups(opts.entries ?? [opts.entry ?? outlets])[0]}
              series={(k) => opts.seriesByKey?.get(k) ?? opts.series}
              componentId="pdu-1"
              reporter="the PDU"
              seriesHours={(lane) => (lane === "metric" ? 1 : 24)}
              seriesNow={now}
              now={now}
              canRemove={opts.canEnd ?? true}
              onRemove={onEnd}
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
    expect(q.getByTestId("instances-count").textContent).toBe("2 outlets live, 1 missing");
    // The row's column is named by the poll's row noun.
    expect(q.getByRole("columnheader", { name: "Outlet" })).toBeTruthy();
    // A row's series is the sparkline primitive, one per row.
    expect(q.getAllByTestId("sparkline").length).toBe(3);
  });

  it("dims a missing row and says since when and when it ends", () => {
    const q = mount();
    const row = q.getByTestId("instance-row-4");
    expect(row.dataset.presence).toBe("missing");
    expect(within(row).getByText("4").classList.contains("text-faint")).toBe(true);
    expect(q.getByTestId("instance-row-1").dataset.presence).toBe("live");
    const words = q.getByTestId("instance-missing-4").textContent ?? "";
    expect(words).toMatch(/^Missing since [^.]+\. Leaves the list [^(]+ unless it returns\.$/);
    expect(q.queryByTestId("instance-missing-1")).toBeNull();
  });

  it("draws no ended row: the read leaves it out, and the table shows what it is given", () => {
    const q = mount({ entry: { ...outlets, instances: outlets.instances!.filter((i) => i.instance !== "4") } });
    expect(q.queryByTestId("instance-row-4")).toBeNull();
    expect(q.getByTestId("instances-count").textContent).toBe("2 outlets live");
  });

  it("offers no remove to a caller who may not update the component", () => {
    const q = mount({ canEnd: false });
    expect(q.queryByRole("button", { name: /^Remove/ })).toBeNull();
  });

  // The operator's action says Remove (the architect's ruling of 2026-11-29
  // on #2910): it takes the row out of the list, its history kept, and the
  // row comes back if the device reports it again.
  it("offers the remove on a missing row alone, and removes it only once confirmed", async () => {
    const asked = answerConfirms(true);
    const q = mount();
    expect(within(q.getByTestId("instance-row-1")).queryByRole("button", { name: /^Remove/ })).toBeNull();
    const button = q.getByRole("button", { name: "Remove outlet 4" });
    expect(button.textContent).toBe("Remove");
    fireEvent.click(button);
    await waitFor(() => expect(q.onEnd).toHaveBeenCalledWith("4"));
    expect(asked).toHaveBeenCalledWith(expect.stringMatching(/^Remove outlet 4 from the list\? Its history stays, and it returns if the PDU reports it again\./));
  });

  it("does not remove the row when the confirm is cancelled", async () => {
    answerConfirms(false);
    const q = mount();
    fireEvent.click(q.getByRole("button", { name: "Remove outlet 4" }));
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

  // A table is stale from a read that failed or from its endpoint's gate
  // holding the read (#2908), where none is attempted, so the notice names
  // neither cause: it says the reads have not completed.
  it("says when its table's reads have not completed", () => {
    const q = mount({ entry: { ...outlets, tables: [{ ...outlets.tables![0], stale_since: at(-5) }] } });
    const text = q.getByTestId("instances-stale").textContent!;
    expect(text).toMatch(/^The reads of outlets on snmp have not completed since .+: these rows are as the read at .+ left them\.$/);
    expect(text).not.toMatch(/fail/);
  });

  // A poll that names no row noun reads as "Instance" (the ruling's
  // fallback), never another generic word.
  it("says Instance when the poll names no row noun", () => {
    const q = mount({ entry: { ...outlets, polls: [{ endpoint: "snmp", poll: "outlets" }] } });
    expect(q.getByRole("columnheader", { name: "Instance" })).toBeTruthy();
    expect(q.getByTestId("instances-count").textContent).toBe("2 instances live, 1 missing");
    expect(q.getByRole("button", { name: "Remove instance 4" })).toBeTruthy();
  });

  // One table per table read: the switch's ports poll emits link state and
  // speed, so its ports are one table, a column per key with its unit and
  // its own Alarm on this, and each row opens to its keys' sparklines.
  it("draws the keys of one table read as one table, a column per key, each row opening to its sparklines", () => {
    const ports = [{ endpoint: "snmp", poll: "ports", row: "port" }];
    const port = (instance: string, value: unknown, presence: "live" | "missing" = "live") => ({
      instance, value, ts: at(-1), source: "snmp", sources: ["snmp"], endpoint: false, presence, table_endpoint: "snmp", table_poll: "ports", last_observed_at: at(-1),
      ...(presence === "missing" ? { missing_since: at(-1), expiry_seconds: 7 * 86400, ends_at: at(7 * 1440) } : {}),
    });
    const table = { endpoint: "snmp", poll: "ports", expiry_seconds: 7 * 86400, read_at: at(-1) };
    const state: ComponentKeyInstances = { key: "link-state", lane: "property", label: "Link State", data_type: "string", table: true, static: false, tables: [table], polls: ports,
      instances: [port("ge1", "up"), port("ge2", "down"), port("ge3", "up", "missing")] };
    const speed: ComponentKeyInstances = { key: "link-speed", lane: "metric", label: "Link Speed", data_type: "float", unit: "Mbit/s", table: true, static: false, tables: [table], polls: ports,
      instances: [port("ge1", 1000), port("ge2", 100), port("ge3", 1000, "missing")] };
    const seriesByKey = new Map([
      ["link-speed", sparkLines([{ ts: at(-30), value: 100, instance: "ge2" }, { ts: at(-1), value: 1000, instance: "ge2" }], "metric", speed.instances)],
      ["link-state", sparkLines([], "property", state.instances)],
    ]);
    const q = mount({ entries: [state, speed], seriesByKey });
    expect(q.getAllByRole("table").length).toBe(1);
    expect(q.getAllByRole("columnheader").map((h) => h.textContent?.replace(/Alarm on this/, "").trim())).toEqual(["Port", "Link State", "Link Speed", "Last observed", "Read by", "Actions"]);
    expect(q.getByTestId("alarm-on-link-state")).toBeTruthy();
    expect(q.getByTestId("alarm-on-link-speed")).toBeTruthy();
    expect(q.getByTestId("instances-count").textContent).toBe("2 ports live, 1 missing");
    const ge2 = q.getByTestId("instance-row-ge2");
    expect(within(ge2).getByTestId("cell-link-state").textContent).toBe("down");
    expect(within(ge2).getByTestId("cell-link-speed").textContent).toBe("100 Mbit/s");
    // The sparklines sit in the row's detail, one click away.
    expect(q.queryAllByTestId("sparkline").length).toBe(0);
    const toggle = within(ge2).getByRole("button", { name: "History of port ge2" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    const detail = q.getByTestId("instance-detail-ge2");
    expect(within(detail).getAllByTestId("sparkline").length).toBe(2);
    expect(detail.textContent).toContain("Link Speed");
    expect(detail.textContent).toContain("Last hour");
    expect(detail.textContent).toContain("Last 24 hours");
    // A missing row is dimmed, its sentence spanning the row, its remove its own.
    expect(q.getByTestId("instance-row-ge3").dataset.presence).toBe("missing");
    expect(q.getByTestId("instance-missing-ge3").querySelector("td")?.getAttribute("colspan")).toBe("6");
    expect(q.getByRole("button", { name: "Remove port ge3" })).toBeTruthy();
    expect(q.queryByRole("button", { name: "Remove port ge2" })).toBeNull();
  });
});

describe("InstanceTable over a ratio key (#3089)", () => {
  it("reads a ratio cell as a percent", () => {
    const loss: ComponentKeyInstances = {
      ...outlets, key: "packet-loss-ratio", lane: "metric", label: "Packet Loss", data_type: "float", unit: "ratio",
      instances: (outlets.instances ?? []).map((i) => ({ ...i, value: 0.04 })),
    };
    const q = mount({ entry: loss });
    expect(within(q.getByTestId("instance-row-1")).getByTestId("cell-packet-loss-ratio").textContent).toBe("4%");
  });
});

describe("InstanceTable origins (#2864)", () => {
  it("names on each row the driver and poll that read it, and nothing on a row the server gave none", () => {
    const q = mount();
    const o = within(q.getByTestId("instance-row-1")).getByTestId("value-origin");
    expect(o.textContent).toBe("ferrite-pdu-snmp, poll outlets");
    expect(o.getAttribute("aria-label")).toBe("Read by ferrite-pdu-snmp's outlets poll over snmp.");
    expect(within(q.getByTestId("instance-row-2")).queryByTestId("value-origin")).toBeNull();
  });
});
