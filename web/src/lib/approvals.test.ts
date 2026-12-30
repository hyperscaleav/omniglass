import { describe, expect, it } from "vitest";
import { disagreeing, evidenceWords, type ProposedConnection } from "./approvals";

// A proposed connection (#2875): its evidence in an operator's words, and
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
  const p = { upstream_port: "ge1", evidence: [{ table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "b", port: "ge1" }, { table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "m", port: "ge3" }] } as unknown as ProposedConnection;
  it("names the entries that put the component on another port", () => {
    expect(disagreeing(p).map((e) => e.port)).toEqual(["ge3"]);
  });
});
