import { describe, expect, it } from "vitest";
import { joinStars } from "./driver_stars";
import { starredKeys } from "./lane_picks";

const star = (key: string, lane: "metric" | "property") => ({ key, lane, namespace: "builtin" });
const drivers = [
  { id: "d-codec", stars: [star("call-state", "property"), star("participant-count", "metric")] },
  { id: "d-display", stars: [star("power-state", "property"), star("call-state", "property"), star("temperature", "metric")] },
  { id: "d-idle", stars: [star("uptime", "metric")] },
  { id: "d-none", stars: null },
];

describe("joinStars", () => {
  it("joins the running drivers' stars in endpoint order, then star order, each key once", () => {
    expect(joinStars(drivers, ["d-display", "d-codec"]).map((s) => s.key)).toEqual(["power-state", "call-state", "temperature", "participant-count"]);
  });

  it("reads only the drivers the component runs", () => {
    expect(joinStars(drivers, ["d-codec"]).map((s) => s.key)).toEqual(["call-state", "participant-count"]);
  });

  it("is empty for no running driver, an unknown one, or one that stars nothing", () => {
    expect(joinStars(drivers, [])).toEqual([]);
    expect(joinStars(drivers, ["d-gone", "d-none"])).toEqual([]);
    expect(joinStars([], ["d-codec"])).toEqual([]);
  });

  it("carries each key's lane", () => {
    expect(joinStars(drivers, ["d-codec"])).toEqual([
      { key: "call-state", lane: "property" },
      { key: "participant-count", lane: "metric" },
    ]);
  });
});

describe("starredKeys", () => {
  it("splits the joined stars into the Timeline's two lanes", () => {
    expect(starredKeys(joinStars(drivers, ["d-display", "d-codec"]))).toEqual({
      properties: ["power-state", "call-state"],
      metrics: ["temperature", "participant-count"],
    });
  });

  it("is empty with no stars", () => {
    expect(starredKeys([])).toEqual({ properties: [], metrics: [] });
  });
});
