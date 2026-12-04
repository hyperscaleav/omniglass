import { describe, expect, it } from "vitest";
import { STATE_HEX, declaredValues, stateFill, stateTone, valueColorIndex } from "./state_palette";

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
    expect(valueColorIndex(undefined, "on", ["on", "off"])).toBe(1);
    expect(valueColorIndex(undefined, "off", ["on", "off"])).toBe(0);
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
    expect(stateFill(0)).toBe(STATE_HEX[0]);
    expect(stateFill(2)).toBe(STATE_HEX[2]);
    expect(stateFill(3)).toContain(STATE_HEX[0]);
    expect(stateFill(3)).not.toBe(STATE_HEX[0]);
    expect(stateTone(1)).not.toBe(stateTone(4));
  });
});
