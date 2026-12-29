import { describe, expect, it } from "vitest";
import {
  driverIntervals,
  everyMs,
  filterItems,
  instanceLabel,
  glanceEntries,
  listEntries,
  parseGroup,
  parseKind,
  staleness,
  telemetryItems,
  type TelemetryEntry,
  type TelemetryItem,
} from "./telemetry";
import type { EffectiveMetric } from "./component_metrics";
import type { EffectiveProperty } from "./component_properties";
import type { ComponentInstance, ComponentKeyInstances } from "./component_instances";
import type { ProbeRow } from "./component_leaf";
import type { Driver } from "./drivers";

const T = "2026-12-03T10:00:00Z";
const NOW = Date.parse(T);

const prop = (name: string, value: unknown, extra: Partial<EffectiveProperty> = {}): EffectiveProperty =>
  ({ data_type: "string", from_contract: true, is_set: false, property_type_id: name, property_type_name: name, required: false, value, ...extra }) as EffectiveProperty;
const metric = (name: string, value: unknown, extra: Partial<EffectiveMetric> = {}): EffectiveMetric => ({
  data_type: "float", from_contract: true, instance: "snmp", instance_count: 1, is_sampled: true, metric_type_id: name, metric_type_name: name,
  missing_count: 0, required: false, source: "snmp", value, instances: [{ instance: "snmp", ts: T, value, source: "snmp", endpoint: true, presence: "live" }], ...extra,
});
const cell = (instance: string, value: unknown, extra: Partial<ComponentInstance> = {}): ComponentInstance => ({
  instance, value, ts: T, source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: T, ...extra,
});
const tkey = (key: string, lane: "metric" | "property", polls: { endpoint: string; poll: string; row?: string }[], instances: ComponentInstance[], extra: Partial<ComponentKeyInstances> = {}): ComponentKeyInstances => ({
  key, lane, data_type: lane === "metric" ? "float" : "string", table: true, static: false, tables: [], polls, instances, ...extra,
});
const ports = [{ endpoint: "snmp", poll: "ports", row: "port" }];
const portsAgain = [{ endpoint: "snmp", poll: "port-stats", row: "port" }];
const outlets = [{ endpoint: "snmp", poll: "outlets", row: "outlet" }];
const probe: ProbeRow = { key: "snmp:icmp-reachable", check: "icmp-reachable", label: "Ping Answers", word: "answers", up: true, ts: T, endpoint: "snmp" };

// A switch: two own properties, two own metrics (one a contract default), a
// lifecycle date that Overview's Lifecycle card holds, two port tables (two
// polls, one noun), an outlet table with one key, and a probe.
const fleet = () =>
  telemetryItems({
    properties: [prop("firmware", "1.2"), prop("model-number", "X1", { value_origin: { kind: "default", label: "default", summary: "The contract's default." } as never }), prop("install-date", "2024-01-01"), prop("link-state", "ignored: a table key")],
    metrics: [metric("cpu-utilization", 0.04, { unit: "ratio" }), metric("uptime", 0, { is_sampled: false, instances: [] }), metric("replacement-cost", 900)],
    instances: [
      tkey("link-state", "property", ports, [cell("ge1", "up"), cell("ge2", "down"), cell("ge10", "up", { presence: "missing", missing_since: T })]),
      tkey("link-speed", "metric", portsAgain, [cell("ge1", 1000), cell("ge2", 100)], { unit: "Mbps" }),
      tkey("outlet-state", "property", outlets, [cell("1", "on"), cell("2", "off")]),
      // A probe key's per-endpoint instances are no table.
      tkey("icmp-rtt-avg", "metric", [], [cell("snmp", 3)], { table: false }),
    ],
    probes: [probe],
    intervals: new Map([["cpu-utilization", 30_000]]),
  });

// Every value an entry list shows: a row's item, and a key row's own value
// and instances (an expanded key's sub-rows open the instances its row
// already carries, so they are not counted again).
const shownIds = (es: TelemetryEntry[]) =>
  es.flatMap((e) => (e.kind === "item" ? (e.variant === "sub" ? [] : [e.item.id]) : e.kind === "key" ? [...(e.row.own ? [e.row.own.id] : []), ...e.row.instances.map((x) => x.id)] : []));

describe("telemetryItems", () => {
  it("lists every value once, leaving out lifecycle keys and own values a table already draws", () => {
    const ids = fleet().map((x) => x.id).sort();
    expect(ids).toEqual(
      [
        "cpu-utilization@", "firmware@", "model-number@", "uptime@", "probe:snmp:icmp-reachable",
        "link-state@ge1", "link-state@ge2", "link-state@ge10", "link-speed@ge1", "link-speed@ge2", "outlet-state@1", "outlet-state@2",
      ].sort(),
    );
  });

  it("marks the contract's default standing in, on a property and on an unsampled metric", () => {
    const by = new Map(fleet().map((x) => [x.id, x]));
    expect(by.get("model-number@")!.isDefault).toBe(true);
    expect(by.get("uptime@")!.isDefault).toBe(true);
    expect(by.get("firmware@")!.isDefault).toBe(false);
    expect(by.get("cpu-utilization@")!.isDefault).toBe(false);
  });

  it("carries each value's kind, unit, presence, interval and observation", () => {
    const by = new Map(fleet().map((x) => [x.id, x]));
    const cpu = by.get("cpu-utilization@")!;
    expect(cpu).toMatchObject({ lane: "metric", unit: "ratio", intervalMs: 30_000, observed: { at: T, exact: true } });
    expect(by.get("link-state@ge10")!.presence).toBe("missing");
    expect(by.get("link-speed@ge1")!).toMatchObject({ lane: "metric", unit: "Mbps", instance: "ge1" });
    expect(by.get("probe:snmp:icmp-reachable")!).toMatchObject({ lane: "property", probe: true, value: "answers", endpoint: "snmp" });
    // The reachability read serves no origin: the probe names its own, the outpost over its endpoint.
    expect(by.get("probe:snmp:icmp-reachable")!.origin).toMatchObject({ kind: "probed", endpoint: "snmp", summary: expect.stringContaining("outpost itself over snmp") });
  });
});

describe("a metric several endpoints collect (#1020)", () => {
  const spread = (instances: { instance: string; value: number; endpoint: boolean; presence?: "live" | "missing" }[]) =>
    telemetryItems({
      properties: [], probes: [], intervals: new Map(), instances: [],
      metrics: [metric("tcp-connect-time", 4.8, { unit: "ms", instance: "tcp", instance_count: instances.length, instances: instances.map((i) => ({ ts: T, source: i.instance, presence: "live", ...i })) })],
    });

  it("lists each endpoint's latest, named by endpoint, and not the newest a second time", () => {
    const xs = spread([{ instance: "tcp", value: 4.8, endpoint: true }, { instance: "http", value: 2.2, endpoint: true }]);
    expect(xs.map((x) => `${x.id}=${x.value}`).sort()).toEqual(["tcp-connect-time@http=2.2", "tcp-connect-time@tcp=4.8"]);
    expect(instanceLabel(xs[0])).toMatch(/^Endpoint /);
    const heads = listEntries(xs, "instance", new Set(), "This component").filter((e) => e.kind === "group").map((e) => (e.kind === "group" ? e.label : ""));
    expect(heads).toEqual(["Endpoints · 2"]);
  });

  it("names them instances when one is no endpoint, and leaves a missing one out", () => {
    const xs = spread([{ instance: "", value: 9, endpoint: false }, { instance: "tcp", value: 4.8, endpoint: true }, { instance: "udp", value: 1, endpoint: true, presence: "missing" }]);
    expect(xs.map((x) => x.instance).sort()).toEqual(["", "tcp"]);
    expect(xs[0].group?.noun).toBe("instance");
  });

  it("keeps a metric one endpoint collects one value", () => {
    expect(spread([{ instance: "tcp", value: 4.8, endpoint: true }]).map((x) => x.id)).toEqual(["tcp-connect-time@"]);
  });
});

describe("an observed property's origin", () => {
  it("is the reconciliation's when the property has no value of its own", () => {
    const origin = { kind: "polled", label: "snmp", summary: "Read by the system poll." } as never;
    const xs = telemetryItems({ properties: [prop("firmware", null, { reconciliation: { is: "2.4.1", is_instance: "", is_source: "snmp", drift: false, told: null, want: null, is_origin: origin } })], metrics: [], instances: [], probes: [], intervals: new Map() });
    expect(xs[0]).toMatchObject({ value: "2.4.1", origin });
  });
});

describe("driverIntervals", () => {
  it("reads each emitted key's fastest poll from the drivers this component runs", () => {
    const d = (name: string, polls: { every: string; emits: string[] }[]): Driver => ({
      id: name, name, label: name, namespace: "builtin", official: true,
      spec: { version: 1, transport: "snmp", polls: polls.map((p, i) => ({ name: `p${i}`, schedule: { every: p.every }, request: {}, emits: p.emits.map((n) => ({ name: n })) })) },
    });
    const m = driverIntervals([d("sw", [{ every: "30s", emits: ["cpu", "link-state[ge1]"] }, { every: "10s", emits: ["cpu"] }]), d("other", [{ every: "1s", emits: ["cpu"] }])], ["sw"]);
    expect(m.get("cpu")).toBe(10_000);
    expect(m.get("link-state")).toBe(30_000);
  });

  it("reads only the driver the endpoint runs, not a shipped one its local twin shadows", () => {
    const d = (id: string, namespace: string, every: string): Driver => ({
      id, name: "sw", label: "sw", namespace, official: namespace === "builtin",
      spec: { version: 1, transport: "snmp", polls: [{ name: "p", schedule: { every }, request: {}, emits: [{ name: "cpu" }] }] },
    });
    const m = driverIntervals([d("local-sw", "local", "10m"), d("builtin-sw", "builtin", "30s")], ["local-sw"]);
    expect(m.get("cpu")).toBe(600_000);
  });

  it("reads a duration the way a driver writes one", () => {
    expect(everyMs("30s")).toBe(30_000);
    expect(everyMs("1.5m")).toBe(90_000);
    expect(everyMs("250ms")).toBe(250);
    expect(everyMs("2h")).toBe(7_200_000);
    expect(everyMs("soon")).toBeUndefined();
  });
});

describe("staleness", () => {
  const item = (extra: Partial<TelemetryItem>): TelemetryItem => ({ ...fleet().find((x) => x.id === "cpu-utilization@")!, ...extra });

  it("is stale once an exact observation is older than three poll intervals", () => {
    expect(staleness(item({ observed: { at: new Date(NOW - 89_000).toISOString(), exact: true } }), NOW)).toBeUndefined();
    const s = staleness(item({ observed: { at: new Date(NOW - 120_000).toISOString(), exact: true } }), NOW);
    expect(s?.why).toBe("Not observed for 2 min; its poll runs every 30 s");
  });

  it("falls back to ten minutes when the interval is unknown", () => {
    expect(staleness(item({ intervalMs: undefined, observed: { at: new Date(NOW - 9 * 60_000).toISOString(), exact: true } }), NOW)).toBeUndefined();
    expect(staleness(item({ intervalMs: undefined, observed: { at: new Date(NOW - 11 * 60_000).toISOString(), exact: true } }), NOW)?.why).toBe("Not observed for 11 min; its poll interval is unknown");
  });

  it("judges a calculated value by its rule: steady is not stale, a stopped or troubled rule is (#4268)", () => {
    const at = (min: number, problem?: "stale_input" | "failing" | "overdue") => item({ calc: { problem }, intervalMs: undefined, observed: { at: new Date(NOW - min * 60_000).toISOString(), exact: true } });
    expect(staleness(at(25), NOW)).toBeUndefined();
    // Last month's figure is worked out once, when the month ends.
    expect(staleness(at(9 * 24 * 60), NOW)).toBeUndefined();
    expect(staleness(at(90, "overdue"), NOW)?.why).toBe("Its calc rule has not worked it out for over an hour");
    expect(staleness(at(1, "stale_input"), NOW)?.why).toBe("Its calc rule left out an input that was not observed for an hour");
    expect(staleness({ ...at(1, "failing"), observed: { exact: false } }, NOW)?.why).toBe("Its calc rule failed the last time it ran");
  });

  it("never marks a stored time, a missing instance or an unobserved value stale", () => {
    const old = new Date(NOW - 3_600_000).toISOString();
    expect(staleness(item({ observed: { at: old, exact: false } }), NOW)).toBeUndefined();
    expect(staleness(item({ presence: "missing", observed: { at: old, exact: true } }), NOW)).toBeUndefined();
    expect(staleness(item({ observed: { exact: false } }), NOW)).toBeUndefined();
  });
});

describe("filterItems", () => {
  it("filters by kind and by text across the label, the key and the instance", () => {
    const xs = fleet();
    expect(filterItems(xs, "metric", "").every((x) => x.lane === "metric")).toBe(true);
    expect(filterItems(xs, "all", "ge2").map((x) => x.id).sort()).toEqual(["link-speed@ge2", "link-state@ge2"]);
    expect(filterItems(xs, "all", "CPU").map((x) => x.id)).toEqual(["cpu-utilization@"]);
    expect(filterItems(xs, "all", "outlet 2").map((x) => x.id)).toEqual(["outlet-state@2"]);
  });
});

describe("listEntries", () => {
  const all = () => fleet().map((x) => x.id).sort();

  it("shows every value exactly once under each grouping", () => {
    for (const g of ["none", "key", "instance", "kind"] as const) {
      expect(shownIds(listEntries(fleet(), g, new Set(), "This component")).sort(), g).toEqual(all());
      expect(shownIds(listEntries(fleet(), g, new Set(["link-state", "link-speed"]), "This component")).sort(), `${g} expanded`).toEqual(all());
    }
  });

  it("groups by key: a row per key, a key with instances carrying them, its sub-rows only when expanded", () => {
    const es = listEntries(fleet(), "key", new Set(["link-state"]), "This component");
    const keys = es.filter((e) => e.kind === "key").map((e) => (e.kind === "key" ? e.row.key : ""));
    // By label: the probe reads as "Ping Answers".
    expect(keys).toEqual(["cpu-utilization", "firmware", "link-speed", "link-state", "model-number", "outlet-state", "icmp-reachable", "uptime"]);
    const ls = es.find((e) => e.kind === "key" && e.row.key === "link-state");
    expect(ls?.kind === "key" && ls.row.instances.map((x) => x.instance)).toEqual(["ge1", "ge2", "ge10"]);
    const subs = es.filter((e) => e.kind === "item" && e.variant === "sub").map((e) => (e.kind === "item" ? e.item.id : ""));
    expect(subs).toEqual(["link-state@ge1", "link-state@ge2", "link-state@ge10"]);
  });

  it("groups by instance under the driver's row noun, merging one noun across polls and never two nouns", () => {
    const es = listEntries(fleet(), "instance", new Set(), "This component");
    const heads = es.filter((e) => e.kind === "group").map((e) => (e.kind === "group" ? `${e.level}:${e.label}` : ""));
    expect(heads).toEqual(["1:This component · 5", "1:Outlets · 2", "1:Ports · 3", "2:Port ge1", "2:Port ge2"]);
    // ge10 holds only Link State: one row, folded under its name.
    const ge10 = es.find((e) => e.kind === "item" && e.item.id === "link-state@ge10");
    expect(ge10?.kind === "item" && ge10.variant).toBe("folded");
    expect(ge10?.kind === "item" && ge10.folded).toBe("Port ge10");
    const outlet = es.find((e) => e.kind === "item" && e.item.id === "outlet-state@1");
    expect(outlet?.kind === "item" && outlet.folded).toBe("Outlet 1");
  });

  it("keeps a noun-less table apart, named by its poll", () => {
    const xs = telemetryItems({ properties: [], metrics: [], probes: [], intervals: new Map(), instances: [tkey("fan-speed", "metric", [{ endpoint: "http", poll: "fans" }], [cell("intake", 1), cell("exhaust", 2)], { table: false, static: true })] });
    const heads = listEntries(xs, "instance", new Set(), "This component").filter((e) => e.kind === "group").map((e) => (e.kind === "group" ? e.label : ""));
    expect(heads).toEqual(["Instances (fans) · 2"]);
  });

  it("groups by kind: properties, then metrics, each naming its instance", () => {
    const es = listEntries(fleet(), "kind", new Set(), "This component");
    const heads = es.filter((e) => e.kind === "group").map((e) => (e.kind === "group" ? e.label : ""));
    expect(heads).toEqual(["Properties · 8", "Metrics · 4"]);
    const first = es.findIndex((e) => e.kind === "group" && e.label.startsWith("Metrics"));
    expect(es.slice(first + 1).every((e) => e.kind === "item" && e.item.lane === "metric")).toBe(true);
  });

  it("lists none as one flat list, every row naming its instance", () => {
    const es = listEntries(fleet(), "none", new Set(), "This component");
    expect(es.every((e) => e.kind === "item" && e.variant === "plain")).toBe(true);
  });
});

describe("instanceLabel", () => {
  it("names an instance by its table's noun, and an own value not at all", () => {
    const by = new Map(fleet().map((x) => [x.id, x]));
    expect(instanceLabel(by.get("link-speed@ge2")!)).toBe("Port ge2");
    expect(instanceLabel(by.get("firmware@")!)).toBe("");
  });
});

describe("the list's address", () => {
  it("reads the grouping and the kind filter, falling back to key and all", () => {
    expect(parseGroup("instance")).toBe("instance");
    expect(parseGroup("matrix")).toBe("key");
    expect(parseGroup(undefined)).toBe("key");
    expect(parseKind("metric")).toBe("metric");
    expect(parseKind("probe")).toBe("all");
  });
});

describe("glanceEntries", () => {
  it("lists the starred keys the owner holds, in star order, a key with instances as one row", () => {
    const es = glanceEntries(fleet(), ["uptime", "link-state", "not-held", "model-number"], new Set());
    expect(es.map((e) => (e.kind === "key" ? e.row.key : e.id))).toEqual(["uptime", "link-state", "model-number"]);
    const ls = es.find((e) => e.kind === "key" && e.row.key === "link-state");
    expect(ls?.kind === "key" && ls.row.instances.map((x) => x.instance)).toEqual(["ge1", "ge2", "ge10"]);
  });

  it("opens a key's instances under it when expanded", () => {
    const es = glanceEntries(fleet(), ["link-state", "uptime"], new Set(["link-state"]));
    expect(es.map((e) => (e.kind === "key" ? e.row.key : e.kind === "item" ? e.item.id : e.id))).toEqual(["link-state", "link-state@ge1", "link-state@ge2", "link-state@ge10", "uptime"]);
  });

  it("never lists a probe, and is empty when nothing starred is held", () => {
    expect(glanceEntries(fleet(), ["icmp-reachable"], new Set())).toEqual([]);
    expect(glanceEntries(fleet(), [], new Set())).toEqual([]);
  });
});
