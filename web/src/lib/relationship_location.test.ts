import { describe, it, expect } from "vitest";
import { nearestOf } from "./relationship_location";

const hq = { id: "hq", label: "Headquarters" };
const floor = { id: "f1", label: "Floor 1" };
const hall = { id: "a", label: "Auditorium" };

describe("the location under a row's name", () => {
  it("says nothing for a thing in the same location as the page", () => {
    expect(nearestOf([hq, floor], [hq, floor], "Codec")).toBeUndefined();
  });

  it("says the nearest location, with the whole path for the tip", () => {
    expect(nearestOf([hq, floor, hall], [hq, floor], "Codec")).toEqual({ name: "Auditorium", path: "Headquarters / Floor 1 / Auditorium" });
  });

  it("says each location on a page with no location of its own", () => {
    expect(nearestOf([hq, floor], [], "Codec")?.name).toBe("Floor 1");
  });

  it("tells two locations with one name apart by their ids", () => {
    expect(nearestOf([hq, { id: "other", label: "Floor 1" }], [hq, floor], "Codec")?.name).toBe("Floor 1");
  });

  it("goes by the words where a location has no id to compare", () => {
    expect(nearestOf([{ label: "Vault" }], [{ label: "Vault" }], "Codec")).toBeUndefined();
    expect(nearestOf([{ label: "Vault" }], [{ label: "Lab" }], "Codec")?.name).toBe("Vault");
  });

  it("says nothing for a thing with no location, or one named for it", () => {
    expect(nearestOf([], [hq], "Codec")).toBeUndefined();
    expect(nearestOf([hq, hall], [hq], "Auditorium")).toBeUndefined();
  });

  it("adds the name of a thing that reads like another, with or without a location to say", () => {
    expect(nearestOf([hq, hall], [], "Codec 1", "codec-2")).toEqual({ name: "Auditorium (codec-2)", path: "Headquarters / Auditorium (codec-2)" });
    expect(nearestOf([hq], [hq], "Codec 1", "codec-2")).toEqual({ name: "codec-2", path: "codec-2" });
  });
});
