// The range a view widget draws (#1831): where the server's clock is now, and
// so where the window ends. Pure: a caller says what time it is.
import type { ViewBinding, ViewResult } from "./binding";

export type ViewClock = {
  // The range the history answered, and when this tab got it.
  from: number;
  to: number;
  // The server's clock at the read.
  asOf: number;
  receivedAt: number;
  // The newest live row's time, rows stamped far ahead left out.
  newest: number;
};

export const viewClock = (r: ViewResult, receivedAt: number): ViewClock => ({ from: Date.parse(r.from), to: Date.parse(r.to), asOf: Date.parse(r.now ?? r.to), receivedAt, newest: 0 });

// How far a live row may end the window past the server's clock: enough for a
// row that lands between two clock ticks. A fast device clock stamps further,
// and must not push everything else out of the window.
const AHEAD_MS = 30_000;

// serverNow is the server's clock at this tab's clock: its clock at the read
// plus the time since the history arrived.
export const serverNow = (s: ViewClock, clock: number) => s.asOf + Math.max(clock - s.receivedAt, 0);

// newestAfter is s.newest once rows stamped at times have landed.
export function newestAfter(s: ViewClock, times: string[], clock: number): number {
  const limit = serverNow(s, clock) + AHEAD_MS;
  return Math.max(s.newest, ...times.map((t) => Date.parse(t)).filter((t) => t <= limit));
}

// windowAt is the range on screen at clock. A range with an end holds still.
// Any other ends now, as the server's clock had it, so a browser set wrong
// does not move the window.
export function windowAt(b: ViewBinding, s: ViewClock, clock: number): { now: number; windowMs: number } {
  const now = b.to ? s.to : Math.max(serverNow(s, clock), s.newest);
  return { now, windowMs: b.window_seconds ? b.window_seconds * 1000 : Math.max(now - s.from, 1) };
}

// Two entities may share a name: the end of the id tells them apart.
export function entityNames(entities: readonly { id: string; name: string }[]): Map<string, string> {
  const count = new Map<string, number>();
  for (const e of entities) count.set(e.name, (count.get(e.name) ?? 0) + 1);
  return new Map(entities.map((e) => [e.id, count.get(e.name)! > 1 ? `${e.name} (${e.id.slice(-4)})` : e.name]));
}
