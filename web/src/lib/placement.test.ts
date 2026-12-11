import { describe, it, expect } from "vitest";
import type { PlacementBody } from "../api/api.gen";
import { SERVER_PIN } from "./outposts";
import { bindingBody, collectorPhrase, inheritedLabel, placementTip, sourceTip } from "./placement";

describe("placement words", () => {
  it("says where the choice was set, by the owner's display name", () => {
    const p: PlacementBody = { outpost: "outpost-a", source: "location", source_name: "campus-a", source_label: "Campus A" };
    expect(sourceTip(p)).toBe("Set at Campus A");
    expect(sourceTip({ ...p, source_label: undefined })).toBe("Set at campus-a");
    expect(collectorPhrase({})).toBe("the server");
    expect(sourceTip({ source: "default" })).toBe("The default");
    expect(sourceTip({ source: "platform", outpost: "hq" })).toBe("Set for the whole platform");
    expect(sourceTip({ source: "component", outpost: "hq", source_name: "codec-1", source_label: "Codec 1" })).toBe("Set on Codec 1");
    expect(sourceTip({ source: "pin", outpost: "hq" })).toBe("Pinned on this endpoint");
    expect(sourceTip({ source: "location" })).toBe("Set at a location you cannot open");
  });

  it("says this owner when the binding is on the owner being read", () => {
    const p: PlacementBody = { outpost: "edge-hq", source: "location", source_name: "hq", source_label: "Headquarters" };
    expect(placementTip(p)).toBe("Set at Headquarters");
    expect(placementTip(p, "location")).toBe("Set at this location");
    expect(placementTip({ outpost: "edge-hq", source: "component" }, "component")).toBe("Set on this component");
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
