import { describe, expect, it } from "vitest";
import {
  driverCollects,
  driversCollecting,
  driversOffering,
  exploreHref,
  rulesReading,
  writerLabel,
} from "./catalog_usage";
import type { Driver } from "./drivers";

const driver = (name: string, spec?: Driver["spec"]): Driver => ({ id: `id-${name}`, name, label: name, namespace: "builtin", official: true, spec });

const snmp = driver("boreal-beam-snmp", {
  version: 1,
  transport: "snmp",
  polls: [
    { name: "identity", schedule: { every: "5m" }, request: {}, emits: [{ name: "model-number", extract: {} }] },
    { name: "status", schedule: { every: "30s" }, request: {}, emits: [{ name: "uptime", extract: {} }, { name: "power-state", extract: {} }, { name: "mystery", extract: {} }] },
  ],
  commands: [{ command_type: "power-on", request: {} }, { command_type: "power-off", request: {} }],
});
const listener = driver("kestrel-ws", {
  version: 1,
  transport: "ws",
  listeners: [{ name: "push", match: { prefix: "x" }, emits: [{ name: "uptime", extract: {} }] }],
});

// A listener whose emit is a log line: a log emit carries no name (only its
// message and severity), so it lands under no catalog key.
const logger = driver("kestrel-api", {
  version: 1,
  transport: "ws",
  listeners: [
    { name: "log", match: { prefix: "l" }, emits: [{ log: { severity: { value: "info" } }, message: { extract: { jsonpath: "text" } } }] },
    { name: "volume-change", match: { prefix: "v" }, emits: [{ name: "volume", extract: {} }] },
  ],
});

describe("driverCollects", () => {
  const metrics = new Set(["uptime"]);
  const properties = new Set(["model-number", "power-state"]);

  it("sorts what a driver emits into metrics, properties, and keys the catalogs do not know, and lists its commands", () => {
    expect(driverCollects(snmp.spec, metrics, properties)).toEqual({
      metrics: ["uptime"],
      properties: ["model-number", "power-state"],
      events: [],
      unknown: ["mystery"],
      commands: ["power-off", "power-on"],
    });
  });

  it("sorts an emitted key the event catalog names into events", () => {
    expect(driverCollects(snmp.spec, metrics, properties, new Set(["mystery"])).events).toEqual(["mystery"]);
  });

  it("counts a listener's emits beside a poll's and names each key once", () => {
    expect(driverCollects(listener.spec, metrics, properties).metrics).toEqual(["uptime"]);
  });

  it("skips a nameless emit (a listener's log line) rather than throwing", () => {
    expect(driverCollects(logger.spec, new Set(["volume"]), properties)).toEqual({ metrics: ["volume"], properties: [], events: [], unknown: [], commands: [] });
  });

  it("is empty for a stub with no spec", () => {
    expect(driverCollects(undefined, metrics, properties)).toEqual({ metrics: [], properties: [], events: [], unknown: [], commands: [] });
  });
});

describe("driver reverse lookups", () => {
  it("finds the drivers that emit a key, polls and listeners both", () => {
    expect(driversCollecting([snmp, listener], "uptime").map((d) => d.name)).toEqual(["boreal-beam-snmp", "kestrel-ws"]);
    expect(driversCollecting([snmp, listener], "model-number").map((d) => d.name)).toEqual(["boreal-beam-snmp"]);
    expect(driversCollecting([snmp, listener], "nothing")).toEqual([]);
  });

  it("finds a driver whose listener also has a nameless log emit", () => {
    expect(driversCollecting([snmp, logger], "volume").map((d) => d.name)).toEqual(["kestrel-api"]);
  });

  it("finds the drivers that offer a command type", () => {
    expect(driversOffering([snmp, listener], "power-on").map((d) => d.name)).toEqual(["boreal-beam-snmp"]);
    expect(driversOffering([snmp, listener], "reboot")).toEqual([]);
  });
});

describe("rulesReading", () => {
  const event = [
    { name: "a", sample_key: "uptime" },
    { name: "b", sample_key: "temp" },
  ];
  const calc = [
    { name: "c", inputs: [{ alias: "t", key: "temp" }], output_key: "temp-mean" },
    { name: "d", inputs: [{ alias: "u", key: "uptime" }], output_key: "x" },
  ];

  it("splits the event rules and the calc rules that read a key", () => {
    const got = rulesReading(event, calc, "temp");
    expect(got.event.map((r) => r.name)).toEqual(["b"]);
    expect(got.calc.map((r) => r.name)).toEqual(["c"]);
  });
});

describe("writerLabel", () => {
  it("names a calc rule first, then the writer class, then nothing", () => {
    expect(writerLabel({ written_by: { rule: "room-mean", rule_id: "r1" }, writer_class: "driver" })).toEqual({ kind: "rule", rule: "room-mean", rule_id: "r1" });
    expect(writerLabel({ writer_class: "outpost-probe" })).toMatchObject({ kind: "class", text: "outpost probe" });
    expect(writerLabel({ writer_class: "collected" })).toMatchObject({ kind: "class", text: "driver" });
    expect(writerLabel({ writer_class: "alarm-lifecycle" })).toMatchObject({ kind: "class", text: "person" });
    expect(writerLabel({})).toBeNull();
  });
});

describe("exploreHref", () => {
  it("opens Explore with one equals chip over the given values", () => {
    const href = exploreHref("product", ["Boreal Beam 340", "Boreal Edge 55"]);
    const q = new URL(href, "http://x").searchParams;
    expect(href.startsWith("/explore?")).toBe(true);
    expect(JSON.parse(q.get("chips")!)).toEqual([{ key: "product", op: "eq", values: ["Boreal Beam 340", "Boreal Edge 55"] }]);
  });
});

// An emit's name[instance] suffix (#1252) names a value of its bare key, so
// the catalog reads it as that key.
describe("a suffixed emit", () => {
  const fans = driver("rack-fans", {
    version: 1,
    transport: "tcp",
    polls: [{ name: "fans", schedule: { every: "30s" }, request: {}, emits: [{ name: "fan-speed[intake]", extract: {} }, { name: "fan-speed[exhaust]", extract: {} }] }],
  });
  it("collects its bare key", () => {
    expect(driverCollects(fans.spec, new Set(["fan-speed"]), new Set()).metrics).toEqual(["fan-speed"]);
    expect(driverCollects(fans.spec, new Set(["fan-speed"]), new Set()).unknown).toEqual([]);
  });
  it("counts the driver among those collecting the key", () => {
    expect(driversCollecting([fans, snmp], "fan-speed").map((d) => d.name)).toEqual(["rack-fans"]);
  });
});
