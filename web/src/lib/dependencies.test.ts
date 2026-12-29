import { describe, it, expect } from "vitest";
import { distantHolders, dependencyChoices, refusalWords, upstreamHolds, evidenceWords, disagreeing, portDown, type Proposal } from "./dependencies";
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
  const pairs = (hs: { id: string; name: string }[]) => hs.map((h) => [h.id, h.name]);

  it("collects the sources of upstream gate reasons only", () => {
    const reach = {
      component: "x",
      endpoints: [
        { gate_reasons: [{ kind: "unreachable", source: "t", since: "" }, { kind: "upstream", source: "u1", since: "", component: "switch-1" }] },
        { gate_reasons: null },
      ],
    } as unknown as Reachability;
    expect(pairs(upstreamHolds(reach))).toEqual([["u1", "switch-1"]]);
    expect(upstreamHolds(undefined)).toEqual([]);
  });

  it("names a holder the reader cannot open, with no id to link (#3869)", () => {
    const hold = (component?: string, component_label?: string) => ({ gate_reasons: [{ kind: "upstream", source: "", since: "", component, component_label }] });
    const reach = { component: "x", endpoints: [hold("core-1", "Core Switch"), hold("core-1", "Core Switch"), hold("pdu-1", "Rack PDU"), hold()] } as unknown as Reachability;
    const want = [["", "Core Switch"], ["", "Rack PDU"], ["", ""]];
    expect(pairs(upstreamHolds(reach))).toEqual(want);
    expect(pairs(distantHolders(upstreamHolds(reach), [{ id: uuidFor("sw"), name: "switch-1" }]))).toEqual(want);
  });
});

describe("distantHolders", () => {
  it("names a holder that is not a direct upstream (the root of a chain)", () => {
    const core = uuidFor("core");
    const sw = uuidFor("sw");
    const holds = [{ id: core, name: "core-switch" }, { id: sw, name: "switch-1" }];
    expect(distantHolders(holds, [{ id: sw, name: "switch-1" }])).toEqual([{ id: core, name: "core-switch" }]);
    expect(distantHolders([], [])).toEqual([]);
  });

  it("knows a holder the reader cannot open by its name, never by an empty id", () => {
    const unopened = (name: string, label?: string) => ({ id: "", name, label });
    const holds = [unopened("Rack PDU"), unopened("Core Switch"), unopened("")];
    expect(distantHolders(holds, [unopened("pdu-1", "Rack PDU")])).toEqual(holds.slice(1));
    expect(distantHolders(holds, [{ id: uuidFor("pdu"), name: "pdu-1", label: "Rack PDU" }])).toEqual(holds);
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
  const p = { upstream_port: "ge1", evidence: [{ table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "b", port: "ge1" }, { table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "m", port: "ge3" }] } as unknown as Proposal;
  it("names the entries that put the component on another port", () => {
    expect(disagreeing(p).map((e) => e.port)).toEqual(["ge3"]);
  });
});

describe("portDown", () => {
  it("is true only for a connection whose port the switch reports down", () => {
    expect(portDown({ upstream_port: "ge2", port_state: "down" })).toBe(true);
    expect(portDown({ upstream_port: "ge2", port_state: "up" })).toBe(false);
    expect(portDown({ upstream_port: "ge2", port_state: "unknown" })).toBe(false);
    expect(portDown({})).toBe(false);
  });
});
