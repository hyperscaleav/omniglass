import { describe, expect, it } from "vitest";
import type { Approval } from "./approvals";
import type { Proposal } from "./dependencies";
import { buildPredicate, type Chip } from "./predicate";
import { COUNTS, FILTER_KEYS, childLineKey, countRows, gridRows, orderShown, pendingCount, relationshipTree, type GridSource, type ShownRow, type TreeSystem } from "./relationship_tree";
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
  ({ id: "p1", kind: "network-link", component: "codec-1", component_id: "C1", upstream: "sw-1", upstream_id: "SW", upstream_port: "gi1/0/3", evidence: [], proposed_at: "2026-12-20T09:00:00Z", ...over }) as Proposal;
const record = (over: Partial<UnmatchedRecord>): UnmatchedRecord =>
  ({ key: "ucc-device-id", value: "D9", relationship_type: "manages", downstream_kind: "component", count: 3, says: [], keys_carried: [], values: [], first_heard_at: "", last_heard_at: "", ...over }) as UnmatchedRecord;

const from = (over: Partial<GridSource>): GridSource => ({ kind: "component", id: "P", ...over });
const brief = (s: GridSource) => gridRows(s).map((r) => [r.state, r.kind ?? "", r.other?.name ?? "", r.verb, r.on, r.record].join("|"));

describe("gridRows", () => {
  it("is every link, every pending thing and every record linked to nothing, in one list", () => {
    expect(
      brief(from({ relationships: [rel({})], dependencies: { component: "ucc", upstreams: [], dependents: [] }, approvals: [approval({})], proposals: [], unmatched: [record({})] })),
    ).toEqual(["linked|component|codec-1|manages||D1", "pending|component|c2|manages||D2", "unmatched|component||||D9"]);
  });

  it("reads a pending link from this page: a codec's row names the platform that would manage it", () => {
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

  it("knows a pending record is for a system by what approving it takes, when no choice can be named", () => {
    const [row] = gridRows(from({ approvals: [approval({ choices: [], permissions: [{ end: "downstream", permission: "system:update" }] })] }));
    expect(row!.kind).toBe("system");
  });

  it("reads a proposed connection from either end, with its port", () => {
    expect(brief(from({ id: "C1", proposals: [proposal({})] }))).toEqual(["pending|component|sw-1|connected to|port gi1/0/3|"]);
    expect(brief(from({ id: "SW", proposals: [proposal({})] }))).toEqual(["pending|component|codec-1|connected to|on port gi1/0/3|"]);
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

const keep = (chips: Chip[], all = rows()) => all.filter(buildPredicate(FILTER_KEYS, chips));
const chip = (key: string, value: string, op: Chip["op"] = "eq"): Chip => ({ key, op, values: [value] });

describe("orderShown", () => {
  it("puts what is pending first, then the unmatched, then the links, what this page relies on ahead and systems before components", () => {
    const shown = [...rows(), { ...rows()[0]!, key: "by", label: "z-platform", relies: true }];
    expect(orderShown(shown).map((r) => r.label)).toEqual(["c2", "", "Rally Bar", "z-platform", "room", "codec-1"]);
  });

  // What is on this device's ports or outlets, by device name and port, as the list reads it.
  const plugged = (name: string, port?: string, over: Partial<Relationship> = {}): Relationship =>
    rel({ id: `${name}:${port}`, type: "connection", kind: "network-link", upstream_id: "P", upstream_port: port, downstream: name, downstream_id: name, key: undefined, value: undefined, ...over });
  const order = (s: Partial<GridSource>) => orderShown(gridRows(from(s)).map((r) => ({ ...r, label: r.other?.name ?? "", where: "" }))).map((r) => `${r.label} ${r.on}`.trim());

  it("runs what is on a device's ports in port order, counting numbers as numbers, whatever each device is called", () => {
    expect(order({ relationships: [plugged("a", "Gi1/0/10"), plugged("b", "Gi1/0/2"), plugged("c", "Gi2/0/1"), plugged("d", "Gi1/0/1")] })).toEqual([
      "d on port Gi1/0/1", "b on port Gi1/0/2", "a on port Gi1/0/10", "c on port Gi2/0/1",
    ]);
    const cord = { kind: "power-cord" } as const;
    expect(order({ relationships: [plugged("a", "10", cord), plugged("b", "2", cord), plugged("c", "1", cord)] })).toEqual(["c from outlet 1", "b from outlet 2", "a from outlet 10"]);
  });

  it("puts two devices on one port by name, and what names no port after the ports", () => {
    expect(order({ relationships: [plugged("a"), plugged("z", "ge1"), plugged("m", "ge1"), plugged("b", "ge2"), rel({ downstream: "aa" })] })).toEqual(["m on port ge1", "z on port ge1", "b on port ge2", "a", "aa"]);
  });

  it("keeps what feeds this device first, by name: that port is on the other one", () => {
    const feeds = (name: string, port: string) => plugged("p", port, { id: name, upstream: name, upstream_id: name, downstream_id: "P" });
    expect(order({ relationships: [plugged("a", "ge1"), feeds("sw-b", "ge1"), feeds("sw-a", "ge9")] })).toEqual(["sw-a port ge9", "sw-b port ge1", "a on port ge1"]);
  });

  it("runs what discovery found on its ports in port order too, after what else is pending", () => {
    const found = (name: string, port: string) => proposal({ id: name, component: name, component_id: name, upstream_id: "P", upstream_port: port });
    expect(order({ approvals: [approval({})], proposals: [found("a", "ge10"), found("b", "ge2")] })).toEqual(["c2", "b on port ge2", "a on port ge10"]);
  });
});

describe("relationshipTree", () => {
  const link = (id: string, over: Partial<Relationship> = {}): Relationship => rel({ id: `r-${id}`, downstream_id: id, downstream: id.toLowerCase(), value: `v-${id}`, ...over });
  const room = (id: string): Relationship => link(id, { downstream_kind: "system" });
  // Which system each component is in, by its id.
  const IN: Record<string, string[]> = { C1: ["S1"], C2: ["S1"], C3: ["S2"], C4: [], C5: ["S1", "S2"] };
  const system = (id: string): TreeSystem => ({ id, label: id.toLowerCase(), where: `HQ / ${id}` });
  const systemsOf = (id: string) => (IN[id] ?? []).map(system);
  const tree = (s: Partial<GridSource>, health: Record<string, string> = {}) =>
    relationshipTree(gridRows(from(s)).map((r) => ({ ...r, label: r.other?.name ?? r.record, where: "", health: r.other && health[r.other.id] })), systemsOf);
  const drawn = (s: Partial<GridSource>) => tree(s).map((n) => (n.children.length > 0 ? `${n.label} [${n.children.map((c) => c.label).join(" ")}]` : n.label));

  it("folds a system's linked components under it, and leaves one in no system at the end", () => {
    expect(drawn({ relationships: [link("C4"), link("C2"), room("S2"), link("C1"), room("S1"), link("C3")] })).toEqual(["s1 [c1 c2]", "s2 [c3]", "c4"]);
  });

  it("heads components whose system is not linked itself with that system, as no row of its own", () => {
    const [n] = tree({ relationships: [link("C3")] });
    expect([n!.label, n!.where, n!.row, n!.children.length]).toEqual(["s2", "HQ / S2", undefined, 1]);
  });

  it("shows a shared component under all of its systems when none is linked, whatever else is in one of them", () => {
    expect(drawn({ relationships: [link("C3"), link("C5")] })).toEqual(["s1 [c5]", "s2 [c3 c5]"]);
  });

  it("keeps what is pending and what is unmatched at the top, and says on the system that something in it is pending", () => {
    const s = { relationships: [room("S1"), room("S2"), link("C1")], approvals: [approval({ choices: [thing("C2")] })], unmatched: [record({})] };
    expect(drawn(s)).toEqual(["c2", "D9", "s1 [c1]", "s2"]);
    expect(tree(s).map((n) => n.pending)).toEqual([[], [], ["c2"], []]);
  });

  it("says an ambiguous match is pending in a system only when every candidate is in it", () => {
    const waits = (ids: string[]) => tree({ relationships: [room("S1"), room("S2")], approvals: [approval({ kind: "ambiguous_match", found: 2, choices: ids.map((x) => thing(x)) })] }).map((n) => n.pending.length);
    expect(waits(["C1", "C2"])).toEqual([0, 1, 0]);
    expect(waits(["C1", "C3"])).toEqual([0, 0, 0]);
  });

  it("folds a pending system's linked components under it, at the top", () => {
    expect(drawn({ relationships: [room("S2"), link("C1")], approvals: [approval({ choices: [thing("S1", "system")] })] })).toEqual(["s1 [c1]", "s2"]);
  });

  it("names what is folded there and degraded or out, and not what nothing has observed", () => {
    const all = tree({ relationships: [room("S1"), link("C1"), link("C2"), link("C5")] }, { C1: "outage", C2: "unknown", C5: "degraded" });
    expect(all.map((n) => n.unhealthy)).toEqual([["c1", "c5"]]);
  });

  it("keeps a row for each way a system is joined, its components under one of them", () => {
    expect(drawn({ relationships: [room("S1"), { ...room("S1"), id: "again", type: "schedules" }, link("C1")] })).toEqual(["s1 [c1]", "s1"]);
  });

  it("never folds what this page relies on, or what it is connected to", () => {
    const conn = (up: string, down: string) => rel({ id: `${up}-${down}`, type: "connection", kind: "network-link", upstream: up.toLowerCase(), upstream_id: up, downstream: down.toLowerCase(), downstream_id: down, key: undefined, value: undefined });
    expect(drawn({ relationships: [conn("C1", "P"), conn("P", "C2"), link("C3")] })).toEqual(["c1", "s2 [c3]", "c2"]);
  });
});

describe("a component in more than one system", () => {
  const link = (id: string, over: Partial<Relationship> = {}): Relationship => rel({ id: `r-${id}`, downstream_id: id, downstream: id.toLowerCase(), value: `v-${id}`, ...over });
  const room = (id: string): Relationship => link(id, { downstream_kind: "system" });
  const IN: Record<string, string[]> = { C1: ["S1"], C5: ["S1", "S2"], C6: ["S2", "S1"], C7: ["S3"], C8: ["S1", "S4"] };
  const system = (id: string): TreeSystem => ({ id, label: id.toLowerCase(), where: `HQ / ${id}` });
  const systemsOf = (id: string) => (IN[id] ?? []).map(system);
  const tree = (s: Partial<GridSource>, health: Record<string, string> = {}) =>
    relationshipTree(gridRows(from(s)).map((r) => ({ ...r, label: r.other?.name ?? r.record, where: "", health: r.other && health[r.other.id] })), systemsOf);
  const drawn = (s: Partial<GridSource>) => tree(s).map((n) => (n.children.length > 0 ? `${n.label} [${n.children.map((c) => c.label).join(" ")}]` : n.label));

  it("is under each of two linked systems, marked with the other, and is one row", () => {
    const t = tree({ relationships: [room("S1"), room("S2"), link("C5")] });
    const k = t[0]!.children[0]!.key;
    expect(t.map((n) => [n.label, n.children.map((c) => c.label), n.also])).toEqual([["s1", ["c5"], { [k]: ["s2"] }], ["s2", ["c5"], { [k]: ["s1"] }]]);
    expect(t[0]!.children[0]).toBe(t[1]!.children[0]);
  });

  it("is under the system that is linked when its other one is not, and heads no system of its own", () => {
    const t = tree({ relationships: [room("S2"), link("C5")] });
    expect(drawn({ relationships: [room("S2"), link("C5")] })).toEqual(["s2 [c5]"]);
    expect(t[0]!.also[t[0]!.children[0]!.key]).toEqual(["s1"]);
  });

  it("is under the system that is linked even when it is the second one of the component", () => {
    expect(drawn({ relationships: [room("S1"), link("C6")] })).toEqual(["s1 [c6]"]);
  });

  it("heads every system it is in when none of them is linked", () => {
    expect(drawn({ relationships: [link("C5")] })).toEqual(["s1 [c5]", "s2 [c5]"]);
  });

  it("is last, on its own, when it is in no system", () => {
    expect(drawn({ relationships: [link("C9"), room("S1")] })).toEqual(["s1", "c9"]);
  });

  it("names only the systems the reader can open: one it cannot open is left out", () => {
    // C8 is in S1 and S4; the reader's view has no S4.
    const view = (id: string) => (id === "C8" ? [system("S1")] : systemsOf(id));
    const t = relationshipTree(gridRows(from({ relationships: [room("S1"), link("C8")] })).map((r) => ({ ...r, label: r.other?.name ?? "", where: "" })), view);
    expect(t[0]!.also).toEqual({});
  });

  it("counts a failing one in each system it is in", () => {
    const t = tree({ relationships: [room("S1"), room("S2"), link("C5")] }, { C5: "outage" });
    expect(t.map((n) => n.unhealthy)).toEqual([["c5"], ["c5"]]);
  });

  it("says a pending record for it is pending on both systems", () => {
    const t = tree({ relationships: [room("S1"), room("S2")], approvals: [approval({ choices: [thing("C5")] })] });
    expect(t.map((n) => [n.label, n.pending])).toEqual([["c5", []], ["s1", ["c5"]], ["s2", ["c5"]]]);
  });

  it("says an ambiguous match is pending in the systems every candidate is in", () => {
    const t = tree({ relationships: [room("S1"), room("S2")], approvals: [approval({ kind: "ambiguous_match", found: 2, choices: [thing("C5"), thing("C1")] })] });
    expect(t.map((n) => n.pending.length)).toEqual([0, 1, 0]);
  });

  it("keeps a system inside a system as a row of its own, with the components in each", () => {
    // S3 is inside S1 here, as two linked systems: each folds only its own components.
    expect(drawn({ relationships: [room("S1"), room("S3"), link("C1"), link("C7")] })).toEqual(["s1 [c1]", "s3 [c7]"]);
  });

  it("gives each line of it a key of its own, and the row keeps the one that opens its panel", () => {
    const t = tree({ relationships: [room("S1"), room("S2"), link("C5")] });
    const keys = t.flatMap((n) => n.children.map((c) => childLineKey(n.key, c)));
    expect(new Set(keys).size).toBe(2);
    expect(new Set(t.flatMap((n) => n.children.map((c) => c.key))).size).toBe(1);
  });

  it("is one link in the counts", () => {
    const shown = gridRows(from({ relationships: [room("S1"), room("S2"), link("C5")] }));
    expect(countRows(shown)).toMatchObject({ systems: 2, components: 1 });
  });
});

describe("the chips", () => {
  const all = (): ShownRow[] => rows().map((r) => ({ ...r, health: r.other?.id === "C1" ? "outage" : undefined }));
  it.each([
    [[chip("status", "pending")], 1], [[chip("status", "unmatched")], 2], [[chip("status", "linked")], 2], [[chip("status", "outage")], 1],
    [[chip("kind", "system")], 2], [[chip("relationship", "manages")], 3], [[chip("location", "floor", "contains")], 1], [[chip("record", "d", "contains")], 4],
    [[chip("status", "linked"), chip("kind", "system")], 1],
  ])("%j leaves %i", (chips, n) => {
    expect(keep(chips as Chip[], all())).toHaveLength(n as number);
  });

  it("offers only the statuses, kinds and relationships some row has", () => {
    const values = (key: string) => FILTER_KEYS.find((k) => k.key === key)!.values!(all());
    expect([values("status"), values("kind"), values("relationship")]).toEqual([["linked", "outage", "pending", "unmatched"], ["component", "system"], ["manages"]]);
  });

  it.each([["codec-1", 1], ["manages", 3], ["D2", 1], ["sn2", 1], ["rally bar", 1], ["cisco codec", 1], ["nowhere", 0]])("finds a plain word in all a row says of itself: %s", (word, n) => {
    expect(keep([chip("name", word, "contains")])).toHaveLength(n);
  });
});

describe("the Overview's counts", () => {
  it("are what the tab shows with the chips each one opens it with", () => {
    const n = countRows(rows());
    expect(n).toEqual({ systems: 1, components: 1, pending: 1, unmatched: 2 });
    for (const c of COUNTS) expect(keep([...c.chips])).toHaveLength(n[c.place]);
  });

  it("count what is pending from the two reads, for the tab", () => {
    expect(pendingCount([approval({})], [proposal({})])).toBe(2);
    expect(pendingCount(undefined, undefined)).toBe(0);
  });
});
