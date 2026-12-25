import { describe, expect, it } from "vitest";
import type { Approval } from "./approvals";
import type { Proposal } from "./dependencies";
import { filterRows, gridCounts, gridRows, kindOptions, orderGrid, pendingCount, searchHas, stateOptions, type GridSource, type ShownRow } from "./relationship_grid";
import type { Relationship } from "./relationships";
import type { UnmatchedRecord } from "./service_records";

// The one grid of what a component or a system is joined to, or could be (#4036):
// links, what waits for approval, and records linked to nothing, as one list.
const rel = (over: Partial<Relationship>): Relationship =>
  ({ id: "r1", type: "manages", by: "hand", upstream_kind: "component", upstream: "ucc", upstream_id: "P", upstream_verb: "manages", downstream_kind: "component", downstream: "codec-1", downstream_id: "C1", downstream_verb: "managed by", key: "ucc-device-id", value: "D1", comes_through: ["values"], ...over }) as Relationship;
const thing = (id: string, kind: "component" | "system" = "component") => ({ kind, id, name: id.toLowerCase() });
const approval = (over: Partial<Approval>): Approval =>
  ({
    id: "a1", kind: "first_match", subject: { kind: "record", name: "D2", key: "ucc-device-id", label: "Cisco Codec" }, upstream: { ...thing("P"), label: "UCC Platform" },
    matched_on: { field: "Serial number", value: "SN2", components: [] }, choices: [thing("C2")], found: 1, more: false, current_hidden: false, can_approve: true,
    permissions: [{ end: "downstream", permission: "component:update" }], missing: [], locations: [], proposed_at: "2026-12-20T10:00:00Z", ...over,
  }) as Approval;
const proposal = (over: Partial<Proposal>): Proposal =>
  ({ id: "p1", kind: "path", component: "codec-1", component_id: "C1", upstream: "sw-1", upstream_id: "SW", port: "gi1/0/3", evidence: [], proposed_at: "2026-12-20T09:00:00Z", ...over }) as Proposal;
const record = (over: Partial<UnmatchedRecord>): UnmatchedRecord =>
  ({ key: "ucc-device-id", value: "D9", relationship_type: "manages", downstream_kind: "component", count: 3, says: [], keys_carried: [], values: [], first_heard_at: "", last_heard_at: "", ...over }) as UnmatchedRecord;

const from = (over: Partial<GridSource>): GridSource => ({ kind: "component", id: "P", ...over });
const brief = (s: GridSource) => gridRows(s).map((r) => [r.state, r.kind ?? "", r.other?.name ?? "", r.verb, r.on, r.record].join("|"));

describe("gridRows", () => {
  it("is every link, every thing that waits and every record linked to nothing, in one list", () => {
    expect(
      brief(from({ relationships: [rel({})], dependencies: { component: "ucc", upstreams: [], dependents: [], hidden: 0 }, approvals: [approval({})], proposals: [], unmatched: [record({})] })),
    ).toEqual(["linked|component|codec-1|manages||D1", "pending|component|c2|manages||D2", "unmatched|component||||D9"]);
  });

  it("reads a waiting link from this page: a codec's row names the platform that would manage it", () => {
    const [row] = gridRows(from({ id: "C2", approvals: [approval({})] }));
    expect([row!.other!.name, row!.verb, row!.kind, row!.record]).toEqual(["p", "managed by", "component", "D2"]);
    // Approving it there can only link it to the codec whose page it is.
    expect(row!.choice).toBe("C2");
  });

  it("leaves what an ambiguous record links to open on the platform, and settles it on a candidate's own page", () => {
    const a = approval({ kind: "ambiguous_match", choices: [thing("C2"), thing("C3")], found: 2 });
    const [onPlatform] = gridRows(from({ approvals: [a] }));
    expect([onPlatform!.other, onPlatform!.kind, onPlatform!.choice]).toEqual([undefined, "component", undefined]);
    const [onCodec] = gridRows(from({ id: "C3", approvals: [a] }));
    expect([onCodec!.other!.name, onCodec!.choice]).toEqual(["p", "C3"]);
  });

  it("knows a waiting record is for a system by what approving it takes, when no choice can be named", () => {
    const [row] = gridRows(from({ approvals: [approval({ choices: [], permissions: [{ end: "downstream", permission: "system:update" }] })] }));
    expect(row!.kind).toBe("system");
  });

  it("reads a proposed dependency from either end, with its port", () => {
    expect(brief(from({ id: "C1", proposals: [proposal({})] }))).toEqual(["pending|component|sw-1|path through|port gi1/0/3|"]);
    expect(brief(from({ id: "SW", proposals: [proposal({})] }))).toEqual(["pending|component|codec-1|path for|port gi1/0/3|"]);
  });

  it("gives an unmatched record the kind its driver says, and none when it does not say", () => {
    const rows = gridRows(from({ unmatched: [record({ downstream_kind: "system" }), record({ value: "D8", downstream_kind: undefined }), record({ value: "cal", relationship_type: "schedules", downstream_kind: undefined })] }));
    // A booking service's calendar is only ever about a system.
    expect(rows.map((r) => r.kind)).toEqual(["system", undefined, "system"]);
  });

  it("leaves out only the rows of a read that has not answered", () => {
    expect(brief(from({ approvals: [approval({})] }))).toHaveLength(1);
    expect(brief(from({}))).toEqual([]);
  });

  it("has a key for each row that no other row has", () => {
    const rows = gridRows(from({ relationships: [rel({ downstream_id: "C2", downstream: "c2" })], approvals: [approval({}), approval({ id: "a2" })], unmatched: [record({}), record({ key: "ucc-room-id" })] }));
    expect(new Set(rows.map((r) => r.key)).size).toBe(5);
  });
});

const rows = (): ShownRow[] =>
  gridRows(
    from({
      relationships: [rel({}), rel({ id: "r2", downstream_kind: "system", downstream: "room", downstream_id: "S1", value: "R1" })],
      approvals: [approval({})],
      unmatched: [record({ downstream_kind: "system" }), record({ value: "D8", downstream_kind: undefined, says: [{ key: "model-number", label: "Model", value: "Rally Bar" }] })],
    }),
  ).map((r) => ({ ...r, label: r.other?.name ?? r.what ?? "", where: r.other?.id === "S1" ? "HQ / Floor 1" : "" }));

describe("orderGrid", () => {
  it("puts what waits first, then what is linked, what this page relies on ahead, then what is linked to nothing", () => {
    const shown = [...rows(), { ...rows()[0]!, key: "by", label: "z-platform", relies: true }];
    expect(orderGrid(shown).map((r) => r.label)).toEqual(["c2", "z-platform", "codec-1", "room", "", "Rally Bar"]);
  });
});

describe("the filters", () => {
  it("counts each state and each kind, and says only those that have rows", () => {
    expect(stateOptions(rows(), "")).toEqual([
      { value: "", label: "All", count: 5 },
      { value: "linked", label: "Linked", count: 2 },
      { value: "pending", label: "Pending", count: 1 },
      { value: "unmatched", label: "Unmatched", count: 2 },
    ]);
    expect(kindOptions(rows(), "")).toEqual([
      { value: "", label: "All kinds", count: 5 },
      { value: "system", label: "Systems", count: 2 },
      { value: "component", label: "Components", count: 2 },
    ]);
  });

  it("counts under the other filter, so a number is always how many rows pressing it shows", () => {
    expect(kindOptions(rows(), "linked").map((o) => o.count)).toEqual([2, 1, 1]);
    expect(stateOptions(rows(), "system").map((o) => [o.value, o.count])).toEqual([["", 2], ["linked", 1], ["pending", 0], ["unmatched", 1]]);
    for (const s of stateOptions(rows(), "system")) expect(filterRows(rows(), s.value, "system")).toHaveLength(s.count);
    for (const k of kindOptions(rows(), "unmatched")) expect(filterRows(rows(), "unmatched", k.value)).toHaveLength(k.count);
  });

  it("offers no filter that would not narrow anything", () => {
    const linked = rows().filter((r) => r.state === "linked" && r.kind === "component");
    expect(stateOptions(linked, "")).toEqual([]);
    expect(kindOptions(linked, "")).toEqual([]);
  });

  it("shows a filter for a state with no rows as everything", () => {
    const linked = rows().filter((r) => r.state === "linked");
    expect(filterRows(linked, "pending", "")).toHaveLength(2);
    expect(filterRows(linked, "", "nonsense")).toHaveLength(2);
  });

  it("counts the Overview's four numbers as the grid would show them", () => {
    expect(gridCounts(rows())).toEqual({ systems: 1, components: 1, pending: 1, unmatched: 2 });
    expect(filterRows(rows(), "linked", "system")).toHaveLength(1);
  });

  it("counts what waits from the two reads, for the tab", () => {
    expect(pendingCount([approval({})], [proposal({})])).toBe(2);
    expect(pendingCount(undefined, undefined)).toBe(0);
  });
});

describe("searchHas", () => {
  it.each([
    ["codec-1", 1], ["floor 1", 1], ["manages", 3], ["D2", 1], ["sn2", 1], ["rally bar", 1], ["cisco codec", 1], ["", 5], ["nowhere", 0],
  ])("%s finds %i", (text, n) => {
    expect(rows().filter((r) => searchHas(r, text))).toHaveLength(n);
  });
});
