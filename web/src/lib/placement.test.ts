import { describe, it, expect } from "vitest";
import type { PlacementBody } from "../api/api.gen";
import { SERVER_PIN } from "./outposts";
import { bindingBody, collectorPhrase, inheritedLabel, placementSource } from "./placement";
import { sourceWords } from "./cascade";

describe("placement words", () => {
  it("names where the choice was set as a resolved source", () => {
    const p: PlacementBody = { outpost: "outpost-a", source: "location", source_id: "u1", source_name: "campus-a", source_label: "Campus A" };
    expect(sourceWords(placementSource(p))).toBe("Set at Campus A");
    expect(placementSource(p)).toMatchObject({ kind: "location", id: "u1", here: false });
    expect(collectorPhrase({})).toBe("the server");
    expect(sourceWords(placementSource({ source: "default" }))).toBe("The default");
    expect(sourceWords(placementSource({ source: "platform", outpost: "hq" }))).toBe("Set for the whole platform");
    expect(sourceWords(placementSource({ source: "pin", outpost: "hq" }))).toBe("Pinned on this endpoint");
    expect(sourceWords(placementSource({ source: "driver", source_id: "d1", source_name: "kestrel-api", source_label: "Kestrel API" }))).toBe("Set by the driver Kestrel API");
    expect(sourceWords(placementSource({ source: "driver" }))).toBe("Set by the driver");
  });

  it("says this owner when the binding is on the owner being read", () => {
    const p: PlacementBody = { outpost: "edge-hq", source: "location", source_name: "hq", source_label: "Headquarters" };
    expect(sourceWords(placementSource(p, "location"))).toBe("Set at this location");
    expect(sourceWords(placementSource({ outpost: "edge-hq", source: "component" }, "component"))).toBe("Set on this component");
    expect(sourceWords(placementSource(p, "component"))).toBe("Set at Headquarters");
  });

  it("labels the no-pin choice with the name it resolves to", () => {
    expect(inheritedLabel({ outpost: "outpost-a", source: "location", source_name: "campus-a", source_label: "Campus A" })).toBe("Use what it inherits: outpost-a");
    expect(inheritedLabel({ source: "default" })).toBe("Use what it inherits: the server");
    expect(inheritedLabel(undefined)).toBe("Use what it inherits");
  });

  it("turns a picker value into the binding body", () => {
    expect(bindingBody(SERVER_PIN)).toEqual({ server_collects: true });
    expect(bindingBody("outpost-a")).toEqual({ outpost: "outpost-a" });
  });
});
