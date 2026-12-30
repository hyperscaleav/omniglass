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
  it("draws the three validated hues first, then the same hues at a quieter step", () => {
    expect(stateFill(0)).toBe(STATE_COLORS[0]);
    expect(stateFill(2)).toBe(STATE_COLORS[2]);
    expect(stateFill(3)).toContain(STATE_COLORS[0]);
    expect(stateFill(3)).not.toBe(STATE_COLORS[0]);
    expect(stateTone(1)).not.toBe(stateTone(4));
  });
});

describe("values that carry a meaning", () => {
  const color = (v: string, declared?: string[], key?: string) => stateFill(valueColorIndex(declared, v, [v], key));

  it("draws on and true in the platform teal, off and false in grey, wherever they are declared", () => {
    for (const v of ["on", "true", "yes"]) expect(color(v, ["false", "true"])).toBe("var(--og-up)");
    for (const v of ["off", "false", "no"]) expect(color(v, ["off", "on"])).toBe("var(--og-unknown)");
  });

  it("keeps teal for on, true and yes: a plain value beside them takes another colour", () => {
    const standby = color("standby", ["standby", "on"]);
    expect(standby).toBe(STATE_COLORS[1]);
    expect(standby).not.toBe(color("on", ["standby", "on"]));
    // Undeclared, among the values seen.
    expect(stateFill(valueColorIndex(undefined, "active", ["active", "on"]))).toBe(STATE_COLORS[1]);
    expect(stateFill(valueColorIndex(["on", "off", "standby"], "standby"))).toBe(STATE_COLORS[1]);
  });

  it("draws idle in grey, as off is: nothing is happening", () => {
    expect(color("idle", ["idle", "ringing"])).toBe("var(--og-unknown)");
    expect(color("ringing", ["idle", "ringing"])).toBe(STATE_COLORS[1]);
  });

  it("gives a session state the tone the console's session pill has", () => {
    const states = ["establishing", "up", "recovering", "down", "rejected"];
    expect(states.map((v) => color(v, states, "session-state"))).toEqual([
      "var(--color-info)",
      "var(--og-healthy)",
      "var(--color-info)",
      "var(--color-error)",
      "var(--color-warning)",
    ]);
  });

  it("draws up in the standard green, and leaves on, true and yes as they are", () => {
    expect(stateTone(valueColorIndex([], "up", [], "session-state"))).toBe("bg-healthy");
    for (const v of ["on", "true", "yes"]) expect(color(v)).toBe("var(--og-up)");
  });

  it("reads up and down alike on every property, and no other session word", () => {
    expect(color("recovering", ["up", "recovering"], "link-state")).toBe(STATE_COLORS[1]);
    expect(color("up", ["up", "down"], "link-state")).toBe("var(--og-healthy)");
    expect(color("down", ["down", "up"], "link-state")).toBe("var(--color-error)");
    expect(color("down")).toBe("var(--color-error)");
  });

  it("has no orange among the values that only differ", () => {
    expect(STATE_COLORS).toEqual(["var(--og-up)", "#7a5fe0", "#9e4766"]);
  });
});
