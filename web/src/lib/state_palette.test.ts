import { describe, expect, it } from "vitest";
import { STATE_COLORS, declaredValues, stateFill, stateTone, valueColorIndex } from "./state_palette";

describe("valueColorIndex", () => {
  const declared = ["hdmi1", "hdmi2", "hdmi3", "dp1", "usbc"];

  it("is a value's place in the catalog's declared values", () => {
    expect(valueColorIndex(declared, "hdmi1")).toBe(0);
    expect(valueColorIndex(declared, "dp1")).toBe(3);
  });

  it("keeps a value's colour whatever else the range saw, so it is stable across views and ranges", () => {
    expect(valueColorIndex(declared, "hdmi2", ["hdmi2"])).toBe(valueColorIndex(declared, "hdmi2", ["dp1", "usbc", "hdmi2", "hdmi1"]));
  });

  it("puts an undeclared value after the declared ones, alphabetically among those seen", () => {
    expect(valueColorIndex(declared, "vga", ["vga", "aux"])).toBe(6);
    expect(valueColorIndex(declared, "aux", ["vga", "aux"])).toBe(5);
    expect(valueColorIndex(undefined, "b", ["b", "a"])).toBe(1);
    expect(valueColorIndex(undefined, "a", ["b", "a"])).toBe(0);
  });
});

describe("declaredValues", () => {
  it("reads a property type's validation enum, and a boolean as false then true", () => {
    const m = declaredValues([
      { name: "video-input", data_type: "string", validation: { enum: ["hdmi1", "hdmi2"] } },
      { name: "mute", data_type: "bool" },
      { name: "firmware", data_type: "string" },
    ]);
    expect(m.get("video-input")).toEqual(["hdmi1", "hdmi2"]);
    expect(m.get("mute")).toEqual(["false", "true"]);
    expect(m.has("firmware")).toBe(false);
  });
});

describe("tones", () => {
  it("draws a slot it does not know as the first hue", () => {
    expect([stateTone(-1), stateFill(-1)]).toEqual([stateTone(0), stateFill(0)]);
  });

  it("draws the three validated hues first, then the same hues at a quieter step", () => {
    expect(stateFill(0)).toBe(STATE_COLORS[0]);
    expect(stateFill(2)).toBe(STATE_COLORS[2]);
    expect(stateFill(3)).toContain(STATE_COLORS[0]);
    expect(stateFill(3)).not.toBe(STATE_COLORS[0]);
    expect(stateTone(1)).not.toBe(stateTone(4));
  });
});

describe("our own connection properties", () => {
  const color = (key: string, v: string, declared: string[]) => stateFill(valueColorIndex(declared, v, [v], key));
  const UP = "var(--og-fill-up)";
  const DOWN = "var(--og-fill-down)";

  it("draws a session state the way its pill reads", () => {
    const states = ["establishing", "up", "recovering", "down", "rejected"];
    expect(states.map((v) => color("session-state", v, states))).toEqual(["var(--og-fill-busy)", UP, "var(--og-fill-busy)", DOWN, "var(--og-fill-rejected)"]);
  });

  it("draws answering and linked green, and not so red", () => {
    for (const key of ["link-state", "icmp-reachable", "endpoint-reachable", "endpoint-responsive"]) {
      expect([color(key, "up", ["up", "down"]), color(key, "down", ["up", "down"])]).toEqual([UP, DOWN]);
    }
    expect([color("tcp-open", "open", ["open", "closed"]), color("tcp-open", "closed", ["open", "closed"])]).toEqual([UP, DOWN]);
  });

  it("gives any other property plain colours by declared place, whatever the words", () => {
    const declared = ["on", "off", "up"];
    expect(declared.map((v) => color("lamp-state", v, declared))).toEqual([...STATE_COLORS]);
    for (const v of ["true", "yes", "idle", "down"]) expect(STATE_COLORS).toContain(color("x", v, [v]));
    // A plain value of a connection property is plain too.
    expect(STATE_COLORS).toContain(color("link-state", "testing", ["testing"]));
    // A name every object has is not a property in the table.
    expect(color("constructor", "toString", ["toString"])).toBe(STATE_COLORS[0]);
  });

  it("has no status colour among the plain ones", () => {
    expect(STATE_COLORS).toEqual(["var(--og-fill-1)", "var(--og-fill-2)", "var(--og-fill-3)"]);
  });
});
