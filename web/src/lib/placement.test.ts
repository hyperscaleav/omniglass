import { describe, it, expect } from "vitest";
import type { PlacementBody } from "../api/api.gen";
import { SERVER_PIN } from "./outposts";
import { bindingBody, collectorPhrase, inheritedLabel, placementLine, placementPhrase } from "./placement";

describe("placement words", () => {
  it("names the collector and where the choice was set, by the owner's display name", () => {
    const p: PlacementBody = { outpost: "outpost-a", source: "location", source_name: "campus-a", source_label: "Campus A" };
    expect(placementPhrase(p)).toBe("outpost-a, set at Campus A");
    expect(placementPhrase({ ...p, source_label: undefined })).toBe("outpost-a, set at campus-a");
    expect(collectorPhrase({})).toBe("the server");
    expect(placementPhrase({ source: "default" })).toBe("the server (the default)");
    expect(placementPhrase({ source: "platform", outpost: "hq" })).toBe("hq, set for the whole platform");
    expect(placementPhrase({ source: "component", outpost: "hq", source_name: "codec-1", source_label: "Codec 1" })).toBe("hq, set on Codec 1");
    expect(placementPhrase({ source: "pin", outpost: "hq" })).toBe("hq, pinned on the endpoint");
    expect(placementPhrase({ source: "location" })).toBe("the server, set at a location you cannot open");
  });

  it("reads as a line under its heading, with no repeated words", () => {
    expect(placementLine({ outpost: "edge-hq", source: "location", source_name: "hq", source_label: "Headquarters" })).toBe("edge-hq, set at Headquarters");
    expect(placementLine({ source: "default" })).toBe("The server (the default)");
    expect(placementLine({ outpost: "edge-hq", source: "location" }, "location")).toBe("edge-hq, set at this location");
    expect(placementLine({ outpost: "edge-hq", source: "component" }, "component")).toBe("edge-hq, set on this component");
  });

  it("labels the no-pin choice with what it resolves to", () => {
    expect(inheritedLabel({ outpost: "outpost-a", source: "location", source_name: "campus-a", source_label: "Campus A" })).toBe("Use what it inherits: outpost-a, set at Campus A");
    expect(inheritedLabel({ source: "default" })).toBe("Use what it inherits: the server (the default)");
    expect(inheritedLabel(undefined)).toBe("Use what it inherits");
  });

  it("turns a picker value into the binding body", () => {
    expect(bindingBody(SERVER_PIN)).toEqual({ server_collects: true });
    expect(bindingBody("outpost-a")).toEqual({ outpost: "outpost-a" });
  });
});
