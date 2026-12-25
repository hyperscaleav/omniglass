import { describe, expect, it } from "vitest";
import { joinRows, joinedCounts, joinedWords, orderRows, rowHas, type ListedRow } from "./joined";
import type { Dependencies, Dependency } from "./dependencies";
import type { Relationship } from "./relationships";
import { uuidFor } from "./testids";

const CODEC = uuidFor("codec");
const PLATFORM = uuidFor("platform");

const rel = (over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor(`r-${over.value ?? "dev-1"}-${over.type ?? "manages"}`), type: "manages", by: "hand",
    upstream_kind: "component", upstream: "platform", upstream_label: "UCC Platform", upstream_id: PLATFORM, upstream_verb: "manages",
    downstream_kind: "component", downstream: "codec", downstream_id: CODEC, downstream_verb: "managed by",
    key: "ucc-device-id", value: "dev-1", comes_through: ["values", "commands"], created_at: "2026-12-01T00:00:00Z", ...over,
  }) as Relationship;
const edge = (component: string, upstream: string, kind: Dependency["kind"], over: Partial<Dependency> = {}): Dependency =>
  ({ component, component_id: uuidFor(component), upstream, upstream_id: uuidFor(upstream), kind, created_at: "2026-12-01T00:00:00Z", ...over });
const deps = (over: Partial<Dependencies>): Dependencies => ({ component: "codec", upstreams: [], dependents: [], hidden: 0, ...over });
const says = (rows: { other: { name: string }; verb: string; on: string }[]) => rows.map((r) => `${joinedWords(r)}: ${r.other.name}`);

describe("joinRows", () => {
  it("has a row from each read, with the record and what comes through on a managed one alone", () => {
    const rows = joinRows("component", CODEC, [rel()], deps({ upstreams: [edge("codec", "pdu", "power", { outlet: "1" })] }));
    expect(says(rows)).toEqual(["managed by: platform", "power from, outlet 1: pdu"]);
    expect(rows.map((r) => [r.record, r.through])).toEqual([["dev-1", "Values and commands"], ["", ""]]);
    expect(rows.map((r) => [!!r.end, !!r.edge])).toEqual([[true, false], [false, true]]);
  });

  it("words every kind from this side, both ways, with its outlet, port or role", () => {
    const up = [edge("codec", "a", "power", { outlet: "3" }), edge("codec", "b", "path", { port: "ge3" }), edge("codec", "c", "host"), edge("codec", "d", "signal", { role: "media" })];
    const down = [edge("e", "codec", "power", { outlet: "4" }), edge("f", "codec", "path", { port: "ge4" }), edge("g", "codec", "host"), edge("h", "codec", "signal", { role: "audio" })];
    const rows = joinRows("component", CODEC, [], deps({ upstreams: up, dependents: down }));
    expect(says(rows)).toEqual([
      "power from, outlet 3: a", "path through, port ge3: b", "hosted by: c", "signal from, media: d",
      "power to, outlet 4: e", "path for, port ge4: f", "hosts: g", "signal to, audio: h",
    ]);
    expect(rows.map((r) => r.relies)).toEqual([true, true, true, true, false, false, false, false]);
  });

  it("reads manages and schedules from the managing component's side too", () => {
    const rows = joinRows("component", PLATFORM, [rel(), rel({ type: "schedules", upstream_verb: "schedules", downstream_verb: "scheduled by", downstream_kind: "system", downstream: "room", downstream_id: uuidFor("room"), value: "cal-1" })], undefined);
    expect(says(rows)).toEqual(["manages: codec", "schedules: room"]);
    expect(rows.every((r) => !r.relies)).toBe(true);
    // A system is only ever the one managed or scheduled.
    expect(says(joinRows("system", uuidFor("room"), [rel({ downstream_kind: "system", downstream: "room", downstream_id: uuidFor("room") })], undefined))).toEqual(["managed by: platform"]);
  });

  it("has a row for each way one thing is joined, and one row for one way known by two records", () => {
    const rows = joinRows("component", CODEC, [rel(), rel({ value: "zr-9", key: "ucc-room-id" })], deps({ upstreams: [edge("codec", "platform", "host"), edge("codec", "platform", "path")] }));
    expect(says(rows)).toEqual(["managed by: platform", "hosted by: platform", "path through: platform"]);
    expect(rows[0]!.record).toBe("dev-1, zr-9");
    expect(new Set(rows.map((r) => r.key)).size).toBe(3);
  });

  it("keeps the rows of the read that answered when the other did not", () => {
    expect(says(joinRows("component", CODEC, undefined, deps({ upstreams: [edge("codec", "pdu", "power", { outlet: "1" })] })))).toEqual(["power from, outlet 1: pdu"]);
    expect(says(joinRows("component", CODEC, [rel()], undefined))).toEqual(["managed by: platform"]);
    expect(joinRows("component", CODEC, undefined, undefined)).toEqual([]);
  });
});

describe("joinedCounts", () => {
  it("counts the rows of each list, so a thing joined in two ways counts twice, as it shows", () => {
    const rows = joinRows("component", PLATFORM, [rel(), rel({ downstream_kind: "system", downstream: "room", downstream_id: uuidFor("room"), value: "zr-1" })], deps({ dependents: [edge("codec", "platform", "host")] }));
    expect(joinedCounts(rows)).toEqual({ systems: 1, components: 2 });
  });
});

const listed = (name: string, relies: boolean, over: Partial<ListedRow> = {}): ListedRow =>
  ({ key: `${name}${over.verb ?? ""}`, other: { kind: "component", id: uuidFor(name), name }, verb: "manages", on: "", relies, record: "", through: "", label: name, where: "", ...over });

describe("orderRows", () => {
  it("puts what this page relies on first, then the rest, by name in each", () => {
    const rows = [listed("Bar 10", false), listed("Switch", true), listed("Bar 2", false), listed("PDU", true)];
    expect(orderRows(rows).map((r) => r.label)).toEqual(["PDU", "Switch", "Bar 2", "Bar 10"]);
  });

  it("orders one name by its place, and two rows of one thing by how they are joined", () => {
    const rows = [listed("Bar", false, { where: "Hq / Huddle 2" }), listed("Bar", false, { where: "Hq / Huddle 1", verb: "path for" }), listed("Bar", false, { where: "Hq / Huddle 1", verb: "hosts" })];
    expect(orderRows(rows).map((r) => `${r.where} ${r.verb}`)).toEqual(["Hq / Huddle 1 hosts", "Hq / Huddle 1 path for", "Hq / Huddle 2 manages"]);
  });
});

describe("rowHas", () => {
  it("finds the name, the label, the place, the record and the words for the relationship", () => {
    const row = listed("sw-1", true, { label: "Network Switch", where: "Hq / Floor 2", record: "dev-9", verb: "path through", on: "port ge3" });
    for (const text of ["sw-1", "network", "floor 2", "DEV-9", "path through", "port ge3", "through, port", " "]) expect(rowHas(row, text)).toBe(true);
    expect(rowHas(row, "power")).toBe(false);
  });
});
