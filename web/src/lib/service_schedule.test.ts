import { describe, it, expect } from "vitest";
import type { ServiceScheduleBody } from "../api/api.gen";
import {
  WEEKDAYS,
  assignedToLabel,
  draftFromSchedule,
  emptyScheduleDraft,
  hoursSummary,
  scheduleCreateBody,
  scheduleUpdateBody,
  sourceOf,
  validateScheduleDraft,
} from "./service_schedule";
import { sourceWords } from "./cascade";
import { uuidFor } from "./testids";

const always: ServiceScheduleBody = {
  id: "s-always", name: "always", label: "Always", namespace: "builtin", official: true, time_zone: "UTC", dates: [],
  weekly: Object.fromEntries(WEEKDAYS.map((d) => [d.key, [{ from: "00:00", to: "24:00" }]])),
};
const campus: ServiceScheduleBody = {
  id: "s-campus", name: "campus-hours", label: "Campus hours", namespace: "local", official: false, time_zone: "America/Denver",
  weekly: {
    monday: [{ from: "07:00", to: "18:00" }], tuesday: [{ from: "07:00", to: "18:00" }], wednesday: [{ from: "07:00", to: "18:00" }],
    thursday: [{ from: "07:00", to: "18:00" }], friday: [{ from: "07:00", to: "18:00" }], saturday: [{ from: "10:00", to: "14:00" }],
  },
  dates: [{ date: "2026-12-25" }, { date: "2026-12-31", hours: [{ from: "07:00", to: "23:00" }] }],
};

describe("hoursSummary", () => {
  it("says an all-day week plainly", () => {
    expect(hoursSummary(always.weekly)).toBe("Every day, all day");
  });
  it("joins the days that share their hours", () => {
    expect(hoursSummary(campus.weekly)).toBe("Mon to Fri 07:00 to 18:00, Sat 10:00 to 14:00");
  });
  it("names a week with nothing open", () => {
    expect(hoursSummary({})).toBe("Closed");
  });
  it("keeps a day with two sets of hours on one line", () => {
    expect(hoursSummary({ monday: [{ from: "08:00", to: "12:00" }, { from: "13:00", to: "17:00" }] })).toBe("Mon 08:00 to 12:00 and 13:00 to 17:00");
  });
  it("does not join days that are not neighbors", () => {
    expect(hoursSummary({ monday: [{ from: "09:00", to: "10:00" }], wednesday: [{ from: "09:00", to: "10:00" }] })).toBe("Mon 09:00 to 10:00, Wed 09:00 to 10:00");
  });
});

describe("the form's draft", () => {
  it("round-trips a schedule", () => {
    const d = draftFromSchedule(campus);
    expect(d.name).toBe("campus-hours");
    expect(d.weekly.monday).toEqual([{ from: "07:00", to: "18:00" }]);
    expect(d.weekly.sunday).toEqual([]);
    expect(d.dates).toEqual([{ date: "2026-12-25", hours: [] }, { date: "2026-12-31", hours: [{ from: "07:00", to: "23:00" }] }]);
    const body = scheduleCreateBody(d);
    expect(body.name).toBe("campus-hours");
    expect(body.time_zone).toBe("America/Denver");
    expect(body.weekly.sunday).toBeUndefined();
    expect(body.weekly.saturday).toEqual([{ from: "10:00", to: "14:00" }]);
    expect(body.dates).toEqual([{ date: "2026-12-25" }, { date: "2026-12-31", hours: [{ from: "07:00", to: "23:00" }] }]);
  });
  it("leaves a blank label off", () => {
    const d = emptyScheduleDraft();
    d.name = "x";
    d.time_zone = "UTC";
    expect(scheduleCreateBody(d).label).toBeUndefined();
  });
  it("sends only what changed on an edit, and a new week whole", () => {
    const d = draftFromSchedule(campus);
    d.label = "Campus";
    d.weekly.sunday = [{ from: "12:00", to: "13:00" }];
    const body = scheduleUpdateBody(d, campus);
    expect(body.label).toBe("Campus");
    expect(body.name).toBeUndefined();
    expect(body.time_zone).toBeUndefined();
    expect(body.dates).toBeUndefined();
    expect(body.weekly?.sunday).toEqual([{ from: "12:00", to: "13:00" }]);
    expect(body.weekly?.monday).toEqual([{ from: "07:00", to: "18:00" }]);
  });
  it("sends nothing for an edit that changed nothing", () => {
    expect(scheduleUpdateBody(draftFromSchedule(campus), campus)).toEqual({});
  });
});

describe("validateScheduleDraft", () => {
  const ok = () => {
    const d = draftFromSchedule(campus);
    d.name = "other-hours";
    return d;
  };
  const taken = [always, campus];

  it("passes a good draft", () => {
    expect(validateScheduleDraft(ok(), taken)).toEqual({});
  });
  it("wants a name that follows the rule and is its own", () => {
    const d = ok();
    d.name = "";
    expect(validateScheduleDraft(d, taken).name).toBeTruthy();
    d.name = "Bad Name";
    expect(validateScheduleDraft(d, taken).name).toBeTruthy();
    d.name = "campus-hours";
    expect(validateScheduleDraft(d, taken).name).toMatch(/already/);
    expect(validateScheduleDraft(d, taken, "campus-hours").name).toBeUndefined();
  });
  it("wants a real time zone", () => {
    const d = ok();
    d.time_zone = "Mars/Olympus";
    expect(validateScheduleDraft(d, taken).time_zone).toBeTruthy();
    d.time_zone = "";
    expect(validateScheduleDraft(d, taken).time_zone).toBeTruthy();
  });
  it("refuses hours that close before it opens, or one that is not a time", () => {
    const d = ok();
    d.weekly.monday = [{ from: "18:00", to: "07:00" }];
    expect(validateScheduleDraft(d, taken).monday).toBe("Closing time must be after opening time.");
    d.weekly.monday = [{ from: "9am", to: "17:00" }];
    expect(validateScheduleDraft(d, taken).monday).toBeTruthy();
    d.weekly.monday = [{ from: "09:00", to: "24:00" }];
    expect(validateScheduleDraft(d, taken).monday).toBeUndefined();
    d.weekly.monday = [{ from: "09:00", to: "24:30" }];
    expect(validateScheduleDraft(d, taken).monday).toBeTruthy();
  });
  it("refuses hours that overlap", () => {
    const d = ok();
    d.weekly.tuesday = [{ from: "09:00", to: "12:00" }, { from: "11:00", to: "13:00" }];
    expect(validateScheduleDraft(d, taken).tuesday).toBe("Hours overlap.");
    d.weekly.tuesday = [{ from: "13:00", to: "15:00" }, { from: "09:00", to: "12:00" }];
    expect(validateScheduleDraft(d, taken).tuesday).toBeUndefined();
  });
  it("judges each date: a real date, listed once, with good hours", () => {
    const d = ok();
    d.dates = [{ date: "2026-02-30", hours: [] }];
    expect(validateScheduleDraft(d, taken)["date:0"]).toBeTruthy();
    d.dates = [{ date: "2026-12-25", hours: [] }, { date: "2026-12-25", hours: [] }];
    expect(validateScheduleDraft(d, taken)["date:1"]).toMatch(/once/);
    d.dates = [{ date: "2026-12-25", hours: [{ from: "10:00", to: "09:00" }] }];
    expect(validateScheduleDraft(d, taken)["date:0"]).toBeTruthy();
    d.dates = [{ date: "", hours: [] }];
    expect(validateScheduleDraft(d, taken)["date:0"]).toBeTruthy();
  });
});

describe("where a schedule applies from", () => {
  it("reads the platform, a location, a system and an owner it cannot name", () => {
    expect(sourceWords(sourceOf({ kind: "platform" }, "location"))).toBe("Set for the whole platform");
    expect(sourceWords(sourceOf({ kind: "location", id: uuidFor("ss-l1"), name: "campus-a", label: "Campus A" }, "location"))).toBe("Set at Campus A");
    expect(sourceWords(sourceOf({ kind: "system", id: uuidFor("ss-s1"), name: "sys-a", label: "Room 101" }, "system", true))).toBe("Set on this system");
    expect(sourceWords(sourceOf({ kind: "system", id: uuidFor("ss-s1"), name: "sys-a", label: "Room 101" }, "location"))).toBe("Set on Room 101");
    expect(sourceWords(sourceOf({ kind: "location" }, "system"))).toBe("Set at a location you cannot open");
    expect(sourceWords(sourceOf({ kind: "system" }, "location"))).toBe("Set on a system you cannot open");
  });
  it("names the owner a candidate row sits on", () => {
    expect(assignedToLabel({ owner_kind: "platform" })).toBe("Platform");
    expect(assignedToLabel({ owner_kind: "location", owner_name: "campus-a", owner_label: "Campus A" })).toBe("Campus A");
    expect(assignedToLabel({ owner_kind: "location" })).toBe("A location you cannot open");
    expect(assignedToLabel({ owner_kind: "system" })).toBe("A system you cannot open");
  });
});
