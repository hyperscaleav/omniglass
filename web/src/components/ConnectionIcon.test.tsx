import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import ConnectionIcon, { CONNECTION_ICONS, pointsSomewhere } from "./ConnectionIcon";
import { CONNECTION_KINDS } from "../lib/connections.gen";
import { joinedBy } from "../lib/joined";

// Every way the list can say two things are joined: the catalog's kinds, and the three
// that are not a cable.
const WAYS = [...CONNECTION_KINDS.map((k) => k.name), "manages", "schedules", "host"];

const drawing = (way: string) => render(() => <ConnectionIcon way={way} />).container.querySelector("svg")?.innerHTML ?? "";

describe("the icon for each way of being joined", () => {
  it("has one for every kind in the catalog, and for managed, scheduled and hosted", () => {
    expect(WAYS.filter((w) => !CONNECTION_ICONS[w])).toEqual([]);
    for (const w of WAYS) expect(drawing(w)).not.toBe("");
  });

  it("differs from every other by its shape", () => {
    expect(new Set(WAYS.map(drawing)).size).toBe(WAYS.length);
  });

  it("points an arrow for a cable only where one end feeds the other", () => {
    for (const k of CONNECTION_KINDS) expect([k.name, pointsSomewhere(k.name)]).toEqual([k.name, !!joinedBy(k.name, "up").hint]);
    expect(["manages", "schedules", "host"].map(pointsSomewhere)).toEqual([true, true, true]);
  });
});
