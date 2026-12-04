import { describe, expect, it } from "vitest";
import { addAll, ownedPicks, laneDefault, parsePicks, serializePicks, starredKeys } from "./lane_picks";

describe("lane defaults", () => {
  it("starts empty while no driver stars a key", () => {
    expect(starredKeys([])).toEqual({ properties: [], metrics: [] });
    expect(laneDefault([], ["power", "input"])).toEqual([]);
  });

  it("shows the starred keys the owner has, in the lane's own order", () => {
    expect(laneDefault(["input", "ghost", "power"], ["power", "input", "volume"])).toEqual(["power", "input"]);
  });
});

describe("quick-adds", () => {
  it("adds every changed key to the shown ones, once, in lane order", () => {
    expect(addAll(["power"], ["input", "power"], ["input", "power", "volume"])).toEqual(["input", "power"]);
    expect(addAll([], ["volume"], ["input", "volume"])).toEqual(["volume"]);
  });

  it("drops a changed key the owner no longer has", () => {
    expect(addAll([], ["gone"], ["power"])).toEqual([]);
  });
});

describe("picks in the address", () => {
  it("round-trips a pick list", () => {
    expect(parsePicks(serializePicks(["a-b", "c"]))).toEqual(["a-b", "c"]);
  });

  it("reads no param as no pick yet, and an empty pick as a deliberate empty lane", () => {
    expect(parsePicks(undefined)).toBeUndefined();
    expect(serializePicks([])).toBe("-");
    expect(parsePicks("-")).toEqual([]);
  });

  it("takes the first of a repeated param and ignores blanks", () => {
    expect(parsePicks(["a,,b", "c"])).toEqual(["a", "b"]);
  });
});

describe("picks from an address", () => {
  it("drops a key the owner does not have, keeps lane order, and leaves no pick alone", () => {
    expect(ownedPicks(["ghost", "volume", "power"], ["power", "input", "volume"])).toEqual(["power", "volume"]);
    expect(ownedPicks([], ["power"])).toEqual([]);
    expect(ownedPicks(undefined, ["power"])).toBeUndefined();
  });
});
