import { describe, it, expect } from "vitest";
import { compareSnapshots, isPaged, listPaths, rowsOf } from "../e2e/upgradesnaplib.mjs";

const snap = (rows: Record<string, unknown>[], status = 200) => ({ status, rows });

describe("the lists a snapshot reads", () => {
  it("are the GET routes that need nothing filled in", () => {
    const doc = { paths: { "/systems": { get: {} }, "/systems/{id}": { get: {} }, "/search": { get: { parameters: [{ name: "q", required: true }] } }, "/views:watch": { get: {} }, "/users:import": { post: {} } } };
    expect(listPaths(doc)).toEqual(["/systems"]);
  });
  it("yield their rows whatever the wrapper is called", () => {
    expect(rowsOf({ $schema: "x", systems: [{ id: "1" }] })).toEqual([{ id: "1" }]);
    expect(rowsOf(null)).toEqual([]);
  });
});

describe("a list that may be one page of many", () => {
  const limited = { parameters: [{ name: "limit" }] };
  it("is one whose route takes a limit and does not say these are all", () => {
    expect(isPaged(limited, { entries: [{ id: "1" }] })).toBe(true);
    expect(isPaged(limited, { systems: [{ id: "1" }], total: 1 })).toBe(false);
    expect(isPaged({}, { tags: [{ id: "1" }] })).toBe(false);
  });
});

describe("comparing two snapshots", () => {
  it("names a row that is gone, a field that is gone, and one that changed", () => {
    const before = { "/systems": snap([{ id: "1", label: "Hall", impact: "outage", owner: "a" }, { id: "2", label: "Lobby" }]) };
    const after = { "/systems": snap([{ id: "1", label: "Hall", owner: "b" }]) };
    expect(compareSnapshots(before, after)).toEqual(["/systems: gone: Lobby", "/systems: impact field gone on 1 row(s), e.g. Hall", "/systems: owner changed on 1 row(s), e.g. Hall"]);
  });
  it("names a route that is gone or stopped answering", () => {
    expect(compareSnapshots({ "/a": snap([]), "/b": snap([]) }, { "/b": snap([], 500) })).toEqual(["/a: the route is gone", "/b: answered 200, now 500"]);
  });
  it("never calls a row gone when the list came back one page at a time", () => {
    const paged = (id: string) => ({ "/audit-log": { status: 200, rows: [{ id }], paged: true } });
    expect(compareSnapshots(paged("1"), paged("2"))).toEqual([]);
  });
  it("reports a changed setting that is a length of time or only looks like a clock", () => {
    const before = { "/a": snap([{ id: "1", label: "Hall", wait_seconds: 30, is_attached: true }]) };
    const after = { "/a": snap([{ id: "1", label: "Hall", wait_seconds: 60, is_attached: false }]) };
    expect(compareSnapshots(before, after)).toEqual(["/a: wait_seconds changed on 1 row(s), e.g. Hall", "/a: is_attached changed on 1 row(s), e.g. Hall"]);
  });
  it("reports a past moment that changed, since only history can lose one", () => {
    expect(compareSnapshots({ "/a": snap([{ id: "1", acknowledged_at: "x" }]) }, { "/a": snap([{ id: "1", acknowledged_at: null }]) })).toEqual(["/a: acknowledged_at changed on 1 row(s), e.g. 1"]);
  });
  it("says nothing of new rows, new fields or clocks", () => {
    const before = { "/a": snap([{ id: "1", updated_at: "x", last_seen: "x" }]) };
    const after = { "/a": snap([{ id: "1", updated_at: "y", last_seen: "y", extra: 1 }, { id: "2" }]) };
    expect(compareSnapshots(before, after)).toEqual([]);
  });
});
