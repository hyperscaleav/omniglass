import { describe, it, expect } from "vitest";
import { distantHolders, groupDependents, dependencyChoices, refusalWords, upstreamHolds, kindLabel, evidenceWords, disagreeing, dependencyOf, type Proposal } from "./dependencies";
import type { Component } from "./components";
import { uuidFor } from "./testids";
import type { Reachability } from "./reachability";

const c = (id: string, name: string, label?: string, product?: string): Component => ({ id, name, label, product, system_count: 0 });
const fleet = [c("1", "switch-1", "Core switch"), c("2", "bar-a", undefined, "kestrel"), c("3", "pdu-1", "Rack PDU")];

describe("dependencyChoices", () => {
  it("never offers the component itself, by uuid or by name", () => {
    expect(dependencyChoices(fleet, "1", "").map((x) => x.name)).toEqual(["bar-a", "pdu-1"]);
    expect(dependencyChoices(fleet, "switch-1", "").map((x) => x.name)).toEqual(["bar-a", "pdu-1"]);
  });
  it("filters on label, name or product, ignoring case", () => {
    expect(dependencyChoices(fleet, "x", "PDU").map((x) => x.name)).toEqual(["pdu-1"]);
    expect(dependencyChoices(fleet, "x", "kestrel").map((x) => x.name)).toEqual(["bar-a"]);
    expect(dependencyChoices(fleet, "x", "zzz")).toEqual([]);
  });
});

describe("refusalWords", () => {
  it("keeps the server's reason on a refusal", () => {
    expect(refusalWords({ status: 422, detail: "would close a cycle" })).toBe("Refused: would close a cycle");
    expect(refusalWords({ status: 409, detail: "already depends" })).toBe("already depends");
    expect(refusalWords({ status: 403, detail: "out of scope" })).toBe("Not allowed: out of scope");
    expect(refusalWords({ status: 404 })).toMatch(/^Not found/);
  });
});

describe("upstreamHolds", () => {
  it("collects the sources of upstream gate reasons only", () => {
    const reach = {
      component: "x",
      endpoints: [
        { gate_reasons: [{ kind: "unreachable", source: "t", since: "" }, { kind: "upstream", source: "u1", since: "", component: "switch-1" }] },
        { gate_reasons: null },
      ],
    } as unknown as Reachability;
    expect([...upstreamHolds(reach)]).toEqual([["u1", "switch-1"]]);
    expect(upstreamHolds(undefined).size).toBe(0);
  });

  it("keeps a hold whose holder the reader may not open, unnamed (#3040)", () => {
    const reach = { component: "x", endpoints: [{ gate_reasons: [{ kind: "upstream", source: "", since: "" }] }] } as unknown as Reachability;
    expect([...upstreamHolds(reach)]).toEqual([["", ""]]);
    const held = distantHolders(upstreamHolds(reach), [{ upstream_id: uuidFor("sw") }]);
    expect(held.map((h) => [h.id, h.name])).toEqual([["", ""]]);
  });
});

it("kindLabel falls back to the raw kind", () => {
  expect(kindLabel("power")).toBe("Power");
  expect(kindLabel("x")).toBe("x");
});

describe("groupDependents", () => {
  it("folds a dependent's edges into one row with each kind, ordered by name", () => {
    const e = (id: string, name: string, kind: "host" | "path" | "power") =>
      ({ component: name, component_id: id, upstream: "bar", upstream_id: "b", kind, created_at: "" }) as never;
    const rows = groupDependents([e("p", "panel-1", "host"), e("d", "display-1", "path"), e("p", "panel-1", "path")]);
    expect(rows.map((r) => [r.name, r.kinds])).toEqual([["display-1", ["path"]], ["panel-1", ["host", "path"]]]);
  });
});

describe("distantHolders", () => {
  it("names a holder that is not a direct upstream (the root of a chain)", () => {
    const core = uuidFor("core");
    const sw = uuidFor("sw");
    const holds = new Map([[core, "core-switch"], [sw, "switch-1"]]);
    expect(distantHolders(holds, [{ upstream_id: sw }])).toEqual([{ id: core, name: "core-switch" }]);
    expect(distantHolders(new Map(), [])).toEqual([]);
  });
});

// A switch port's proposal (#2875): its evidence in an operator's words, and
// whether an entry puts the component on another port than the one proposed.
describe("evidenceWords", () => {
  it("says what each table entry shows, in words, with the table named", () => {
    expect(evidenceWords({ table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "boi-bar", port: "ge1" })).toEqual({
      source: "LLDP neighbor",
      words: "the neighbor on ge1 names itself boi-bar",
    });
    expect(evidenceWords({ table: "lldpRemTable", row: "0.1.1", field: "lldpRemChassisId", value: "02:00:00:00:00:01", port: "ge1" }).words).toBe(
      "the neighbor on ge1 has the chassis ID 02:00:00:00:00:01, this component's MAC address",
    );
    expect(evidenceWords({ table: "dot1qTpFdbTable", row: "1.2.0.0.0.0.1", field: "dot1qTpFdbAddress", value: "02:00:00:00:00:01", port: "ge3" })).toEqual({
      source: "Forwarding table",
      words: "learned this component's MAC address 02:00:00:00:00:01 on ge3",
    });
  });
  it("falls back to the raw entry for a table it does not know", () => {
    expect(evidenceWords({ table: "cdpCacheTable", row: "7", field: "cdpCacheDeviceId", value: "x" })).toEqual({ source: "cdpCacheTable", words: "cdpCacheDeviceId 7 is x" });
  });
});

describe("disagreeing", () => {
  const p = { port: "ge1", evidence: [{ table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "b", port: "ge1" }, { table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "m", port: "ge3" }] } as unknown as Proposal;
  it("names the entries that put the component on another port", () => {
    expect(disagreeing(p).map((e) => e.port)).toEqual(["ge3"]);
  });
});

// The panel shows four relationship types in its own words (#3634); the
// Relationships panel shows the other two.
describe("dependencyOf", () => {
  const rel = (type: string, over = {}) =>
    ({ id: "r", type, upstream: "u", upstream_id: "U", downstream: "d", downstream_id: "D", ...over }) as never;
  it("reads each type in the panel's words, the instance as an outlet or a port", () => {
    expect(dependencyOf(rel("power", { upstream_instance: "3" }))).toMatchObject({ kind: "power", outlet: "3", component: "d", component_id: "D", upstream: "u", upstream_id: "U" });
    expect(dependencyOf(rel("connection", { upstream_instance: "ge1" }))).toMatchObject({ kind: "path", port: "ge1", outlet: undefined });
    expect(dependencyOf(rel("host"))).toMatchObject({ kind: "host", outlet: undefined, port: undefined });
    expect(dependencyOf(rel("signal", { carries: "media" }))).toMatchObject({ kind: "signal", role: "media" });
  });
  it("leaves out what the Relationships panel shows", () => {
    expect(dependencyOf(rel("observation"))).toBeNull();
    expect(dependencyOf(rel("management"))).toBeNull();
  });
});
