// The value drawer's cursor (#3095, the #3061 design), pure: what it snaps
// to and what it says. A metric's cursor lands on the nearest sample; a
// property's on the nearest transition within reach (else it stays
// under the pointer), and names the transition ("Outlet 4: off → on"). From the
// keyboard it steps target by target; Home and End jump to the range's ends.
import type { ValueSpan } from "./timeline_lanes";
import { atWords } from "./trends";

export type Transition = { t: number; text: string };

// laneTransitions are every change across the lanes, oldest first. A lane's
// first stretch is no transition: its start is the range's, or the value's first
// observation. In a swimlane plot (named) each transition says its lane.
export function laneTransitions(lanes: readonly { label: string; spans: readonly ValueSpan[] }[], named: boolean): Transition[] {
  const out: Transition[] = [];
  for (const l of lanes) {
    for (let i = 1; i < l.spans.length; i++) {
      out.push({ t: l.spans[i].from, text: `${named ? `${l.label}: ` : ""}${l.spans[i - 1].value} → ${l.spans[i].value}` });
    }
  }
  return out.sort((a, b) => a.t - b.t);
}

// snapCursor moves t onto the nearest target: always (reach undefined, a
// metric's samples), else only within reach (a property's transitions).
export function snapCursor(targets: readonly number[], t: number, reach?: number): number {
  if (!targets.length) return t;
  let best = targets[0];
  for (const c of targets) if (Math.abs(c - t) < Math.abs(best - t)) best = c;
  return reach === undefined || Math.abs(best - t) <= reach ? best : t;
}

// stepCursor is where a key moves the cursor: the next or previous target
// (from the ends with none set, holding at the last), or a range's end.
// Undefined for a key it does not handle.
export function stepCursor(targets: readonly number[], at: number | undefined, key: string, from: number, to: number): number | undefined {
  if (key === "Home") return from;
  if (key === "End") return to;
  if (!targets.length) return undefined;
  if (key === "ArrowRight") return (at === undefined ? targets[0] : targets.find((t) => t > at)) ?? targets[targets.length - 1];
  if (key === "ArrowLeft") return (at === undefined ? targets[targets.length - 1] : [...targets].reverse().find((t) => t < at)) ?? targets[0];
  return undefined;
}

// cursorText is the cursor's label on the time axis: the exact time, and
// the transition it sits on.
export function cursorText(t: number, transition?: Transition): string {
  return `${atWords(t)}${transition ? ` · ${transition.text}` : ""}`;
}
