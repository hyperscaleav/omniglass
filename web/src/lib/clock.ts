import { createSignal, onCleanup, type Accessor } from "solid-js";
import { pageHeld } from "./session_gate";

// Every clock here stands still while the sign-in box is open (#4194).
const moves = (set: (t: number) => void) => () => {
  if (!pageHeld()) set(Date.now());
};

// createClock is a ticking now (#934): the current time, re-read every
// `every` milliseconds for the life of the owning component. An age read
// against it moves with time itself, not with the data: a poll that returns
// the same answer changes nothing a query can see, and an outpost that has died
// leaves its last answer standing, so only the clock can say it is old.
export function createClock(every: number): Accessor<number> {
  const [now, setNow] = createSignal(Date.now());
  const id = setInterval(moves(setNow), every);
  onCleanup(() => clearInterval(id));
  return now;
}

// CLOCK_TICK_MS is the cadence an age on screen moves at: a second, the
// finest grain any age is written in.
export const CLOCK_TICK_MS = 1_000;

// createMinuteClock is a now that moves when the minute turns, not 60 seconds
// after the page opened. A window that ends at the next whole minute reads
// right only if it moves at that minute; a clock that ticks off the open time
// leaves the window stale for the rest of the minute. It reads the real clock
// each time, so a timer that fires a hair early just sets one more short timer.
export function createMinuteClock(): Accessor<number> {
  const [now, setNow] = createSignal(Date.now());
  let id: ReturnType<typeof setTimeout>;
  const move = moves(setNow);
  const arm = () => {
    const t = Date.now();
    id = setTimeout(() => {
      move();
      arm();
    }, (Math.floor(t / 60_000) + 1) * 60_000 - t + 1);
  };
  arm();
  onCleanup(() => clearTimeout(id));
  return now;
}
