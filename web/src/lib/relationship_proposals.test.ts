import { describe, it, expect } from "vitest";
import type { ApprovalBody } from "../api/api.gen";
import { disagreeing, evidenceWords, proposalOf, proposalSentence, type Proposal } from "./relationship_proposals";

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
  const p = {
    upstream_instance: "ge1",
    evidence: [
      { table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: "b", port: "ge1" },
      { table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "m", port: "ge3" },
    ],
  } as unknown as Proposal;
  it("names the entries that put the component on another port", () => {
    expect(disagreeing(p).map((e) => e.port)).toEqual(["ge3"]);
  });
});

const approval = (over: Record<string, unknown> = {}): ApprovalBody =>
  ({
    id: "a1",
    kind: "relationship_proposal",
    state: "waiting",
    can_approve: true,
    evidence: [],
    details: {
      relationship: {
        type: "connection",
        upstream: "switch-1",
        upstream_label: "Core switch",
        upstream_id: "U",
        upstream_instance: "ge1",
        upstream_row: "port",
        downstream: "bar-a",
        downstream_id: "D",
        downstream_kind: "component",
        ...over,
      },
    },
  }) as unknown as ApprovalBody;

describe("proposalOf", () => {
  it("reads a proposed relationship between two components, whatever its type", () => {
    expect(proposalOf(approval())).toMatchObject({ id: "a1", type: "connection", upstream: "switch-1", upstream_instance: "ge1", downstream_id: "D", can_approve: true });
    expect(proposalOf(approval({ type: "power", upstream_instance: "3", upstream_row: "outlet" }))?.type).toBe("power");
  });
  it("leaves out an item that is not a relationship of a component", () => {
    expect(proposalOf(approval({ downstream_kind: "system" }))).toBeNull();
    expect(proposalOf({ ...approval(), details: {} } as unknown as ApprovalBody)).toBeNull();
  });
});

describe("proposalSentence", () => {
  const p = proposalOf(approval())!;
  it("reads from the downstream's side in the catalog's verb, naming the row it is on", () => {
    expect(proposalSentence(p, "connected through")).toBe("bar-a connected through Core switch on port ge1");
  });
  it("names no row for a proposal that is on none", () => {
    expect(proposalSentence({ ...p, upstream_instance: undefined }, "runs on")).toBe("bar-a runs on Core switch");
  });
});
