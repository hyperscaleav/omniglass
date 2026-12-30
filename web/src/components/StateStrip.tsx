import { Repeat, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";

// StateStrip is the console's one horizontal state-over-time strip: a rounded bar
// split into weighted segments, one per contiguous stretch in a single state, with
// an optional trailing hint. It is deliberately dumb about MEANING: the caller maps
// a state value to its tone class, so the same primitive draws interface
// availability (up / down) and fleet health (healthy / degraded /
// outage, and incomplete in
// history an older release recorded) without
// either surface inventing a second timeline idiom.
//
// The segments come from lib/timeline's `spans`, which turns recorded transitions into
// weights. Both halves are shared on purpose: a strip drawn from samples and a
// strip drawn from transitions look identical and mean different things, so the
// derivation and the drawing travel together.

export type StripSegment = {
  value: string;
  // Share of the window, 0..1. Rendered as a flex weight, floored so a very short
  // stretch is still a visible sliver rather than nothing.
  weight: number;
  // Per-segment hover text, e.g. how long that state lasted and when it began.
  title?: string;
  // Hover card (the Tooltip wrapper): verdict, from, to, duration. Also
  // exposed as data-segment so a test can read it without a hover.
  tip?: string;
};

export default function StateStrip(props: {
  segments: StripSegment[];
  // state value -> a background class (bg-success, bg-error, ...).
  tone: (value: string) => string;
  // Hover text for the bar as a whole (what window it covers).
  title?: string;
  // Height class; the default matches the interface rows.
  height?: string;
  // Labels under the bar's left and right ends (where the window starts and ends).
  startLabel?: string;
  endLabel?: string;
  // The trailing hint beside the bar (an uptime percentage, a change count).
  children?: JSX.Element;
  // The bar's track, in place of the rounded grey one: a trend in the
  // Telemetry list (#3094) draws on no track, a hairline between segments.
  track?: string;
}) {
  // A caller's `segments={build()}` is a getter, which builds the list again on
  // every read: read it once.
  const segments = createMemo(() => props.segments);
  return (
    // og-statestrip is a capture hook, not styling: the segment weights (and
    // the trailing hint) divide by the capture's own clock, so the shot
    // pipeline masks the whole row by this class (#780's 40px flap was this
    // strip breathing between two honest captures).
    <div class="og-statestrip flex flex-col gap-0.5">
      <div class="flex items-center gap-2">
        <Tooltip as="div" class={`flex ${props.height ?? "h-2"} flex-1 overflow-hidden ${props.track ?? "rounded-full bg-base-300"}`} content={props.title}>
          {/* By position, not by object: a caller's clock hands new segments on
              every tick, and a rebuilt one would drop its hover card. */}
          <Repeat count={segments().length}>
            {(i) => {
              const s = () => segments()[i];
              return (
                <Show
                  when={s()?.tip}
                  fallback={<Tooltip as="div" class={props.tone(s()?.value)} style={{ flex: `${Math.max(s()?.weight ?? 0, 0.001)} 1 0%` }} content={s()?.title} />}
                >
                  <Tooltip as="div" content={s()?.tip} class={props.tone(s()?.value)} style={{ flex: `${Math.max(s()?.weight ?? 0, 0.001)} 1 0%` }} data-segment={s()?.tip}>
                    {null}
                  </Tooltip>
                </Show>
              );
            }}
          </Repeat>
        </Tooltip>
        {props.children}
      </div>
      <Show when={props.startLabel || props.endLabel}>
        <div class="flex justify-between text-[10px] text-faint">
          <span data-testid="strip-start">{props.startLabel}</span>
          <span data-testid="strip-end">{props.endLabel}</span>
        </div>
      </Show>
    </div>
  );
}
