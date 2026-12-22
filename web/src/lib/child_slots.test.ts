import { describe, expect, it } from "vitest";
import { childInSlot, offeredChildren } from "./child_slots";
import type { EffectiveSlot } from "./system_slots";
import type { System } from "./systems";
import type { FleetHealth } from "./health";
import { uuidFor } from "./testids";

const sys = (key: string, name: string, extra: Partial<System> = {}): System =>
  ({ id: uuidFor(key), name, label: name, actions: ["update"], ...extra }) as unknown as System;

const slot = (extra: Partial<EffectiveSlot> = {}): EffectiveSlot =>
  ({ name: "codecs", holds: "systems", accepted_standards: [], ...extra }) as unknown as EffectiveSlot;

// A slot that holds systems takes any system the person may write, not only
// this system's own children (#3636): membership says who fills it.
describe("offeredChildren", () => {
  const room = sys("room", "room-101");
  const child = sys("child", "codec-a", { parent_id: uuidFor("room") } as Partial<System>);
  const elsewhere = sys("elsewhere", "codec-b", { parent_id: uuidFor("other-room") } as Partial<System>);
  const top = sys("top", "codec-c");

  it("offers systems from anywhere, not only this system's children", () => {
    const got = offeredChildren(uuidFor("room"), slot(), [], [room, child, elsewhere, top], undefined).map((s) => s.name);
    expect(got).toEqual(["codec-a", "codec-b", "codec-c"]);
  });

  it("never offers the platform system, which fills no slot", () => {
    const platform = sys("platform", "platform", { system_type: "platform" } as Partial<System>);
    const got = offeredChildren(uuidFor("room"), slot(), [], [room, platform, top], undefined).map((s) => s.name);
    expect(got).toEqual(["codec-c"]);
  });

  it("offers nothing for the platform system's own slots, which take no fill", () => {
    const platform = sys("platform", "platform", { system_type: "platform" } as Partial<System>);
    const got = offeredChildren(uuidFor("platform"), slot(), [], [platform, room, top], undefined);
    expect(got).toEqual([]);
  });

  it("never offers the system its own slot", () => {
    const got = offeredChildren(uuidFor("room"), slot(), [], [room], undefined);
    expect(got).toEqual([]);
  });

  it("leaves out a system already in one of this system's slots", () => {
    const health = { members: [{ kind: "system", id: uuidFor("elsewhere"), name: "codec-b", slot: "codecs" }] } as unknown as FleetHealth;
    const got = offeredChildren(uuidFor("room"), slot(), [], [room, child, elsewhere], health).map((s) => s.name);
    expect(got).toEqual(["codec-a"]);
  });

  it("keeps to the standards the slot names", () => {
    const built = sys("built", "codec-d", { standard: "codec-kit" } as Partial<System>);
    const got = offeredChildren(uuidFor("room"), slot({ accepted_standards: ["codec-kit"] } as Partial<EffectiveSlot>), [], [room, child, built], undefined).map((s) => s.name);
    expect(got).toEqual(["codec-d"]);
  });
});

describe("childInSlot", () => {
  it("finds a system in the slot by name even when it is not a child", () => {
    const elsewhere = sys("elsewhere", "codec-b", { parent_id: uuidFor("other-room") } as Partial<System>);
    expect(childInSlot(uuidFor("room"), "codecs", "codec-b", [elsewhere], undefined)).toBe(uuidFor("elsewhere"));
  });

  // Any system can fill a slot now (#3636), so this system's own child is no
  // better a guess than a system from elsewhere with the same name.
  it("names no system when its own child and another system share the name", () => {
    const child = sys("child", "codec", { parent_id: uuidFor("room") } as Partial<System>);
    const twin = sys("twin", "codec", { parent_id: uuidFor("other-room") } as Partial<System>);
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [twin, child], undefined)).toBeUndefined();
  });

  it("finds its own child when no other system has the name", () => {
    const child = sys("child", "codec", { parent_id: uuidFor("room") } as Partial<System>);
    const other = sys("other", "display", { parent_id: uuidFor("other-room") } as Partial<System>);
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [other, child], undefined)).toBe(uuidFor("child"));
  });

  it("names no system when health has not answered and two outside it share the name", () => {
    const one = sys("one", "codec", { parent_id: uuidFor("other-room") } as Partial<System>);
    const two = sys("two", "codec", { parent_id: uuidFor("third-room") } as Partial<System>);
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [one, two], undefined)).toBeUndefined();
  });

  it("takes the id health gives over any name match", () => {
    const one = sys("one", "codec", { parent_id: uuidFor("other-room") } as Partial<System>);
    const health = { members: [{ kind: "system", id: uuidFor("two"), name: "codec", slot: "codecs" }] } as unknown as FleetHealth;
    expect(childInSlot(uuidFor("room"), "codecs", "codec", [one], health)).toBe(uuidFor("two"));
  });
});
