import { describe, it, expect } from "vitest";
import { sourceHref, sourceParts, sourceWords } from "./cascade";
import { uuidFor } from "./testids";

describe("cascade source words", () => {
  it("says each kind in plain words", () => {
    expect(sourceWords({ kind: "location", label: "Campus A", name: "campus-a" })).toBe("Set at Campus A");
    expect(sourceWords({ kind: "location", name: "campus-a" })).toBe("Set at campus-a");
    expect(sourceWords({ kind: "component", label: "Codec 1" })).toBe("Set on Codec 1");
    expect(sourceWords({ kind: "platform" })).toBe("Set for the whole platform");
    expect(sourceWords({ kind: "pin" })).toBe("Pinned on this endpoint");
    expect(sourceWords({ kind: "default" })).toBe("The default");
  });

  it("says so when the owner cannot be opened", () => {
    expect(sourceWords({ kind: "location" })).toBe("Set at a location you cannot open");
    expect(sourceWords({ kind: "component" })).toBe("Set on a component you cannot open");
  });

  it("says this owner when the value is set on the thing being read", () => {
    expect(sourceWords({ kind: "location", here: true })).toBe("Set at this location");
    expect(sourceWords({ kind: "component", here: true })).toBe("Set on this component");
  });

  it("splits the owner's name from the words around it", () => {
    expect(sourceParts({ kind: "location", label: "Campus A" })).toEqual({ before: "Set at ", name: "Campus A" });
    expect(sourceParts({ kind: "platform" })).toEqual({ before: "Set for the whole platform" });
  });

  it("links to the owner's page when it has an id", () => {
    expect(sourceHref({ kind: "location", id: "abc" })).toBe("/locations/abc");
    expect(sourceHref({ kind: "component", id: "def" })).toBe("/components/def");
    expect(sourceHref({ kind: "location" })).toBeUndefined();
    expect(sourceHref({ kind: "location", id: "abc", here: true })).toBeUndefined();
    expect(sourceHref({ kind: "platform" })).toBeUndefined();
  });
  it("names the driver when a driver set it", () => {
    expect(sourceParts({ kind: "driver", id: uuidFor("kestrel-api"), name: "kestrel-api", label: "Kestrel API" })).toEqual({ before: "Set by the driver ", name: "Kestrel API" });
    expect(sourceWords({ kind: "driver" })).toBe("Set by the driver");
    expect(sourceHref({ kind: "driver", id: uuidFor("kestrel-api"), name: "kestrel-api" })).toContain("kestrel-api");
  });
});
