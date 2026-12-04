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
// The hues carry no health meaning (no green, amber or red), so up and down
// or on and off read as two states, not as good and bad. The first three
// (blue, copper, berry) are validated as a set on the dark surface with every
// pair in play (the dataviz validator, --pairs all: worst CVD delta E 15.6,
// normal-vision 16.0, each above 3:1). A fourth value and on repeats the hues
// at a quieter step: those are told apart by the hairline between segments
// and named in every segment's tip and in the cursor's readout, never by
// colour alone. A value that held the whole range is quiet grey, whatever it
// is (the architect's ruling closing the design pass).

export const STATE_HEX = ["#3690e3", "#c67544", "#9e4766"] as const;

// Literal, so Tailwind sees every class.
const TONES = ["bg-[#3690e3]", "bg-[#c67544]", "bg-[#9e4766]", "bg-[#3690e3]/50", "bg-[#c67544]/50", "bg-[#9e4766]/50"];

export const STEADY_TONE = "bg-base-content/20";
export const STEADY_FILL = "color-mix(in oklch, var(--color-base-content) 20%, transparent)";
export const BUSY_TONE =
  "bg-[repeating-linear-gradient(45deg,color-mix(in_oklch,var(--color-base-content)_14%,transparent)_0_3px,color-mix(in_oklch,var(--color-base-content)_32%,transparent)_3px_4px)]";
export const EMPTY_TONE = "bg-transparent";

// stateTone is a value's background class for the StateStrip primitive.
export function stateTone(index: number): string {
  return TONES[Math.max(0, index) % TONES.length];
}

// stateFill is the same colour as an SVG fill.
export function stateFill(index: number): string {
  const i = Math.max(0, index) % TONES.length;
  const hex = STATE_HEX[i % STATE_HEX.length];
  return i < STATE_HEX.length ? hex : `color-mix(in oklch, ${hex} 50%, transparent)`;
}

// valueColorIndex is a value's palette slot: its place in the declared
// values, else after them, alphabetically among the undeclared values seen.
export function valueColorIndex(declared: readonly string[] | undefined, value: string, seen: readonly string[] = []): number {
  const d = declared ?? [];
  const i = d.indexOf(value);
  if (i >= 0) return i;
  const rest = [...new Set([...seen, value])].filter((v) => !d.includes(v)).sort();
  return d.length + rest.indexOf(value);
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
