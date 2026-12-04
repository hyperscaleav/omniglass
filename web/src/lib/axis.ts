// The value drawer's axes (#3095, the #3061 design), pure.
//
//   niceTicks   value ticks on a 1, 2, 2.5, 5 step ladder covering the data,
//               so an axis reads 0, 10%, 20%, 30% or 0, 20, 40, never the raw
//               ends (9.6%, 20.0%, 30.4%)
//   timeTicks   instants on a whole-minute, whole-hour or whole-day step, at
//               most `max` of them in the window, aligned to the step in the
//               viewer's local time (a whole hour, a quarter past, midnight)
import { fmtClock, fmtDay } from "./format";

const LADDER = [1, 2, 2.5, 5, 10];

// niceStep is the smallest step on the ladder that splits span into at most
// count steps.
export function niceStep(span: number, count: number): number {
  const raw = span / Math.max(count, 1);
  if (!(raw > 0) || !Number.isFinite(raw)) return 1;
  const mag = 10 ** Math.floor(Math.log10(raw));
  return (LADDER.find((m) => m * mag >= raw * (1 - 1e-9)) ?? 10) * mag;
}

// Floating steps (0.1 * 3) are snapped to the step's own precision.
const exact = (v: number) => Number(v.toPrecision(12));

// niceTicks is a value axis over [lo, hi]: whole steps from at or below lo
// to at or above hi. A flat series is padded, so its line sits mid-axis; a
// series that never goes below zero never draws an axis below it (a count
// of nothing reads 0 up, not -1 to 1).
export function niceTicks(lo: number, hi: number, count = 4): number[] {
  if (!Number.isFinite(lo) || !Number.isFinite(hi)) return [];
  const floor = lo >= 0;
  if (lo === hi) {
    const pad = Math.abs(lo) * 0.1 || 1;
    lo -= pad;
    hi += pad;
  }
  if (floor) lo = Math.max(lo, 0);
  const step = niceStep(hi - lo, count);
  const start = Math.floor(lo / step + 1e-9);
  const end = Math.ceil(hi / step - 1e-9);
  const out: number[] = [];
  for (let k = start; k <= end && out.length < 20; k++) out.push(exact(k * step) || 0);
  return out;
}

const MIN = 60_000;
const DAY = 1440 * MIN;
const STEPS_MIN = [1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720, 1440, 2880, 7 * 1440];

// timeStep is the time axis's step over [from, to]: the finest whole step
// that keeps at most max ticks.
export function timeStep(from: number, to: number, max = 6): number {
  const span = to - from;
  const stepMin = STEPS_MIN.find((m) => span / (m * MIN) <= max) ?? STEPS_MIN[STEPS_MIN.length - 1];
  return stepMin * MIN;
}

// timeTicks are the time axis's instants inside [from, to].
export function timeTicks(from: number, to: number, max = 6): number[] {
  if (!(to - from > 0)) return [];
  const step = timeStep(from, to, max);
  // Align in local time: the zone's offset at the window's start.
  const offset = new Date(from).getTimezoneOffset() * MIN;
  const first = Math.ceil((from - offset) / step) * step + offset;
  const out: number[] = [];
  for (let t = first; t <= to && out.length < 50; t += step) out.push(t);
  return out;
}

// timeTickLabel is a tick as the axis says it: a time of day, or the day at
// a step of a day or more.
export function timeTickLabel(t: number, stepMs: number): string {
  const iso = new Date(t).toISOString();
  return stepMs >= DAY ? fmtDay(iso, { local: true }) : fmtClock(iso);
}
