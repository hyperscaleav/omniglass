import { describe, it, expect } from "vitest";
import { costHostsText, diskWhen, fmtCores, forecastText, keepUpText, limitTip, missingGroups, notMeasuredName, planText, queueName, queueTip, rangeTip, targetText, toneOf, type CapacityQueue } from "./capacity";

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
  it("leaves out a database that is not proven and says why", () => {
    const why = "not proven: the forecast has not passed its accuracy check";
    expect(planText({ servers: 1, server_cores: 4, database_cores: 0, database_cores_reason: why, database_pool_per_server: 0, fits: true, gaps: [] }))
      .toBe(`Run 1 server with 4 cores. Database cores are ${why}.`);
    expect(planText({ servers: 1, server_cores: 0, server_cores_reason: why, database_cores: 0, database_cores_reason: why, database_pool_per_server: 0, fits: true, gaps: [] }))
      .toBe(`Run 1 server. Server cores are ${why}. Database cores are ${why}.`);
  });

  it("leaves out server cores that are not proven and says why", () => {
    expect(planText({ servers: 2, server_cores: 0, server_cores_reason: "not proven: the forecast has not passed its accuracy check", database_cores: 0, database_pool_per_server: 4, fits: true, gaps: [] }))
      .toBe("Run 2 servers. Server cores are not proven: the forecast has not passed its accuracy check.");
  });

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
  it("warns at the queue's own scale point and is full past 100%", () => {
    expect(toneOf(0.56, 0.55)).toBe("near");
    expect(toneOf(0.5, 0.55)).toBe("ok");
    expect(toneOf(0.85)).toBe("near");
    expect(toneOf(1.1, 0.55)).toBe("full");
  });
});

describe("keepUpText and targetText", () => {
  const q = (over: Partial<CapacityQueue>): CapacityQueue => ({ queue: "evaluation", bottleneck: false, calibrated: true, scale_action: "none", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false, ...over });
  it("says where a queue keeps up, stays on time, and runs late, in one short line", () => {
    expect(keepUpText(q({ full_at_systems: 10859, late_at_systems: 5999 }))).toBe("On time to 5,999; can't keep up at 10,859 systems.");
    expect(keepUpText(q({ full_at_systems: -1 }))).toBe("Never runs out of room.");
    expect(keepUpText(q({}))).toBeUndefined();
    // Past the largest fleet the bench measured nothing is claimed.
    expect(keepUpText(q({ full_at_systems: 24000, full_at_least: true, late_at_systems: 24000, late_at_least: true }))).toBe("Keeps up and on time to 24,000+ systems.");
    expect(keepUpText(q({ full_at_systems: 12000, full_at_least: true, late_at_systems: 9000 }))).toBe("Keeps up to 12,000+ systems, on time to 9,000.");
    expect(keepUpText(q({ full_at_systems: 24000, full_at_least: true, late_at_systems: 13416, late_cause: "calc_tick" }))).toBe(
      "Keeps up to 24,000+ systems, on time to 13,416, then its calc tick runs late.",
    );
  });
  it("marks a fallback target and keeps the explanation for the tip", () => {
    expect(targetText(q({ target: 0.5525, target_measured: true }))).toBe("Target 55%");
    expect(targetText(q({ target: 0.7 }))).toBe("Target 70% (fallback)");
    const tip = limitTip(q({ target: 0.7, full_at_systems: 24000, full_at_least: true, max_measured: true }));
    expect(tip).toContain("largest fleet the bench has measured");
    expect(tip).toContain("Target 70% is a fallback, not measured yet.");
    expect(tip).toContain("100% was measured flat out on the bench.");
    expect(limitTip(q({ target: 0.55, target_measured: true }))).toContain("Target 55% was measured on the bench.");
  });
});

describe("forecastText", () => {
  const q = (over: Partial<CapacityQueue>): CapacityQueue => ({ queue: "evaluation", bottleneck: false, calibrated: true, scale_action: "none", target_measured: false, max_measured: false, full_at_least: false, late_at_least: false, backlog_growing: false, ...over });
  it("reads a priced range as low to high (#3621)", () => {
    expect(forecastText(q({ forecast_utilization: 0.07, forecast_utilization_low: 0.02, forecast_utilization_high: 0.07 }))).toBe("2% to 7%");
    expect(forecastText(q({ forecast_utilization: 0.07, forecast_utilization_low: 0.004, forecast_utilization_high: 0.07 }))).toBe("<1% to 7%");
  });
  it("reads one figure when both ends round the same, or there is no range", () => {
    expect(forecastText(q({ forecast_utilization: 0.071, forecast_utilization_low: 0.069, forecast_utilization_high: 0.071 }))).toBe("7%");
    expect(forecastText(q({ forecast_utilization: 0.85 }))).toBe("85%");
    expect(forecastText(q({}))).toBeUndefined();
  });
  it("explains a range on the tip, and says nothing for one figure", () => {
    expect(rangeTip(q({ forecast_utilization: 0.07, forecast_utilization_low: 0.02, forecast_utilization_high: 0.07 }))).toContain("read the high end");
    expect(rangeTip(q({ forecast_utilization: 0.85 }))).toBe("");
  });
});
