import { afterEach, describe, expect, it, vi } from "vitest";
import { acknowledgeAlarm, alarmDuration, alarmDurationText, alarmOwner, alarmOwnerHref, alarmOwnerName, memberWords, slotNameWords, slotWords, snoozeAlarm, unsnoozeAlarm } from "./alarms";
import { marked } from "../testing/server";

describe("how long an alarm was raised (#2426)", () => {
  const raised = "2026-11-23T10:00:00Z";
  it("is raised to cleared for a cleared alarm, however late it is read", () => {
    const a = { raised_at: raised, cleared_at: "2026-11-23T10:12:00Z" };
    expect(alarmDurationText(a, Date.parse("2026-11-30T00:00:00Z"))).toBe("12m");
    expect(alarmDuration(a)).toBe(12 * 60_000);
  });
  it("is raised to now for an open alarm, so it grows", () => {
    const a = { raised_at: raised };
    expect(alarmDurationText(a, Date.parse("2026-11-23T10:00:45Z"))).toBe("45s");
    expect(alarmDurationText(a, Date.parse("2026-11-23T13:12:00Z"))).toBe("3h 12m");
  });
  it("never goes negative on a skewed clock", () => {
    expect(alarmDuration({ raised_at: raised }, Date.parse("2026-11-23T09:00:00Z"))).toBe(0);
  });
});

describe("a system's alarm (#3200): owned by the system, about its slots", () => {
  const sys = { owner_kind: "system" as const, component: "", component_id: "", system: "boardroom", system_id: "sys-1", slots: [{ slot: "display", component: "proj-1", component_id: "c-1" }, { slot: "source" }] };
  const comp = { owner_kind: "component" as const, component: "cam-1", component_id: "c-9" };
  it("is addressed by its system and links to the system, never to /components//", () => {
    expect(alarmOwner(sys)).toEqual({ kind: "system", id: "sys-1" });
    expect(alarmOwnerHref(sys)).toBe("/systems/sys-1");
    expect(alarmOwnerName(sys)).toBe("boardroom");
    expect(alarmOwner(comp)).toEqual({ kind: "component", id: "c-9" });
    expect(alarmOwnerHref(comp)).toBe("/components/c-9");
    expect(alarmOwnerName(comp)).toBe("cam-1");
  });
  it("names each slot with its member, and a slot alone when the member is out of reach", () => {
    expect(slotWords(sys.slots)).toBe("display (proj-1), source");
    expect(slotWords([{ slot: "meetings", component: "ucc-1", component_label: "UCC Platform" }])).toBe("meetings (UCC Platform)");
  });

  it("names what the alarm is about by label, once each, and nothing where no one is named", () => {
    expect(memberWords([
      { slot: "meetings", component: "ucc-1", component_label: "UCC Platform" }, { slot: "backup", component: "ucc-1", component_label: "UCC Platform" },
      { slot: "display", component: "proj-1" }, { slot: "zone", system: "zone-a", system_label: "Zone A" }, { slot: "source" },
    ])).toBe("UCC Platform, proj-1, Zone A");
    expect(memberWords([{ slot: "source" }])).toBe("");
    expect(memberWords(undefined)).toBe("");
    expect(slotWords(null)).toBe("");
    // A component in no slot has no slot name: it is said, never left blank.
    expect(slotWords([{ slot: "", component: "amp-1" }, { slot: "display", component: "proj-1" }])).toBe("amp-1 (not in a slot), display (proj-1)");
    expect(slotWords([{ slot: "" }])).toBe("not in a slot");
    expect(slotNameWords([{ slot: "" }, { slot: "display" }, { slot: "" }])).toBe("not in a slot, display");
    // A slot that holds systems names the child system in it (#3645).
    expect(slotWords([{ slot: "half", system: "half-a", system_id: "s-a" }])).toBe("half (half-a)");
  });
});

describe("an alarm's writes go to its owner's routes (#3200)", () => {
  afterEach(() => vi.restoreAllMocks());
  const hits: string[] = [];
  const stub = () => {
    hits.length = 0;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      hits.push(`${req.method} ${decodeURIComponent(new URL(req.url).pathname)}`);
      return new Response(JSON.stringify(marked({ id: "a" })), { status: 200, headers: { "Content-Type": "application/json" } });
    });
  };
  it("acknowledges, snoozes and unsnoozes a system's alarm on the system routes", async () => {
    stub();
    const owner = { kind: "system" as const, id: "sys-1" };
    await acknowledgeAlarm(owner, "a1");
    await snoozeAlarm(owner, "a1", "1h");
    await unsnoozeAlarm(owner, "a1");
    expect(hits).toEqual([
      "POST /api/v1/systems/sys-1/alarms/a1:acknowledge",
      "POST /api/v1/systems/sys-1/alarms/a1:snooze",
      "POST /api/v1/systems/sys-1/alarms/a1:unsnooze",
    ]);
  });
  it("keeps a component's alarm, by name or owner, on the component routes", async () => {
    stub();
    await acknowledgeAlarm("c-9", "a2");
    await snoozeAlarm({ kind: "component", id: "c-9" }, "a2", "15m");
    expect(hits).toEqual(["POST /api/v1/components/c-9/alarms/a2:acknowledge", "POST /api/v1/components/c-9/alarms/a2:snooze"]);
  });
});
