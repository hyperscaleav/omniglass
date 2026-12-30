// The colours a property's values draw in (#3094, the #3061 design): the
// Telemetry list's state strips and shares over time, one palette the
// Timeline's Properties lane can share.
//
// A value's colour is its place in the catalog's declared values (the
// property type's validation enum: video-input is hdmi1, hdmi2, hdmi3, dp1,
// usbc), so a value keeps one colour in every row, every view and at every
// range. A value the catalog does not declare (or a key that declares none)
// sorts after the declared ones, alphabetically among the values seen.
//
// On, true and yes are the platform teal; off, false, no and idle are grey: the
// two read as a state that holds and one that does not, never as good and bad.
// Up is the standard green (UP, which the session pill wears too): it shares the
// colour with healthy, and the word beside it tells them apart. Down is red.
// Both go by the word, on every property.
// Values that only differ (HDMI 1, HDMI 2) take teal, violet and berry, none
// of them a warning colour. Beside on, true or yes they leave teal to it and
// take violet and berry. Those three pass the dataviz validator with every
// pair in play on both themes, but for the teal token's lightness on dark
// (L 0.756), which is the platform's own. A fourth value and on repeats them at
// a quieter step, told apart by the hairline between segments and named in
// every segment's tip and the cursor's readout, never by colour alone. A
// session state takes the tone its pill has (components/SessionPill). Only the
// Telemetry list's trend draws a value that held the whole range quiet grey
// (STEADY_TONE): a widget gives a value one colour however long it held.

export const STATE_COLORS = ["var(--og-up)", "#7a5fe0", "#9e4766"] as const;

// Literal, so Tailwind sees every class.
const TONES = ["bg-[var(--og-up)]", "bg-[#7a5fe0]", "bg-[#9e4766]", "bg-[var(--og-up)]/50", "bg-[#7a5fe0]/50", "bg-[#9e4766]/50"];

// Up's one definition: the session pill takes the badge, every strip and lane
// the tone or the fill.
export const UP = { badge: "badge-healthy", tone: "bg-healthy", fill: "var(--og-healthy)" } as const;

// A value with a meaning takes a slot below zero. Session states keep their
// declared order there, so a stack of them reads the way the catalog lists them.
const GREY = -1;
// On, true and yes: a slot of their own, so no plain value can land on it.
const ON_SLOT = -7;
// The palette's slots that are not teal, for plain values beside an on.
const NOT_TEAL = [1, 2, 4, 5];
const MEANT: Record<number, { tone: string; fill: string }> = {
  [GREY]: { tone: "bg-[var(--og-unknown)]", fill: "var(--og-unknown)" },
  [ON_SLOT]: { tone: "bg-[var(--og-up)]", fill: "var(--og-up)" },
  [-6]: { tone: "bg-info", fill: "var(--color-info)" },
  [-5]: UP,
  [-4]: { tone: "bg-info", fill: "var(--color-info)" },
  [-3]: { tone: "bg-error", fill: "var(--color-error)" },
  [-2]: { tone: "bg-warning", fill: "var(--color-warning)" },
};
const SESSION: Record<string, number> = { establishing: -6, up: -5, recovering: -4, down: -3, rejected: -2 };
const ON = new Set(["on", "true", "yes"]);
const OFF = new Set(["off", "false", "no", "idle"]);

export const STEADY_TONE = "bg-base-content/20";
export const STEADY_FILL = "color-mix(in oklch, var(--color-base-content) 20%, transparent)";
export const BUSY_TONE =
  "bg-[repeating-linear-gradient(45deg,color-mix(in_oklch,var(--color-base-content)_14%,transparent)_0_3px,color-mix(in_oklch,var(--color-base-content)_32%,transparent)_3px_4px)]";
export const EMPTY_TONE = "bg-transparent";

// stateTone is a value's background class for the StateStrip primitive.
export function stateTone(index: number): string {
  return index < 0 ? MEANT[index].tone : TONES[index % TONES.length];
}

// stateFill is the same colour as an SVG fill.
export function stateFill(index: number): string {
  if (index < 0) return MEANT[index].fill;
  const i = index % TONES.length;
  const color = STATE_COLORS[i % STATE_COLORS.length];
  return i < STATE_COLORS.length ? color : `color-mix(in oklch, ${color} 50%, transparent)`;
}

// valueColorIndex is a value's palette slot: the slot its meaning gives it,
// else its place in the declared values, else after them, alphabetically among
// the undeclared values seen. key names the property, for the one whose values
// the console already colours.
export function valueColorIndex(declared: readonly string[] | undefined, value: string, seen: readonly string[] = [], key?: string): number {
  if (key === "session-state" && value in SESSION) return SESSION[value];
  if (value === "up" || value === "down") return SESSION[value];
  if (ON.has(value)) return ON_SLOT;
  if (OFF.has(value)) return GREY;
  const d = declared ?? [];
  const rest = [...new Set([...seen, value])].filter((v) => !d.includes(v)).sort();
  const all = [...d, ...rest];
  if (!all.some((v) => ON.has(v))) return all.indexOf(value);
  const plain = all.filter((v) => !ON.has(v) && !OFF.has(v) && v !== "up" && v !== "down");
  return NOT_TEAL[plain.indexOf(value) % NOT_TEAL.length];
}

// declaredValues reads each property type's declared values (its validation
// enum) from the catalog read; a boolean declares false then true.
export function declaredValues(types: readonly { name: string; data_type?: string; validation?: unknown }[]): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const t of types) {
    const e = (t.validation as { enum?: unknown } | undefined)?.enum;
    if (Array.isArray(e)) out.set(t.name, e.map(String));
    else if (t.data_type === "bool") out.set(t.name, ["false", "true"]);
  }
  return out;
}
