import { describe, it, expect } from "vitest";
import { costHostsText, diskWhen, fmtCores, missingGroups, notMeasuredName, planText, queueName, queueTip, toneOf } from "./capacity";

// The not-yet-calibrated keys the lab's capacity read returned (#3281), in the
// order the server lists them.
const labKeys = [
  "ingest", "calc_tick", "outbox", "database_pool",
  "server:ram:evaluation_key_map_entry",
  "server:ram:driver_task/http/1m0s", "server:ram:driver_task/http/30s", "server:ram:driver_task/https/30s",
  "server:ram:driver_task/snmp/5m0s", "server:ram:driver_task/ssh", "server:ram:driver_task/wss",
  "database:disk:database_growth_per_system/corporate-1000", "database:disk:database_growth_per_system/corporate-300",
  "database:disk:metric_sample", "database:disk:property_sample",
  "server:base", "database:base", "outpost:base",
];

describe("missingGroups", () => {
  it("reads the server's keys as plain grouped words, variants collapsed", () => {
    expect(missingGroups(labKeys)).toEqual([
      { label: "Queue costs", items: ["Ingest", "Calc tick", "Outbox", "Database pool"] },
      { label: "Server memory", items: ["per evaluation key", "per driver task over HTTP, HTTPS, SNMP, SSH, WSS"] },
      { label: "Database disk", items: ["growth per system", "per metric sample", "per property sample"] },
      { label: "Idle footprint", items: ["Server", "Database", "Outpost"] },
    ]);
  });

  it("names a whole figure, a role's cores, and keeps an unknown key under Other", () => {
    expect(missingGroups(["server:ram", "database:disk", "outpost:cores", "server:ram:series", "mystery"])).toEqual([
      { label: "Server memory", items: ["for everything it holds", "per series"] },
      { label: "Database disk", items: ["for everything it keeps"] },
      { label: "Cores", items: ["Outpost"] },
      { label: "Other", items: ["mystery"] },
    ]);
  });

  it("is empty for no keys", () => {
    expect(missingGroups(null)).toEqual([]);
    expect(missingGroups([])).toEqual([]);
  });
});

describe("costHostsText", () => {
  it("names each machine and whether it is this server's kind", () => {
    expect(costHostsText([{ name: "8 cores, 16 GiB", same_as_this_host: false }])).toBe("Costs measured on 8 cores, 16 GiB (another machine than this server).");
    expect(costHostsText([
      { name: "a", same_as_this_host: false }, { name: "b", same_as_this_host: false }, { name: "c", same_as_this_host: true },
    ])).toBe("Costs measured on a (another machine than this server), b (another machine than this server) and c (this server's kind).");
  });
  it("says nothing with no machine", () => {
    expect(costHostsText(null)).toBeUndefined();
    expect(costHostsText([])).toBeUndefined();
  });
});

describe("notMeasuredName", () => {
  it("turns the server's queue keys into plain names", () => {
    expect(notMeasuredName("worklist_pool")).toBe("Worklist pool");
    expect(notMeasuredName("outpost_poll")).toBe("Outpost polls");
    expect(notMeasuredName("ingest")).toBe("Ingest");
    expect(notMeasuredName("some_new_pool")).toBe("Some new pool");
  });
});

describe("fmtCores", () => {
  it("reads every role's cores as a whole number", () => {
    expect(fmtCores(11)).toBe("11");
    expect(fmtCores(3)).toBe("3");
    expect(fmtCores(1200)).toBe("1,200");
  });
});

describe("planText", () => {
  it("reads one server and no measured database in the singular, with no database clause", () => {
    expect(planText({ servers: 1, server_cores: 1, database_cores: 0, database_pool_per_server: 4, fits: true, gaps: [] })).toBe("Run 1 server with 1 core.");
  });
});

describe("diskWhen", () => {
  it("says nothing for a role with no lanes", () => {
    expect(diskWhen({ role: "server", cores: 1, cores_state: "calibrated", ram_bytes: 0, ram_state: "not_used", disk_bytes: 0, disk_state: "not_used" })).toBeUndefined();
  });
});

describe("the sweep queue", () => {
  it("reads as a plain name with a tip that says it is forecast only", () => {
    expect(queueName("sweep")).toBe("Sweep");
    expect(queueTip("sweep")).toMatch(/every 5 seconds/);
    expect(queueTip("sweep")).toMatch(/Forecast only/);
  });
});

describe("toneOf", () => {
  it("warns a pipeline queue from 60% and any other from 80%", () => {
    expect(toneOf(0.65, "evaluation")).toBe("near");
    expect(toneOf(0.65, "sweep")).toBe("near");
    expect(toneOf(0.65, "ingest")).toBe("ok");
    expect(toneOf(0.85, "ingest")).toBe("near");
    expect(toneOf(1.1, "ingest")).toBe("full");
  });
});
