import { describe, it, expect } from "vitest";
import { countWords, instanceGroups, nounWords, removeWords, rowNoun } from "./instance_groups";
import type { ComponentInstance, ComponentKeyInstances } from "./component_instances";

// One table per table read (#2889, the architect's rulings of 2026-11-29 on
// #2910): the keys one poll reads are one table, a row per instance and a
// column per key, named by the poll's row noun, else "Instance".
const at = "2026-11-29T15:00:00Z";
const row = (instance: string, value: unknown, extra: Partial<ComponentInstance> = {}): ComponentInstance => ({
  instance, value, ts: at, source: "snmp", sources: ["snmp"], endpoint: false, presence: "live", last_observed_at: at, ...extra,
});
const key = (k: string, lane: "metric" | "property", polls: { endpoint: string; poll: string; row?: string }[], instances: ComponentInstance[], extra: Partial<ComponentKeyInstances> = {}): ComponentKeyInstances => ({
  key: k, lane, data_type: lane === "metric" ? "float" : "string", table: true, static: false, tables: [], polls, instances, ...extra,
});
const ports = [{ endpoint: "snmp", poll: "ports", row: "port" }];

describe("instance groups", () => {
  it("draws the keys of one table read as one table, a column per key in the read's order", () => {
    const groups = instanceGroups([
      key("link-state", "property", ports, [row("ge1", "up"), row("ge2", "down")]),
      key("link-speed", "metric", ports, [row("ge1", 1000), row("ge2", 100)]),
      key("outlet-state", "property", [{ endpoint: "snmp", poll: "outlets", row: "outlet" }], [row("1", "on")]),
    ]);
    expect(groups.map((g) => g.keys.map((k) => k.key))).toEqual([["link-state", "link-speed"], ["outlet-state"]]);
    expect(groups[0].noun).toBe("port");
    expect(groups[0].rows.map((r) => r.instance)).toEqual(["ge1", "ge2"]);
    expect(groups[0].rows[1].cells.get("link-speed")?.value).toBe(100);
  });

  it("orders a table's rows live first as a reader counts them, a row missing only when every key is", () => {
    const groups = instanceGroups([
      key("a", "metric", ports, [row("ge10", 1), row("ge2", 1, { presence: "missing", missing_since: at })]),
      key("b", "metric", ports, [row("ge2", 2, { presence: "missing", missing_since: at }), row("ge10", 2), row("ge9", 3)]),
    ]);
    expect(groups[0].rows.map((r) => `${r.instance}:${r.presence}`)).toEqual(["ge9:live", "ge10:live", "ge2:missing"]);
    expect(groups[0].rows[2].missing?.missing_since).toBe(at);
  });

  it("groups a static key by the poll that emits it, and a key no poll emits alone", () => {
    const fans = [{ endpoint: "http", poll: "fans" }];
    const groups = instanceGroups([
      key("fan-speed", "metric", fans, [row("intake", 1200)], { table: false, static: true }),
      key("fan-duty", "metric", fans, [row("intake", 40)], { table: false, static: true }),
      key("orphan", "metric", [], [row("x", 1)], { table: false, static: true }),
    ]);
    expect(groups.map((g) => g.keys.map((k) => k.key))).toEqual([["fan-speed", "fan-duty"], ["orphan"]]);
  });

  it("names a row by its poll's noun, else Instance", () => {
    expect(rowNoun(key("x", "metric", ports, []))).toBe("port");
    expect(rowNoun(key("x", "metric", [{ endpoint: "snmp", poll: "ports" }], []))).toBe("");
    expect(nounWords("outlet")).toEqual({ one: "outlet", many: "outlets", title: "Outlet", titleMany: "Outlets" });
    expect(nounWords("")).toEqual({ one: "instance", many: "instances", title: "Instance", titleMany: "Instances" });
    expect(nounWords("switch").many).toBe("switches");
    expect(nounWords("battery").many).toBe("batteries");
    expect(nounWords("bay").many).toBe("bays");
  });

  it("counts a table's rows in its noun", () => {
    expect(countWords(3, 1, "outlet")).toBe("3 outlets live, 1 missing");
    expect(countWords(1, 0, "outlet")).toBe("1 outlet live");
    expect(countWords(8, 0, "")).toBe("8 instances live");
    expect(countWords(0, 2, "port")).toBe("0 ports live, 2 missing");
  });

  it("words the remove: history stays, and the row returns if the component reports it again", () => {
    const w = removeWords("outlet", "3", "the PDU");
    expect(w.title).toBe("Remove outlet 3 from the list?");
    expect(w.body).toBe("Its history stays, and it returns if the PDU reports it again. Any alarm held on it clears.");
    expect(w.confirm).toBe("Remove");
    expect(w.label).toBe("Remove outlet 3");
    expect(removeWords("", "intake", "the component").title).toBe("Remove instance intake from the list?");
  });

  // Two endpoints of one component read the same ports (the review of
  // #2910): a key two polls emit shares a table with the keys either emits,
  // so overlapping reads are one table, not one per exact set of polls.
  it("draws keys whose reads overlap as one table", () => {
    const api = { endpoint: "api", poll: "ports" };
    const groups = instanceGroups([
      key("link-state", "property", [api, ...ports], [row("ge1", "up")]),
      key("link-speed", "metric", ports, [row("ge1", 1000)]),
      key("port-mode", "property", [api], [row("ge1", "access")]),
    ]);
    expect(groups.map((g) => g.keys.map((k) => k.key))).toEqual([["link-state", "link-speed", "port-mode"]]);
    expect(groups[0].noun).toBe("port");
  });

  // A group's table reads, which the remove sends (the ruling of
  // 2026-11-30 on #2910): every poll its keys' rows come from, once.
  it("names a group's table reads, each once", () => {
    const api = { endpoint: "api", poll: "ports" };
    const groups = instanceGroups([key("link-state", "property", [api, ...ports], []), key("link-speed", "metric", ports, [])]);
    expect(groups[0].reads).toEqual([{ endpoint: "api", poll: "ports" }, { endpoint: "snmp", poll: "ports" }]);
  });
});
