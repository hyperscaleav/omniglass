// The timeline widget's layers (#1832): its own binding, then one per overlay,
// each reading the same entities over the same range. Pure.
import type { ViewBinding } from "./binding";
import type { TimelineLayer } from "./widget_options";

// How many buckets a metric line is asked for, and the most events a lane holds.
const METRIC_BUCKETS = 120;
export const TIMELINE_EVENTS = 1000;

export function rangeMs(b: ViewBinding, now: number): number {
  if (b.window_seconds) return b.window_seconds * 1000;
  return Math.max((b.to ? Date.parse(b.to) : now) - (b.from ? Date.parse(b.from) : now), 1);
}

// A step past an hour is a whole number of hours, which the hourly trends answer.
function stepSeconds(ms: number): number {
  const s = Math.max(Math.ceil(ms / 1000 / METRIC_BUCKETS), 1);
  return s > 3600 ? Math.ceil(s / 3600) * 3600 : s;
}

function shaped(b: ViewBinding, now: number): ViewBinding {
  const { step_seconds, severity: _s, source: _o, page: _p, limit, ...base } = b;
  if (b.primitive === "metric") return { ...base, step_seconds: step_seconds ?? stepSeconds(rangeMs(b, now)) };
  if (b.primitive === "event") return { ...base, limit: limit ?? TIMELINE_EVENTS };
  return base;
}

export function timelineLayers(b: ViewBinding, overlays: readonly TimelineLayer[], now: number): ViewBinding[] {
  const { kind, refs, filter, from, to, window_seconds } = b;
  const selector = Object.fromEntries(Object.entries({ kind, refs, filter, from, to, window_seconds }).filter(([, v]) => v !== undefined)) as Pick<ViewBinding, "kind">;
  return [b, ...overlays.map((o): ViewBinding => ({ ...selector, primitive: o.primitive, ...(o.keys ? { keys: o.keys } : {}) }))].map((l) => shaped(l, now));
}

// How far the cursor reaches for a sample: a step, or the usual gap between
// samples when they are sparser than that, so a line reads a value along its
// length and a real hole still reads as none.
export function sampleReach(times: readonly number[], stepMs: number): number {
  const gaps = times.slice(1).map((t, i) => t - times[i]).sort((a, b) => a - b);
  return Math.max(stepMs, gaps[Math.floor(gaps.length / 2)] ?? 0);
}
