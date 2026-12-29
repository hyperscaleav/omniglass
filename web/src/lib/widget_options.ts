// The options each widget type takes (#1831). A dashboard stores options as
// whatever JSON its writer sent (the server does not check what they mean), so
// each type reads its own here: what it cannot read it leaves out.

export type NoOptions = Record<string, never>;

export type Threshold = {
  value: number;
  tone: "warning" | "error";
  // Which side of the value is past it.
  when: "above" | "below";
};

export type MetricCardOptions = {
  // Draw the value's history under it.
  sparkline: boolean;
  thresholds: Threshold[];
};

export const noOptions = (_raw?: unknown): NoOptions => ({});

export function metricCardOptions(raw: unknown): MetricCardOptions {
  const o = (raw ?? {}) as { sparkline?: unknown; thresholds?: unknown };
  const thresholds: Threshold[] = [];
  for (const t of Array.isArray(o.thresholds) ? o.thresholds : []) {
    const { value, tone, when = "above" } = (t ?? {}) as Partial<Record<keyof Threshold, unknown>>;
    if (typeof value !== "number" || !Number.isFinite(value)) continue;
    if (tone !== "warning" && tone !== "error") continue;
    if (when !== "above" && when !== "below") continue;
    thresholds.push({ value, tone, when });
  }
  return { sparkline: o.sparkline === true, thresholds };
}

// thresholdFor is the threshold a value is past: an error one before a warning.
export function thresholdFor(value: number | undefined, thresholds: Threshold[]): Threshold | undefined {
  if (value === undefined) return undefined;
  const past = thresholds.filter((t) => (t.when === "above" ? value > t.value : value < t.value));
  return past.find((t) => t.tone === "error") ?? past[0];
}
