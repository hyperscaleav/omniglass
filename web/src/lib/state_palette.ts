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
// The other hues carry no health meaning, so a word such as on, off or yes is
// never read as good or bad. Green, red, amber and blue are kept for our own
// connection properties (CONNECTION), picked by the property and the value
// together. The strips and lanes draw each meaning with its own fill token
// (app.css): brighter than the text ink on the light theme. The three plain
// hues pass 3:1 on the card and are told apart with red-green colour blindness;
// a fourth value and on repeats them at a quieter step, told apart by the
// hairline between segments and named in every segment's tip and the cursor's
// readout, never by colour alone.

export const STATE_COLORS = ["var(--og-fill-1)", "var(--og-fill-2)", "var(--og-fill-3)"] as const;

// Literal, so Tailwind sees every class.
const TONES = ["bg-[var(--og-fill-1)]", "bg-[var(--og-fill-2)]", "bg-[var(--og-fill-3)]", "bg-[var(--og-fill-1)]/50", "bg-[var(--og-fill-2)]/50", "bg-[var(--og-fill-3)]/50"];

// Up's one definition: the session pill takes the badge, every strip and lane
// the tone or the fill.
export const UP = { badge: "badge-healthy", tone: "bg-[var(--og-fill-up)]", fill: "var(--og-fill-up)" } as const;

// A value with a meaning takes a slot below zero. Session states keep their
// declared order there, so a stack of them reads the way the catalog lists them.
const ESTABLISHING_SLOT = -6;
const UP_SLOT = -5;
const RECOVERING_SLOT = -4;
const DOWN_SLOT = -3;
const REJECTED_SLOT = -2;
const BUSY = { tone: "bg-[var(--og-fill-busy)]", fill: "var(--og-fill-busy)" };
const MEANT: Record<number, { tone: string; fill: string }> = {
  [ESTABLISHING_SLOT]: BUSY,
  [UP_SLOT]: UP,
  [RECOVERING_SLOT]: BUSY,
  [DOWN_SLOT]: { tone: "bg-[var(--og-fill-down)]", fill: "var(--og-fill-down)" },
  [REJECTED_SLOT]: { tone: "bg-[var(--og-fill-rejected)]", fill: "var(--og-fill-rejected)" },
};

// The properties of ours that say whether something answers or a link is up.
const LINK = { up: UP_SLOT, down: DOWN_SLOT };
const CONNECTION: Record<string, Record<string, number>> = {
  "session-state": { ...LINK, establishing: ESTABLISHING_SLOT, recovering: RECOVERING_SLOT, rejected: REJECTED_SLOT },
  "link-state": LINK,
  "icmp-reachable": LINK,
  "endpoint-reachable": LINK,
  "endpoint-responsive": LINK,
  "tcp-open": { open: UP_SLOT, closed: DOWN_SLOT },
};

export const BUSY_TONE =
  "bg-[repeating-linear-gradient(45deg,color-mix(in_oklch,var(--color-base-content)_14%,transparent)_0_3px,color-mix(in_oklch,var(--color-base-content)_32%,transparent)_3px_4px)]";
export const EMPTY_TONE = "bg-transparent";

// stateTone is a value's background class for the StateStrip primitive.
export function stateTone(index: number): string {
  return MEANT[index]?.tone ?? TONES[Math.max(0, index) % TONES.length];
}

// stateFill is the same colour as an SVG fill.
export function stateFill(index: number): string {
  if (MEANT[index]) return MEANT[index].fill;
  const i = Math.max(0, index) % TONES.length;
  const color = STATE_COLORS[i % STATE_COLORS.length];
  return i < STATE_COLORS.length ? color : `color-mix(in oklch, ${color} 50%, transparent)`;
}

// valueColorIndex is a value's palette slot: for a connection property of
// ours, the slot its table gives it, else its place in the declared values,
// else after them, alphabetically among the undeclared values seen.
export function valueColorIndex(declared: readonly string[] | undefined, value: string, seen: readonly string[] = [], key = ""): number {
  const meant = Object.hasOwn(CONNECTION, key) ? CONNECTION[key] : undefined;
  if (meant && Object.hasOwn(meant, value)) return meant[value];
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
