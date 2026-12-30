import { describe, it, expect } from "vitest";
import { namesakesOf, nearestOf } from "./relationship_location";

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

  it("says as much of the path as tells apart two things with one name", () => {
    const room = { id: "r1", label: "Huddle 1" };
    const other = [{ id: "r", label: "Regional" }, floor, { id: "r2", label: "Huddle 1" }];
    // Both rooms are named for their systems and sit on a Floor 1.
    expect(nearestOf([hq, floor, room], [], "Huddle 1", "", namesakesOf([other, [hq, floor, room]]))?.name).toBe("Headquarters / Floor 1 / Huddle 1");
    expect(nearestOf([hq, hall], [], "Codec", "", namesakesOf([[hq, floor]]))?.name).toBe("Auditorium");
    // One in the very same location is no rival here: the added name tells those apart.
    expect(nearestOf([hq, room], [], "Huddle 1", "", namesakesOf([[hq, room]]))).toBeUndefined();
    expect(nearestOf([hq, room], [hq, room], "Huddle 1", "", namesakesOf([other]))).toBeUndefined();
  });

  it("counts things that share a location once, however many there are", () => {
    const found = namesakesOf([...Array.from({ length: 1500 }, () => [hq, hall]), [hq, floor], []]);
    expect([found.whole.size, found.ends.get("Auditorium")]).toEqual([2, 1]);
  });

  it("adds the name of a thing that reads like another, with or without a location to say", () => {
    expect(nearestOf([hq, hall], [], "Codec 1", "codec-2")).toEqual({ name: "Auditorium (codec-2)", path: "Headquarters / Auditorium (codec-2)" });
    expect(nearestOf([hq], [hq], "Codec 1", "codec-2")).toEqual({ name: "codec-2", path: "codec-2" });
  });
});
