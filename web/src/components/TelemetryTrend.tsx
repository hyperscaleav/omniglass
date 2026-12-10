import { For, Match, Show, Switch, createMemo, createSignal, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import StateStrip from "./StateStrip";
import TimeseriesChart from "./TimeseriesChart";
import Tooltip from "./ui/Tooltip";
import { useCursor } from "../lib/cursor";
import { BUSY_TONE, EMPTY_TONE, STEADY_FILL, STEADY_TONE, stateFill, stateTone } from "../lib/state_palette";
import { cursorStep } from "../lib/timeline_lanes";
import { atWords, envelope, seriesReach, envelopeAt, shareOverTime, stripModel, trendBuckets, type TrendWindow } from "../lib/trends";
import type { RowTrend } from "../lib/telemetry_trends";

// The Telemetry list's Trend cell (#3094, the #3061 design). Every trend sits
// in one 16px box at the cell's real width, over the page's range:
//
//   a metric             its sparkline
//   a property           its state strip: a segment per stretch of a value in
//                        that value's stable colour, a value held the whole
//                        range quiet grey, too many changes one busy band
//   a metric key with    the envelope: a faint band from the lowest to the
//   instances            highest instance, a dominant median line over it
//   a property key with  the share over time: how many instances held each
//   instances            value at each moment
//
// One cursor (lib/cursor's CursorProvider, around the list) is shared by
// every row: pointing at any trend draws a hairline at the same instant in
// every row, with a dot where a line crosses it; only the row under the
// pointer (or the focused trend) shows a readout; the Trend header names the
// instant. A trend is a tab stop: the arrow keys move the cursor, Home and
// End jump to the range's ends, Escape clears it.

// A value's palette slot for a key (lib/state_palette's valueColorIndex over
// the catalog's declared values).
export type ColorOf = (key: string, value: string, seen: readonly string[]) => number;

function useWidth(): [() => number, (el: HTMLElement) => void] {
  const [w, setW] = createSignal(0);
  const ref = (el: HTMLElement) => {
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => setW(Math.round(e.contentRect.width)));
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  };
  // jsdom lays nothing out: the narrowest a trend draws.
  return [() => w() || 96, ref];
}

const inWindow = (t: number | undefined, w: TrendWindow) => (t !== undefined && t >= w.from && t <= w.to ? t : undefined);

// The Trend column's header: the word, its teaching tip, and the cursor's
// instant while one is set.
export function TrendHeader(p: { rangeText: string }): JSX.Element {
  const cursor = useCursor();
  return (
    <span data-testid="trend-header" class="inline-flex items-baseline gap-1 whitespace-nowrap">
      <Tooltip as="span" tabIndex={0} content={`Each value over the page's range (${p.rangeText}). Point at any trend, or focus one and use the arrow keys, to read every row at one instant; the Value column stays current.`}>
        Trend
      </Tooltip>
      <Show when={cursor.at()}>{(t) => <span data-testid="trend-header-at" class="font-data text-base-content/85 tabular-nums">· {atWords(t())}</span>}</Show>
    </span>
  );
}

// The box every trend sits in: the shared cursor's pointer and keyboard,
// its hairline, and the row's readout tooltip.
function TrendBox(p: { window: TrendWindow; label: string; readout: (t: number) => string; children: JSX.Element }): JSX.Element {
  const cursor = useCursor();
  const [here, setHere] = createSignal(false);
  const t = () => inWindow(cursor.at(), p.window);
  const pct = () => (t() === undefined ? 0 : ((t()! - p.window.from) / Math.max(p.window.to - p.window.from, 1)) * 100);
  const text = () => (t() !== undefined ? p.readout(t()!) : undefined);
  const range = () => ({ from: p.window.from, to: p.window.to });
  return (
    <div
      data-testid="trend-box"
      tabindex={0}
      role="img"
      aria-label={text() ? `${p.label}. ${text()}` : p.label}
      aria-keyshortcuts="ArrowLeft ArrowRight Home End Escape"
      class="relative flex h-4 w-full min-w-24 cursor-crosshair items-center rounded-sm focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
      onMouseEnter={() => setHere(true)}
      onMouseMove={(e) => {
        const r = e.currentTarget.getBoundingClientRect();
        if (r.width <= 0) return;
        cursor.set(p.window.from + ((e.clientX - r.left) / r.width) * (p.window.to - p.window.from));
      }}
      onMouseLeave={() => {
        setHere(false);
        cursor.set(undefined);
      }}
      onFocus={() => setHere(true)}
      onBlur={() => {
        setHere(false);
        cursor.set(undefined);
      }}
      onKeyDown={(e) => {
        if (e.key === "Escape") return cursor.set(undefined);
        const next = e.key === "ArrowLeft" ? cursorStep(t(), range(), -1) : e.key === "ArrowRight" ? cursorStep(t(), range(), 1) : e.key === "Home" ? p.window.from : e.key === "End" ? p.window.to : undefined;
        if (next === undefined) return;
        e.preventDefault();
        cursor.set(next);
      }}
    >
      <div class="flex h-4 w-full items-center">{p.children}</div>
      <Show when={t() !== undefined}>
        <span data-testid="trend-hairline" aria-hidden="true" class="pointer-events-none absolute inset-y-0 z-10 w-px bg-base-content/60" style={{ left: `${pct()}%` }} />
      </Show>
      {/* The readout: one house Tooltip anchored at the cursor's x in the
          row under the pointer (or the focused trend), never in the others. */}
      <Tooltip
        as="span"
        aria-hidden="true"
        data-testid="trend-readout-anchor"
        class="pointer-events-none absolute top-0 h-4 w-px"
        style={{ left: `${pct()}%` }}
        open={here() && !!text()}
        placement="top"
        contentTestId="trend-readout"
        content={text() ?? ""}
      />
    </div>
  );
}

// TrendCell is a row's Trend cell: its trend in the box, or a quiet dash
// where the range holds none.
export function TrendCell(p: { trend?: RowTrend; window?: TrendWindow; label: string; colorOf: ColorOf; readout: (t: number) => string }): JSX.Element {
  return (
    <Show when={p.trend && p.window ? { trend: p.trend, window: p.window } : undefined} fallback={<span data-testid="trend-none" class="text-[11px] text-faint">-</span>}>
      {(x) => (
        <TrendBox window={x().window} label={summary(x().trend, p.label)} readout={p.readout}>
          <Switch>
            <Match when={x().trend.kind === "spark" && (x().trend as Extract<RowTrend, { kind: "spark" }>)}>
              {(s) => (
                <span data-testid="trend-spark" class="block w-full">
                  <TimeseriesChart spark sync fluid buckets={s().buckets} resolutionMs={x().window.stepMs} reachMs={seriesReach(s().buckets, x().window.stepMs)} unit={s().unit} now={x().window.to} windowMs={x().window.to - x().window.from} />
                </span>
              )}
            </Match>
            <Match when={x().trend.kind === "strip" && (x().trend as Extract<RowTrend, { kind: "strip" }>)}>
              {(s) => <Strip trend={s()} window={x().window} colorOf={p.colorOf} />}
            </Match>
            <Match when={x().trend.kind === "envelope" && (x().trend as Extract<RowTrend, { kind: "envelope" }>)}>
              {(s) => <Envelope trend={s()} window={x().window} />}
            </Match>
            <Match when={x().trend.kind === "share" && (x().trend as Extract<RowTrend, { kind: "share" }>)}>
              {(s) => <Share trend={s()} window={x().window} colorOf={p.colorOf} />}
            </Match>
          </Switch>
        </TrendBox>
      )}
    </Show>
  );
}

// What a trend shows, for a screen reader, before the cursor reads it.
function summary(t: RowTrend, label: string): string {
  switch (t.kind) {
    case "spark":
      return `${label} over the range`;
    case "strip": {
      const n = Math.max(t.spans.length - 1, 0);
      return `${label}: ${n === 0 ? "unchanged in range" : `${n} ${n === 1 ? "change" : "changes"} in range`}`;
    }
    case "envelope":
      return `${label}: lowest, median and highest across ${t.total} ${t.noun} over the range`;
    case "share":
      return `${label}: how many of ${t.total} ${t.noun} held each value over the range`;
  }
}

const NONE = "\u0000none";
const BUSY = "\u0000busy";

function Strip(p: { trend: Extract<RowTrend, { kind: "strip" }>; window: TrendWindow; colorOf: ColorOf }): JSX.Element {
  const [w, ref] = useWidth();
  const m = createMemo(() => stripModel(p.trend.spans, p.window, w()));
  const seen = () => p.trend.spans.map((s) => s.value);
  const tone = (v: string) => (v === NONE ? EMPTY_TONE : v === BUSY ? BUSY_TONE : m().steady ? STEADY_TONE : stateTone(p.colorOf(p.trend.key, v, seen())));
  return (
    <span ref={ref} data-testid="trend-strip" data-changes={m().changes} data-steady={m().steady ? "true" : "false"} data-busy={m().busy ? "true" : "false"} class="block w-full">
      <StateStrip
        segments={m().segments.map((s) => ({ value: s.busy ? BUSY : (s.value ?? NONE), weight: s.weight }))}
        tone={tone}
        height="h-1.5"
        track="gap-px rounded-sm"
      />
    </span>
  );
}

function Envelope(p: { trend: Extract<RowTrend, { kind: "envelope" }>; window: TrendWindow }): JSX.Element {
  const [w, ref] = useWidth();
  const cursor = useCursor();
  const H = 16;
  const pts = createMemo(() => envelope(p.trend.series, p.window.stepMs));
  const lo = () => Math.min(...pts().map((b) => b.min));
  const hi = () => Math.max(...pts().map((b) => b.max));
  const x = (t: number) => ((t - p.window.from) / Math.max(p.window.to - p.window.from, 1)) * w();
  const y = (v: number) => (hi() === lo() ? H / 2 : 2 + (1 - (v - lo()) / (hi() - lo())) * (H - 4));
  const band = () => {
    const m = pts();
    if (!m.length) return "";
    const top = m.map((b) => `${x(b.t)},${y(b.max)}`).join(" L");
    const bottom = [...m].reverse().map((b) => `${x(b.t)},${y(b.min)}`).join(" L");
    return `M${top} L${bottom} Z`;
  };
  const line = (k: "min" | "med" | "max") => pts().map((b, i) => `${i ? "L" : "M"}${x(b.t)},${y(b[k])}`).join(" ");
  const at = () => {
    const t = inWindow(cursor.at(), p.window);
    return t === undefined ? undefined : envelopeAt(pts(), t, p.window.stepMs);
  };
  return (
    <span ref={ref} data-testid="trend-envelope" class="block w-full">
      <svg width={w()} height={H} viewBox={`0 0 ${w()} ${H}`} class="block w-full" aria-hidden="true" preserveAspectRatio="none">
        {/* A range, not a fill: a faint band edged by thin min and max lines,
            the median dominant over it. */}
        <path d={band()} class="fill-primary/10" />
        <path data-testid="envelope-min" d={line("min")} class="stroke-primary/45" stroke-width="0.75" fill="none" />
        <path data-testid="envelope-max" d={line("max")} class="stroke-primary/45" stroke-width="0.75" fill="none" />
        <path data-testid="envelope-median" d={line("med")} class="stroke-primary" stroke-width="1.75" fill="none" stroke-linejoin="round" />
        {/* The newest point, as a sparkline ends on one: a key read once in
            the range still shows where it stands. */}
        <Show when={pts().at(-1)}>{(b) => <circle data-testid="envelope-end-dot" cx={x(b().t)} cy={y(b().med)} r="2" class="fill-primary" />}</Show>
        <Show when={at()}>{(b) => <circle data-testid="envelope-cursor-dot" cx={x(b().t)} cy={y(b().med)} r="2.5" class="fill-primary stroke-base-100" stroke-width="1" pointer-events="none" />}</Show>
      </svg>
    </span>
  );
}

function Share(p: { trend: Extract<RowTrend, { kind: "share" }>; window: TrendWindow; colorOf: ColorOf }): JSX.Element {
  const [w, ref] = useWidth();
  const H = 10;
  const seen = () => p.trend.histories.flatMap((h) => h.map((s) => s.value));
  const order = (v: string) => p.colorOf(p.trend.key, v, seen());
  const model = createMemo(() => shareOverTime(p.trend.histories, p.window, trendBuckets(w()), order));
  const x = (t: number) => ((t - p.window.from) / Math.max(p.window.to - p.window.from, 1)) * w();
  const filled = () => model().buckets.filter((b) => b.total > 0);
  return (
    <span ref={ref} data-testid="trend-share" data-uniform={model().uniform ? "true" : "false"} class="block w-full">
      <svg width={w()} height={H} viewBox={`0 0 ${w()} ${H}`} class="block w-full" aria-hidden="true" preserveAspectRatio="none">
        <Show
          when={!model().uniform}
          fallback={
            <Show when={filled().length > 0}>
              <rect x={x(filled()[0].t0)} y="0" width={Math.max(x(filled().at(-1)!.t1) - x(filled()[0].t0), 1)} height={H} rx="2" style={{ fill: STEADY_FILL }} />
            </Show>
          }
        >
          <For each={model().buckets}>
            {(b) => {
              let acc = 0;
              return (
                <For each={b.counts}>
                  {([v, k]) => {
                    const y0 = (acc / b.total) * H;
                    acc += k;
                    return <rect data-value={v} x={x(b.t0)} y={y0} width={Math.max(x(b.t1) - x(b.t0), 0.5)} height={(k / b.total) * H} style={{ fill: stateFill(order(v)) }} />;
                  }}
                </For>
              );
            }}
          </For>
        </Show>
      </svg>
    </span>
  );
}
