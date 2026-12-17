import { describe, it, expect } from "vitest";
import {
  healthHue,
  activeSlots,
  inactiveSlots,
  quorumLabel,
  healthOf,
  hiddenNote,
  type FleetHealth,
  type HealthSlot,
} from "./health";

const slot = (over: Partial<HealthSlot>): HealthSlot => ({
  name: "main-display",
  label: "Main display",
  impaired: true,
  quorum: 2,
  satisfying: 1, healthy: 1,
  short: 1,
  spare: 0,
  down: [],
  assigned_to: [],
  hidden: 0,
  alarms: [],
  active: true,
  ...over,
});

describe("healthOf", () => {
  it("narrows to the three states the console knows", () => {
    expect(healthOf("healthy")).toBe("healthy");
    expect(healthOf("degraded")).toBe("degraded");
    expect(healthOf("outage")).toBe("outage");
  });
  it("is null for anything else, rather than guessing, and for incomplete, which is history only", () => {
    expect(healthOf("incomplete")).toBeNull();
    expect(healthOf(undefined)).toBeNull();
    expect(healthOf("")).toBeNull();
    expect(healthOf("brand-new-state")).toBeNull();
  });
});

describe("activeSlots and inactiveSlots", () => {
  it("reads an absent health as no slots at all rather than throwing", () => {
    expect(activeSlots(undefined)).toEqual([]);
    expect(inactiveSlots(undefined)).toEqual([]);
  });

  // A slot belonging to a choice's LOSING alternate can still read impaired
  // on its own terms (active: false); its impaired/short/spare did not move
  // the health, because a different alternate answered the choice. Showing
  // it as an ordinary impairment is the exact contradiction active exists to
  // prevent (see healthSlotBody's own doc string): the seeded huddle-room
  // shape is precisely this (a satisfied all-in-one alternate beside an
  // unbuilt component-built one).
  const withInactiveChoice = {
    health: "healthy",
    slots: [
      slot({ name: "video-bar", label: "Video bar", impaired: false, active: true, choice: "conferencing", alternate: "all-in-one" }),
      slot({ name: "codec", label: "Codec", impaired: true, active: false, choice: "conferencing", alternate: "component-built" }),
      slot({ name: "camera", label: "Camera", impaired: true, active: false, choice: "conferencing", alternate: "component-built" }),
    ],
  } as unknown as FleetHealth;

  it("counts only the slots whose alternate answered the choice as in play", () => {
    expect(activeSlots(withInactiveChoice).map((r) => r.name)).toEqual(["video-bar"]);
  });

  it("keeps the losing alternate's slots apart rather than dropping them", () => {
    expect(inactiveSlots(withInactiveChoice).map((r) => r.name)).toEqual(["codec", "camera"]);
  });
});

describe("quorumLabel", () => {
  it("reads the fill against the quorum in the API's own terms", () => {
    expect(quorumLabel({ satisfying: 1, healthy: 1, quorum: 2 })).toBe("1 of 2 working");
  });
  it("adds the healthy count only where it is lower than the working count", () => {
    expect(quorumLabel({ satisfying: 2, healthy: 1, quorum: 2 })).toBe("2 of 2 working, 1 healthy");
  });
  it("calls a slot with a quorum of 0 optional", () => {
    expect(quorumLabel({ satisfying: 0, healthy: 0, quorum: 0 })).toBe("Optional");
  });
});

// One health as a glyph's hue (#1071, #1074): the outline's slots and the
// map's icons. A known health always wins, so a glyph agrees with the row
// beside it; an unknown one falls back to down (red) or the no-data grey.
describe("healthHue", () => {
  it("tones each health with its own hue, healthy in the muted tier", () => {
    expect(healthHue("healthy")).toBe("text-healthy");
    expect(healthHue("degraded")).toBe("text-warning");
    expect(healthHue("outage")).toBe("text-error");
  });
  it("lets a known health win over down, and falls back to down or grey when unknown", () => {
    expect(healthHue("healthy", true)).toBe("text-healthy");
    expect(healthHue(null, true)).toBe("text-error");
    expect(healthHue(null)).toBe("text-faint");
  });
});

// A reader who cannot open an occupant is told how many there are, never who (#3033).
describe("hiddenNote", () => {
  it("counts the hidden members of the slots in play, and says nothing for none", () => {
    expect(hiddenNote({ slots: [slot({ hidden: 1 }), slot({ name: "b", hidden: 2 }), slot({ name: "c", hidden: 4, active: false })] } as FleetHealth)).toBe("3 not visible to you");
    expect(hiddenNote({ slots: [slot({})] } as FleetHealth)).toBe("");
    expect(hiddenNote(undefined)).toBe("");
  });
});
