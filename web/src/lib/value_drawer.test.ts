import { describe, expect, it } from "vitest";
import {
  SERIES_LIMIT,
  addressOf,
  changeWords,
  heldTotals,
  historyTime,
  laneLabel,
  metricHistory,
  metricStats,
  parseValueAddress,
  pointsBy,
  propertyHistory,
  resolveAddress,
  samplesAsBuckets,
  seriesHours,
  seriesOf,
  valueAddress,
} from "./value_drawer";
import type { TelemetryItem } from "./telemetry";

// The value drawer's model (#3095, the #3061 design): its address, what it
// opens on, its series and its history tables.

const T0 = Date.UTC(2026, 11, 3, 17, 0, 0);
const S = 1000;
const iso = (t: number) => new Date(t).toISOString();

const item = (key: string, instance: string, extra: Partial<TelemetryItem> = {}): TelemetryItem => ({
  id: `${key}@${instance}`, key, label: key, lane: "property", instance, value: "x", presence: "live", observed: { exact: true }, isDefault: false, ...extra,
});
const group = { id: "g", noun: "outlet", keys: [], rows: [], reads: [] };

describe("the address", () => {
  it("reads ?value=key and ?value=key:instance, the instance taking every colon after the first", () => {
    expect(parseValueAddress("cpu-utilization")).toEqual({ key: "cpu-utilization" });
    expect(parseValueAddress("outlet-state:4")).toEqual({ key: "outlet-state", instance: "4" });
    expect(parseValueAddress("addr:fe80::1")).toEqual({ key: "addr", instance: "fe80::1" });
    expect(parseValueAddress("")).toBeUndefined();
    expect(parseValueAddress(undefined)).toBeUndefined();
    expect(parseValueAddress(":4")).toBeUndefined();
  });

  it("writes one back", () => {
    expect(valueAddress({ key: "outlet-state", instance: "4" })).toBe("outlet-state:4");
    expect(valueAddress({ key: "cpu-utilization" })).toBe("cpu-utilization");
  });

  it("addresses a probe's result by its endpoint", () => {
    expect(addressOf(item("icmp-reachable", "", { probe: true, endpoint: "snmp" }))).toEqual({ key: "icmp-reachable", instance: "snmp" });
    expect(addressOf(item("outlet-state", "4"))).toEqual({ key: "outlet-state", instance: "4" });
    expect(addressOf(item("firmware", ""))).toEqual({ key: "firmware" });
  });
});

describe("resolveAddress", () => {
  const items = [
    item("firmware", ""),
    item("outlet-state", "1", { group }),
    item("outlet-state", "4", { group }),
    item("icmp-reachable", "", { id: "probe:snmp:icmp-reachable", probe: true, endpoint: "snmp" }),
  ];

  it("opens a key with instances across all of them", () => {
    const r = resolveAddress(items, { key: "outlet-state" })!;
    expect(r.row.instances.map((x) => x.instance)).toEqual(["1", "4"]);
    expect(r.focus).toBeUndefined();
  });

  it("opens on one instance", () => {
    expect(resolveAddress(items, { key: "outlet-state", instance: "4" })!.focus?.instance).toBe("4");
  });

  it("opens a key's own value", () => {
    expect(resolveAddress(items, { key: "firmware" })!.focus?.key).toBe("firmware");
  });

  it("opens a probe by its endpoint", () => {
    const r = resolveAddress(items, { key: "icmp-reachable", instance: "snmp" })!;
    expect(r.focus?.probe).toBe(true);
    expect(r.row.probe).toBe(true);
  });

  it("opens nothing for a key or instance it does not hold", () => {
    expect(resolveAddress(items, { key: "nope" })).toBeUndefined();
    expect(resolveAddress(items, { key: "outlet-state", instance: "9" })).toBeUndefined();
  });
});

describe("the series read", () => {
  it("counts the hours back from now that cover the window, within the route's 1 to 720", () => {
    expect(seriesHours(T0 - 3600 * S, T0)).toBe(1);
    expect(seriesHours(T0 - 90 * 60 * S, T0)).toBe(2);
    expect(seriesHours(T0 - 400 * 24 * 3600 * S, T0)).toBe(720);
    expect(seriesHours(T0 + 1, T0)).toBe(1);
  });

  it("caps samples at 2000, the most the route serves (5000 is a 422)", () => {
    expect(SERIES_LIMIT).toBe(2000);
  });

  it("splits samples by instance, inside the window, oldest first", () => {
    const by = pointsBy(
      [
        { ts: iso(T0 + 20 * S), value: 3, instance: "ge1", provenance: "polled" },
        { ts: iso(T0 + 10 * S), value: 2, instance: "ge1", provenance: "polled" },
        { ts: iso(T0 - 10 * S), value: 9, instance: "ge1", provenance: "polled" },
        { ts: iso(T0 + 10 * S), value: 5, provenance: "polled" },
      ],
      T0,
      T0 + 60 * S,
    );
    expect(by.get("ge1")).toEqual([{ t: T0 + 10 * S, v: 2 }, { t: T0 + 20 * S, v: 3 }]);
    expect(by.get("")).toEqual([{ t: T0 + 10 * S, v: 5 }]);
  });

  it("draws a sample as a bucket of one, for the shared trend cell", () => {
    expect(samplesAsBuckets([{ t: T0, v: 4 }])).toEqual([{ ts: iso(T0), count: 1, avg: 4, min: 4, max: 4, last: 4 }]);
  });
});

describe("seriesOf", () => {
  it("is the focused instance's, a probe's endpoint's, else the owner-level series, else the newest", () => {
    const keys = new Map([["snmp", T0 + 5 * S], ["web", T0 + 9 * S]]);
    expect(seriesOf(keys, item("k", "ge1"))).toBe("ge1");
    expect(seriesOf(keys, item("k", "", { probe: true, endpoint: "snmp" }))).toBe("snmp");
    expect(seriesOf(new Map([["", T0], ["snmp", T0 + S]]), item("k", ""))).toBe("");
    expect(seriesOf(keys, item("k", ""))).toBe("web");
    expect(seriesOf(new Map(), item("k", ""))).toBe("");
  });
});

describe("metricHistory", () => {
  const by = new Map([
    ["ge1", [{ t: T0, v: 1 }, { t: T0 + 20 * S, v: 4 }]],
    ["ge2", [{ t: T0 + 10 * S, v: 7 }]],
  ]);

  it("lists every sample newest first, each with the one before it in its series", () => {
    expect(metricHistory(by)).toEqual([
      { t: T0 + 20 * S, instance: "ge1", value: 4, prev: 1 },
      { t: T0 + 10 * S, instance: "ge2", value: 7, prev: undefined },
      { t: T0, instance: "ge1", value: 1, prev: undefined },
    ]);
  });

  it("keeps one series when asked", () => {
    expect(metricHistory(by, "ge2").map((r) => r.value)).toEqual([7]);
  });
});

describe("propertyHistory", () => {
  const spans = new Map([
    ["4", [{ value: "off", from: T0, to: T0 + 57 * 60 * S }, { value: "on", from: T0 + 57 * 60 * S, to: T0 + 60 * 60 * S }]],
    ["1", [{ value: "on", from: T0, to: T0 + 60 * 60 * S }]],
  ]);

  it("lists every stretch newest first: when, from, to and how long it held", () => {
    expect(propertyHistory(spans)).toEqual([
      { t: T0 + 57 * 60 * S, instance: "4", from: "off", to: "on", heldMs: 3 * 60 * S, carried: false },
      { t: T0, instance: "1", from: undefined, to: "on", heldMs: 60 * 60 * S, carried: false },
      { t: T0, instance: "4", from: undefined, to: "off", heldMs: 57 * 60 * S, carried: false },
    ]);
  });

  it("keeps one instance when asked", () => {
    expect(propertyHistory(spans, "1")).toHaveLength(1);
  });

  it("marks a stretch carried in from before the range, which is no change", () => {
    const rows = propertyHistory(spans, undefined, T0);
    expect(rows.map((r) => r.carried)).toEqual([false, true, true]);
  });
});

describe("historyTime", () => {
  it("says the time to the second, with the day when it is not today", () => {
    const now = new Date(2026, 11, 4, 9, 0, 0).getTime();
    expect(historyTime(new Date(2026, 11, 4, 8, 59, 42).getTime(), now)).toMatch(/^0?8:59:42 AM$|^08:59:42$/);
    expect(historyTime(new Date(2026, 11, 3, 23, 25, 11).getTime(), now)).toMatch(/^Dec 3, (11:25:11 PM|23:25:11)$/);
  });
});

describe("the words", () => {
  it("says a change with its sign and unit", () => {
    expect(changeWords(0.25, 0.2, "ratio")).toBe("+5%");
    expect(changeWords(90, 100, "Mbps")).toBe("−10 Mbps");
    expect(changeWords(5, 5)).toBe("0");
    expect(changeWords(5, undefined)).toBe("");
  });

  it("names a numbered instance by its noun, a named one as itself", () => {
    expect(laneLabel("4", "outlet")).toBe("Outlet 4");
    expect(laneLabel("ge1", "port")).toBe("ge1");
  });

  it("totals the time each value held, in its colour order", () => {
    const order = (v: string) => ["off", "on"].indexOf(v);
    expect(
      heldTotals(
        [
          { value: "on", from: 0, to: 10 },
          { value: "off", from: 10, to: 15 },
          { value: "on", from: 15, to: 20 },
        ],
        order,
      ),
    ).toEqual([["off", 5], ["on", 15]]);
  });

  it("sums a metric's samples into min, average and max", () => {
    expect(metricStats([{ t: 0, v: 1 }, { t: 1, v: 3 }])).toEqual({ min: 1, max: 3, avg: 2, n: 2 });
    expect(metricStats([])).toBeUndefined();
  });
});
