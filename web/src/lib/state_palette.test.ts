import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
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

// A plain value sits beside health, state and severity colours on the Timeline,
// so each plain fill is held apart from each of those, also for a red-green
// colour-blind reader. Distances are in OKLab, times 100.
describe("plain fills against status fills", () => {
  const css = readFileSync(join(dirname(fileURLToPath(import.meta.url)), "..", "app.css"), "utf8");
  const tokens = (theme: string) => {
    const blocks = [new RegExp(`name:\\s*"${theme}";([^}]*)\\}`), new RegExp(`\\[data-theme="${theme}"\\]\\s*\\{([^}]*)\\}`)];
    const all = new Map<string, string>();
    for (const b of blocks) for (const m of (css.match(b)?.[1] ?? "").matchAll(/(--[\w-]+):\s*([^;]+);/g)) all.set(m[1], m[2].trim());
    const hex = (name: string): string => {
      const v = all.get(name) ?? "";
      const ref = v.match(/^var\((--[\w-]+)\)$/);
      return ref ? hex(ref[1]) : v;
    };
    return hex;
  };

  // Machado, Oliveira and Fernandes (2009), severity 1, on linear RGB.
  const SIGHT = {
    normal: [[1, 0, 0], [0, 1, 0], [0, 0, 1]],
    protan: [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
    deutan: [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
  };
  const lab = (hex: string, sight: number[][]) => {
    expect(hex).toMatch(/^#[0-9a-f]{6}$/i);
    const rgb = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
    const [r, g, b] = sight.map((row) => Math.min(1, Math.max(0, row[0] * rgb[0] + row[1] * rgb[1] + row[2] * rgb[2])));
    const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b);
    const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b);
    const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b);
    return [0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s, 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s, 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s];
  };
  // The nearest the two get, over normal sight and both kinds.
  const apart = (a: string, b: string) => Math.min(...Object.values(SIGHT).map((s) => 100 * Math.hypot(...lab(a, s).map((v, i) => v - lab(b, s)[i]))));

  const PLAIN = ["--og-fill-1", "--og-fill-2", "--og-fill-3"];
  const STATUS = ["--og-fill-up", "--og-fill-down", "--og-fill-rejected", "--og-fill-busy", "--og-incomplete", "--og-average", "--og-disaster"];
  const FLOOR = 8;
  // Pairs known to be closer. Each is held where it is, so none gets worse.
  const CLOSE: Record<string, Record<string, number>> = {
    "omniglass-light": { "--og-fill-2 --og-fill-busy": 1.9 },
    "omniglass-dark": { "--og-fill-3 --og-disaster": 5 },
  };

  for (const theme of Object.keys(CLOSE)) {
    it(`keeps every plain fill apart from every status fill on ${theme}`, () => {
      const hex = tokens(theme);
      const near = PLAIN.flatMap((p) =>
        STATUS.map((s) => ({ pair: `${p} ${s}`, d: apart(hex(p), hex(s)) })).filter(({ pair, d }) => d < (CLOSE[theme][pair] ?? FLOOR)),
      );
      expect(near).toEqual([]);
    });
  }

  // 13.6 is what light teal and up had before the fills were brightened.
  for (const theme of Object.keys(CLOSE)) {
    it(`keeps the first plain fill well apart from up on ${theme}`, () => {
      const hex = tokens(theme);
      expect(apart(hex("--og-fill-1"), hex("--og-fill-up"))).toBeGreaterThanOrEqual(13.6);
    });
  }
});
