import { For, Show, createMemo } from "solid-js";
import Eyebrow from "./Eyebrow";
import StateStrip from "./StateStrip";
import { fmtTime, rel } from "../lib/format";
import { durationText, share, spans, withCarriedIn, type Span } from "../lib/timeline";
import type { HealthTransition } from "../lib/health";

// HealthHistory renders the recorded transitions: the moments this system or location
// changed health, and how long each state held.
//
// This is the durable requirement behind the whole health design. A live badge
// answers "is it broken now", which an operator can also get by walking into the
// room. The question a console has to answer weeks later is "when exactly did this
// go unhealthy, and for how long", and only a recorded transition can answer it: a sample
// says what a poller happened to see, a transition says what actually changed and when.
// So the strip is drawn from transitions, never from samples, and each stretch is
// labelled with its real duration rather than a bucket.
//
// The bar is the shared StateStrip, the same primitive the endpoint availability
// strip uses, drawn from the same lib/timeline spans. One timeline idiom in the
// console, two things measured with it.

// Every health the domain has, because the fallback below is the NO-DATA tone:
// a health missing from this map renders as though it were never measured
// (#631, found in review when incomplete first became recordable).
const TONE: Record<string, string> = {
  healthy: "bg-healthy",
  incomplete: "bg-incomplete",
  degraded: "bg-warning",
  outage: "bg-error",
};
const tone = (v: string) => TONE[v] ?? "bg-base-300";

const PILL: Record<string, string> = {
  healthy: "badge-healthy",
  incomplete: "badge-incomplete",
  degraded: "badge-warning",
  outage: "badge-error",
};
const pill = (v: string) => PILL[v] ?? "badge-ghost";

export default function HealthHistory(props: {
  transitions: HealthTransition[];
  // The current health, so a window with no recorded change still draws as the
  // state it is in rather than as an empty bar.
  health?: string;
  // What the window covers, in the API's terms.
  window?: string;
  // Strip only, no per-span rows: for a surface that narrates the spans
  // itself (the history tab's health history list) and would otherwise say
  // everything twice.
  compact?: boolean;
  // False leaves out the healthy share beside the bar, for a surface whose
  // range is not the Uptime figure's.
  share?: boolean;
  // The caller's clock, for a surface whose other readings share one now (the
  // system Activity tab, #2723) so the bar's newest segment ends where they do.
  now?: number;
  // The window's start and the health in force then (the read's carried_in,
  // #2741): the bar opens at the start, so it covers the same window as the
  // Uptime beside it. With nothing carried in it opens at the first transition.
  from?: number;
  carriedIn?: string | null;
  // What the bar's right end is called: "now" unless the window ended before
  // it (a custom range), when it names that end.
  endLabel?: string;
  // The window's short name beside the label ("Last 1 hour"). Without it the
  // strip names the span it covers from `from`, else the read's default.
  windowLabel?: string;
}) {
  // Pinned at setup unless the caller drives it, like the availability strip: a
  // strip whose "now" moved under it would re-weight every segment on an
  // unrelated re-render.
  const pinned = Date.now();
  const now = () => props.now ?? pinned;
  const transitions = () => props.transitions ?? [];
  const list = createMemo<Span<string>[]>(() =>
    spans(withCarriedIn(transitions().map((t) => ({ ts: t.ts, value: t.health })), props.carriedIn, props.from), props.health ?? null, now()),
  );
  // Newest first for the reading order: what it is now, then what it was before.
  const rows = createMemo(() => [...list()].reverse());
  // Each segment's hover: health, from, to, how long it held.
  const segments = createMemo(() =>
    list().map((s) => ({
      ...s,
      tip:
        s.to > s.from
          ? `${s.value}: ${fmtTime(new Date(s.from).toISOString())} to ${s.to >= now() - 1000 ? (props.endLabel ?? "now") : fmtTime(new Date(s.to).toISOString())} (${durationText(s.to - s.from)})`
          : undefined,
    })),
  );
  const startLabel = () => (list().length && list()[0].to > list()[0].from ? fmtTime(new Date(list()[0].from).toISOString()) : undefined);
  const healthy = createMemo(() => share(list(), (v) => v === "healthy"));
  const windowName = () => props.windowLabel ?? (props.from === undefined ? "30 days" : durationText(now() - props.from));

  return (
    <div class="flex flex-col gap-2">
      {/* The pedagogy rides the (i), never the flow (#790, tooltips-not-prose):
          an operator scans this section, and the model it teaches is one hover
          away on the label. */}
      <Eyebrow
        label="History"
        hint={`One entry per transition, never a sample: ${props.window ?? "the recorded transitions over the last 30 days"}. This is what answers "when exactly did it go unhealthy", read back weeks later.`}
        right={<Show when={!props.compact}><span data-testid="history-window" class="shrink-0 text-[10.5px] text-faint">{windowName()}</span></Show>}
      />

      {/* In compact form the surface beside this strip owns the number (the
          history tab's uptime card), so the trailing hint would say it twice. */}
      <StateStrip segments={segments()} startLabel={startLabel()} endLabel={startLabel() ? (props.endLabel ?? "now") : undefined} tone={tone} height="h-2.5" title="Health over the recorded window">
        <Show when={!props.compact && props.share !== false}>
          <Show when={healthy() !== null} fallback={<span class="text-[11px] text-faint">no data</span>}>
            <span class="w-20 shrink-0 text-right text-[11px] tabular-nums text-muted">{healthy()}% healthy</span>
          </Show>
        </Show>
      </StateStrip>

      <Show when={!props.compact}>
      <Show
        when={transitions().length}
        fallback={
          <p class="rounded-box border border-dashed border-base-300 px-3 py-3 text-center text-[12px] text-faint">
            No change recorded in this window. Nothing has moved since before it began.
          </p>
        }
      >
        <div class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={rows()}>
            {(s, i) => {
              const current = () => i() === 0;
              return (
                <div class="flex flex-wrap items-baseline gap-2 px-3 py-2">
                  <span class={`badge badge-soft badge-sm shrink-0 ${pill(s.value)}`}>{s.value}</span>
                  <span class="text-[12px] text-base-content/70">
                    <Show when={current()} fallback="from">
                      since
                    </Show>{" "}
                    {fmtTime(new Date(s.from).toISOString())}
                  </span>
                  <span class="text-[11px] text-faint">({rel(new Date(s.from).toISOString())})</span>
                  <span class="flex-1" />
                  <span class="tnum shrink-0 text-[11.5px] text-muted">
                    <Show when={current()} fallback={`held ${durationText(s.to - s.from)}`}>
                      {durationText(s.to - s.from)} and counting
                    </Show>
                  </span>
                </div>
              );
            }}
          </For>
        </div>
      </Show>
      </Show>
    </div>
  );
}
