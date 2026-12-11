import { describe, it, expect } from "vitest";
import type { OutpostBindingBody, PlacementBody } from "../api/api.gen";
import { SERVER_PIN } from "./outposts";
import { bindingBody, collectorPhrase, inheritedLabel, placementPhrase, resolveLocationPlacement } from "./placement";

const loc = (id: string, name: string, parent_id?: string) => ({ id, name, parent_id });
const campus = loc("l1", "campus-a");
const building = loc("l2", "building-1", "l1");
const floor = loc("l3", "floor-2", "l2");
const locations = [campus, building, floor];

const binding = (owner_kind: OutpostBindingBody["owner_kind"], owner_id: string | undefined, owner_name: string | undefined, outpost?: string): OutpostBindingBody =>
  ({ id: `b-${owner_name ?? "platform"}`, owner_kind, owner_id, owner_name, outpost }) as OutpostBindingBody;

describe("placement words", () => {
  it("names the collector and where the choice was set", () => {
    const p: PlacementBody = { outpost: "outpost-a", source: "location", source_name: "Campus A" };
    expect(placementPhrase(p)).toBe("outpost-a, set at the location Campus A");
    expect(collectorPhrase({})).toBe("the server");
    expect(placementPhrase({ source: "default" })).toBe("the server (the default)");
    expect(placementPhrase({ source: "platform", outpost: "hq" })).toBe("hq, set for the whole platform");
    expect(placementPhrase({ source: "component", outpost: "hq", source_name: "codec-1" })).toBe("hq, set on the component codec-1");
    expect(placementPhrase({ source: "pin", outpost: "hq" })).toBe("hq, pinned on the endpoint");
    expect(placementPhrase({ source: "location" })).toBe("the server, set at a location you cannot open");
  });

  it("labels the no-pin choice with what it resolves to", () => {
    expect(inheritedLabel({ outpost: "outpost-a", source: "location", source_name: "Campus A" })).toBe("Use what it inherits: outpost-a, set at the location Campus A");
    expect(inheritedLabel({ source: "default" })).toBe("Use what it inherits: the server (the default)");
    expect(inheritedLabel(undefined)).toBe("Use what it inherits");
  });

  it("turns a picker value into the binding body", () => {
    expect(bindingBody(SERVER_PIN)).toEqual({ server_collects: true });
    expect(bindingBody("outpost-a")).toEqual({ outpost: "outpost-a" });
  });
});

describe("resolveLocationPlacement", () => {
  it("is the server by default with nothing bound", () => {
    expect(resolveLocationPlacement("l3", locations, [])).toEqual({ source: "default" });
  });

  it("takes the nearest location binding up the tree", () => {
    const bs = [binding("location", "l1", "campus-a", "outpost-a"), binding("location", "l2", "building-1", "outpost-b")];
    expect(resolveLocationPlacement("l3", locations, bs)).toEqual({ outpost: "outpost-b", source: "location", source_id: "l2", source_name: "building-1" });
    expect(resolveLocationPlacement("l1", locations, bs)).toEqual({ outpost: "outpost-a", source: "location", source_id: "l1", source_name: "campus-a" });
  });

  it("falls back to the platform binding, and a server binding says the server", () => {
    expect(resolveLocationPlacement("l3", locations, [binding("platform", undefined, undefined, "hq")])).toEqual({ outpost: "hq", source: "platform" });
    const bs = [binding("platform", undefined, undefined, "hq"), binding("location", "l2", "building-1", undefined)];
    expect(resolveLocationPlacement("l3", locations, bs)).toEqual({ source: "location", source_id: "l2", source_name: "building-1" });
  });

  it("is the default with no location chosen", () => {
    expect(resolveLocationPlacement("", locations, [binding("platform", undefined, undefined, "hq")])).toEqual({ outpost: "hq", source: "platform" });
  });

  it("does not loop on a parent cycle", () => {
    const a = loc("a", "a", "b");
    const b = loc("b", "b", "a");
    expect(resolveLocationPlacement("a", [a, b], [])).toEqual({ source: "default" });
  });
});
