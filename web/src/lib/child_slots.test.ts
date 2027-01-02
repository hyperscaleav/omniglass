import { describe, expect, it } from "vitest";
import { childInSlot, offeredChildren } from "./child_slots";
import type { System } from "./systems";
import type { FleetHealth } from "./health";
import { uuidFor } from "./testids";

const sys = (key: string, name: string, extra: Partial<System> = {}): System =>
  ({ id: uuidFor(key), name, label: name, actions: ["update"], ...extra }) as unknown as System;

// A slot that holds systems takes any system the person may write, not only
// this system's own children (#3636): membership says who fills it. Which
// standards it takes is slot_fit's to judge (#4009).
describe("offeredChildren", () => {
  const room = sys("room", "room-101");
  const child = sys("child", "codec-a");
  const elsewhere = sys("elsewhere", "codec-b");
  const top = sys("top", "codec-c");

  it("offers systems from anywhere, not only this system's children", () => {
    const got = offeredChildren(uuidFor("room"), [], [room, child, elsewhere, top], undefined).map((s) => s.name);
    expect(got).toEqual(["codec-a", "codec-b", "codec-c"]);
  });

  it("never offers the platform system, which fills no slot", () => {
    const platform = sys("platform", "platform", { system_type: "platform" } as Partial<System>);
    const got = offeredChildren(uuidFor("room"), [], [room, platform, top], undefined).map((s) => s.name);
    expect(got).toEqual(["codec-c"]);
  });

  it("offers nothing for the platform system's own slots, which take no fill", () => {
    const platform = sys("platform", "platform", { system_type: "platform" } as Partial<System>);
    const got = offeredChildren(uuidFor("platform"), [], [platform, room, top], undefined);
    expect(got).toEqual([]);
  });

  it("never offers the system its own slot", () => {
    const got = offeredChildren(uuidFor("room"), [], [room], undefined);
    expect(got).toEqual([]);
  });

  it("leaves out a system already in one of this system's slots", () => {
    const health = { members: [{ kind: "system", id: uuidFor("elsewhere"), name: "codec-b", slot: "codecs" }] } as unknown as FleetHealth;
    const got = offeredChildren(uuidFor("room"), [], [room, child, elsewhere], health).map((s) => s.name);
    expect(got).toEqual(["codec-a"]);
  });

});

describe("childInSlot", () => {
  it("finds a system in the slot by name wherever it is", () => {
    const elsewhere = sys("elsewhere", "codec-b");
    expect(childInSlot(uuidFor("room"), "codecs", "codec-b", [elsewhere], undefined)).toBe(uuidFor("elsewhere"));
  });

  // Any system can fill a slot now (#3636), so neither of two with one name is
  // the better guess.
  it("names no system when two systems share the name", () => {
    const child = sys("child", "codec");
    const twin = sys("twin", "codec");
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [twin, child], undefined)).toBeUndefined();
  });

  it("finds the one system when no other system has the name", () => {
    const child = sys("child", "codec");
    const other = sys("other", "display");
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [other, child], undefined)).toBe(uuidFor("child"));
  });

  it("names no system when health has not answered and two outside it share the name", () => {
    const one = sys("one", "codec");
    const two = sys("two", "codec");
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [one, two], undefined)).toBeUndefined();
  });

  it("takes the id health gives over any name match", () => {
    const one = sys("one", "codec");
    const health = { members: [{ kind: "system", id: uuidFor("two"), name: "codec", slot: "codecs" }] } as unknown as FleetHealth;
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [one], health)).toBe(uuidFor("two"));
  });
});
