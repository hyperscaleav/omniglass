import { For, Show, createMemo, createSignal, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import { niceTicks, timeStep, timeTickLabel, timeTicks } from "../lib/axis";
import type { Cursor } from "../lib/cursor";
import { cursorText, snapCursor, stepCursor, laneTransitions } from "../lib/plot_cursor";
import { stateFill } from "../lib/state_palette";
import type { ValueSpan } from "../lib/timeline_lanes";
import { shareOverTime, trendBuckets, type EnvelopePoint } from "../lib/trends";
import { formatValue, valueWords } from "../lib/value_format";
import type { ColorOf } from "./TelemetryTrend";

// DrawerPlot is the value drawer's one plot (#3095, the #3061 design). Three
// shapes share one frame, a time x-axis along the bottom:
//
//   lines   a metric: one line, each instance's line, or the median over a
//           band from the lowest to the highest instance; a y-axis on nice
//           steps in the value's unit
//   strip   a property: its stretches, each labelled where it fits
//   lanes   a property with instances: an "All" row of the share in each
//           value, then a swimlane per instance, the instances the y-axis
//
// Pointing at it, or dragging across it, moves the drawer's cursor, which
// every plot in the drawer shares. A metric's cursor snaps to the nearest
// sample, a property's to the nearest transition within 8px, and its label
// on the time axis says the exact time and names the transition ("05:59:42 PM ·
// Outlet 4: off → on"). Focused, the arrows step sample by sample or transition by
// transition, Home and End jump to the ends, Escape clears it. Pointing at an
// instance's line or lane highlights it (the drawer highlights the same
// instance in its table) and dims the rest.

export type PlotLine = { id: string; label: string; points: { t: number; v: number }[] };
export type PlotLane = { id: string; label: string; spans: ValueSpan[] };

const AXIS_H = 20;
const SNAP_PX = 8;
const LANE_H = 14;
const LANE_GAP = 3;
const ALL_H = 12;
const LINES_H = 160;
const STRIP_H = 24;

export default function DrawerPlot(p: {
  mode: "lines" | "strip" | "lanes";
  label: string;
  from: number;
  to: number;
  cursor: Cursor;
  lines?: PlotLine[];
  envelope?: EnvelopePoint[];
  unit?: string;
  lanes?: PlotLane[];
  // The property key, whose values' stable colours the strip and lanes wear.
  colorKey?: string;
  colorOf?: ColorOf;
  highlight?: string;
  onHighlight?: (id: string | undefined) => void;
}): JSX.Element {
  const [w, setW] = createSignal(600);
  const measure = (el: HTMLElement) => {
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(([e]) => setW(Math.max(200, Math.round(e.contentRect.width))));
    ro.observe(el);
    onCleanup(() => ro.disconnect());
  };
  const [drag, setDrag] = createSignal(false);
  const padL = () => (p.mode === "lines" ? 52 : p.mode === "lanes" ? 72 : 8);
  const padR = 12;
  const lanes = () => p.lanes ?? [];
  const plotH = () => (p.mode === "lines" ? LINES_H : p.mode === "strip" ? STRIP_H : ALL_H + 8 + lanes().length * (LANE_H + LANE_GAP));
  const H = () => plotH() + AXIS_H;
  const inner = () => Math.max(w() - padL() - padR, 1);
  const span = () => Math.max(p.to - p.from, 1);
  const x = (t: number) => padL() + ((t - p.from) / span()) * inner();
  const tAt = (px: number) => p.from + ((px - padL()) / inner()) * span();

  // ---- the value axis (lines)
  const values = createMemo(() => [...(p.lines ?? []).flatMap((l) => l.points.map((pt) => pt.v)), ...(p.envelope ?? []).flatMap((b) => [b.min, b.max])]);
  const yTicks = createMemo(() => (values().length ? niceTicks(Math.min(...values()), Math.max(...values()), 4) : []));
  const yLo = () => yTicks()[0] ?? 0;
  const yHi = () => yTicks().at(-1) ?? 1;
  const y = (v: number) => 6 + (1 - (v - yLo()) / Math.max(yHi() - yLo(), 1e-9)) * (plotH() - 12);
  const tickWord = (v: number) => {
    const f = formatValue(v, p.unit);
    return f.unit === "%" ? `${f.text}%` : f.text;
  };
  const path = (pts: readonly { t: number; v: number }[]) => pts.map((pt, i) => `${i ? "L" : "M"}${x(pt.t)},${y(pt.v)}`).join(" ");

  // ---- the time axis
  const maxTicks = () => Math.max(3, Math.floor(inner() / 110));
  const tStep = () => timeStep(p.from, p.to, maxTicks());
  const tTicks = createMemo(() => timeTicks(p.from, p.to, maxTicks()));

  // ---- what the cursor snaps to
  const transitions = createMemo(() => (p.mode === "lines" ? [] : laneTransitions(lanes(), p.mode === "lanes")));
  const samples = createMemo(() => {
    const ls = p.lines ?? [];
    const pick = p.highlight && ls.some((l) => l.id === p.highlight) ? ls.filter((l) => l.id === p.highlight) : ls;
    const ts = new Set<number>();
    for (const l of pick) for (const pt of l.points) ts.add(pt.t);
    if (!ts.size) for (const b of p.envelope ?? []) ts.add(b.t);
    return [...ts].sort((a, b) => a - b);
  });
  const targets = () => (p.mode === "lines" ? samples() : transitions().map((e) => e.t));
  const snap = (t: number) => (p.mode === "lines" ? snapCursor(targets(), t) : snapCursor(targets(), t, (SNAP_PX / inner()) * span()));
  const move = (e: PointerEvent) => {
    const r = (e.currentTarget as SVGElement).getBoundingClientRect();
    if (r.width <= 0) return;
    const px = ((e.clientX - r.left) / r.width) * w();
    if (px < padL() || px > w() - padR) return;
    p.cursor.set(snap(tAt(px)));
  };
  const onKey = (e: KeyboardEvent) => {
    if (e.key === "Escape" && p.cursor.at() !== undefined) {
      // The cursor, not the drawer: Escape clears it first.
      e.stopPropagation();
      return p.cursor.set(undefined);
    }
    const next = stepCursor(targets(), cur(), e.key, p.from, p.to);
    if (next === undefined) return;
    e.preventDefault();
    p.cursor.set(next);
  };
  const cur = () => {
    const t = p.cursor.at();
    return t !== undefined && t >= p.from && t <= p.to ? t : undefined;
  };
  const text = () => {
    const t = cur();
    return t === undefined ? "" : cursorText(t, transitions().find((e) => e.t === t));
  };
  // The cursor label's box on the axis; a tick label under it steps aside.
  const labelBox = () => {
    const t = cur();
    if (t === undefined) return undefined;
    const tw = text().length * 6 + 12;
    const left = Math.min(Math.max(x(t) - tw / 2, 0), w() - tw);
    return { left, width: tw };
  };
  const underLabel = (tx: number) => {
    const b = labelBox();
    return !!b && tx + 24 > b.left && tx - 24 < b.left + b.width;
  };
  const valueAt = (l: PlotLine, t: number) => {
    let v: number | undefined;
    for (const pt of l.points) {
      if (pt.t > t) break;
      v = pt.v;
    }
    return v;
  };

  // ---- colours and the "All" row
  const seen = createMemo(() => lanes().flatMap((l) => l.spans.map((s) => s.value)));
  const order = (v: string) => p.colorOf?.(p.colorKey ?? "", v, seen()) ?? 0;
  const fill = (v: string) => stateFill(order(v));
  const share = createMemo(() => (p.mode === "lanes" ? shareOverTime(lanes().map((l) => l.spans), { from: p.from, to: p.to }, trendBuckets(inner()), order).buckets : []));

  const describe = () =>
    `${p.label} over the range${text() ? `; cursor at ${text()}` : ""}. Arrow keys step ${p.mode === "lines" ? "sample by sample" : "transition by transition"}; Home and End jump to the ends.`;

  return (
    <div ref={measure} class="w-full">
      <svg
        data-testid={`plot-${p.mode}`}
        width={w()}
        height={H()}
        viewBox={`0 0 ${w()} ${H()}`}
        class="block cursor-crosshair touch-none select-none rounded-sm focus:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
        tabindex={0}
        role="img"
        aria-label={describe()}
        aria-keyshortcuts="ArrowLeft ArrowRight Home End Escape"
        ref={(el) => el.addEventListener("keydown", onKey)}
        onPointerDown={(e) => {
          (e.currentTarget as SVGElement).setPointerCapture?.(e.pointerId);
          setDrag(true);
          move(e);
        }}
        onPointerMove={move}
        onPointerUp={() => setDrag(false)}
        onPointerLeave={() => !drag() && p.cursor.set(undefined)}
      >
        {/* ---- lines: the value gridlines and labels, the band, each line */}
        <Show when={p.mode === "lines"}>
          <For each={yTicks()}>
            {(v) => (
              <>
                <line x1={padL()} x2={w() - padR} y1={y(v)} y2={y(v)} class="stroke-base-content/8" />
                <text data-testid="plot-y-tick" x={padL() - 6} y={y(v) + 3} text-anchor="end" font-size="10" class="fill-base-content/55">{tickWord(v)}</text>
              </>
            )}
          </For>
          <Show when={p.envelope?.length}>
            <path data-testid="plot-band" d={`M${p.envelope!.map((b) => `${x(b.t)},${y(b.max)}`).join(" L")} L${[...p.envelope!].reverse().map((b) => `${x(b.t)},${y(b.min)}`).join(" L")} Z`} class="fill-primary/10" />
            <path d={path(p.envelope!.map((b) => ({ t: b.t, v: b.min })))} class="stroke-primary/45" stroke-width="0.75" fill="none" />
            <path d={path(p.envelope!.map((b) => ({ t: b.t, v: b.max })))} class="stroke-primary/45" stroke-width="0.75" fill="none" />
            <path data-testid="plot-median" d={path(p.envelope!.map((b) => ({ t: b.t, v: b.med })))} class="stroke-primary" stroke-width="2" fill="none" stroke-linejoin="round" />
          </Show>
          <For each={p.lines ?? []}>
            {(l) => {
              const many = () => (p.lines?.length ?? 0) > 1;
              return (
                <g data-testid={`plot-line-${l.id}`} data-dim={p.highlight && p.highlight !== l.id ? "true" : "false"} onPointerEnter={() => p.onHighlight?.(l.id)} onPointerLeave={() => p.onHighlight?.(undefined)}>
                  <path
                    d={path(l.points)}
                    fill="none"
                    stroke-linejoin="round"
                    class="stroke-primary transition-opacity"
                    stroke-width={p.highlight === l.id ? 2.25 : many() ? 1.25 : 2}
                    style={{ opacity: p.highlight && p.highlight !== l.id ? 0.18 : many() ? 0.75 : 1 }}
                  />
                  {/* A wide invisible stroke: the line's hover target. */}
                  <path d={path(l.points)} fill="none" stroke="transparent" stroke-width="8" />
                </g>
              );
            }}
          </For>
        </Show>

        {/* ---- strip: one property's stretches, labelled where they fit */}
        <Show when={p.mode === "strip"}>
          <For each={lanes()[0]?.spans ?? []}>
            {(s) => {
              const wd = () => Math.max(x(s.to) - x(s.from) - 1, 0.5);
              return (
                <g data-testid="plot-span" data-value={s.value}>
                  <rect x={x(s.from) + 0.5} y="0" width={wd()} height={plotH()} rx="2" style={{ fill: fill(s.value) }} />
                  <Show when={wd() > s.value.length * 6 + 8}>
                    <text x={x(s.from) + 5} y={plotH() / 2 + 3.5} font-size="10" class="fill-base-content" pointer-events="none">{s.value}</text>
                  </Show>
                </g>
              );
            }}
          </For>
        </Show>

        {/* ---- lanes: "All" (the share in each value), then a lane per instance */}
        <Show when={p.mode === "lanes"}>
          <text x={padL() - 6} y={9} text-anchor="end" font-size="10" class="fill-base-content/70">All</text>
          <g data-testid="plot-all">
            <For each={share()}>
              {(b) => {
                let acc = 0;
                return (
                  <For each={b.counts}>
                    {([v, k]) => {
                      const y0 = (acc / b.total) * ALL_H;
                      acc += k;
                      // Half a pixel over the next bucket: adjacent buckets leave no seam.
                      return <rect x={x(b.t0)} y={y0} width={Math.max(x(b.t1) - x(b.t0), 0.5) + 0.5} height={(k / b.total) * ALL_H} style={{ fill: fill(v) }} />;
                    }}
                  </For>
                );
              }}
            </For>
          </g>
          <For each={lanes()}>
            {(l, i) => {
              const top = () => ALL_H + 8 + i() * (LANE_H + LANE_GAP);
              const on = () => p.highlight === l.id;
              const dim = () => !!p.highlight && !on();
              return (
                <g data-testid={`plot-lane-${l.id}`} data-dim={dim() ? "true" : "false"} style={{ opacity: dim() ? 0.3 : 1 }} onPointerEnter={() => p.onHighlight?.(l.id)} onPointerLeave={() => p.onHighlight?.(undefined)}>
                  <text data-testid="plot-lane-label" x={padL() - 6} y={top() + LANE_H / 2 + 3.5} text-anchor="end" font-size="10" class={["font-data", { "fill-base-content": on(), "fill-base-content/60": !on() }]}>
                    {l.label}
                  </text>
                  <rect x={padL()} y={top()} width={inner()} height={LANE_H} fill="transparent" />
                  <For each={l.spans}>{(s) => <rect x={x(s.from) + 0.5} y={top()} width={Math.max(x(s.to) - x(s.from) - 1, 0.5)} height={LANE_H} rx="1.5" style={{ fill: fill(s.value) }} />}</For>
                </g>
              );
            }}
          </For>
        </Show>

        {/* ---- the time axis */}
        <line x1={padL()} x2={w() - padR} y1={plotH() + 0.5} y2={plotH() + 0.5} class="stroke-base-content/20" />
        <For each={tTicks()}>
          {(t) => (
            <>
              <line x1={x(t)} x2={x(t)} y1={plotH()} y2={plotH() + 4} class="stroke-base-content/30" />
              <text data-testid="plot-x-tick" x={x(t)} y={plotH() + 15} text-anchor="middle" font-size="10" class="fill-base-content/55" style={{ opacity: underLabel(x(t)) ? 0 : 1 }}>
                {timeTickLabel(t, tStep())}
              </text>
            </>
          )}
        </For>

        {/* ---- the cursor, its dots, and its time riding the axis */}
        <Show when={cur()}>
          {(t) => (
            <g data-testid="plot-cursor" pointer-events="none">
              <line x1={x(t())} x2={x(t())} y1="0" y2={plotH()} class="stroke-base-content/60" stroke-width="1" />
              <Show when={p.mode === "lines"}>
                <For each={(p.lines ?? []).filter((l) => !p.highlight || l.id === p.highlight)}>
                  {(l) => <Show when={valueAt(l, t())}>{(v) => <circle cx={x(t())} cy={y(v())} r="3" class="fill-primary stroke-base-100" stroke-width="1.5" />}</Show>}
                </For>
              </Show>
              <Show when={labelBox()}>
                {(b) => (
                  <g>
                    <rect x={b().left} y={plotH() + 2} width={b().width} height={16} rx="3" class="fill-base-content" />
                    <text data-testid="plot-cursor-label" x={b().left + b().width / 2} y={plotH() + 13.5} text-anchor="middle" font-size="10" class="fill-base-100" style={{ "font-variant-numeric": "tabular-nums" }}>
                      {text()}
                    </text>
                  </g>
                )}
              </Show>
            </g>
          )}
        </Show>
      </svg>
      <Show when={p.mode === "lines" && cur() !== undefined && p.lines?.length === 1}>
        <span class="sr-only" aria-live="polite">{valueWords(valueAt(p.lines![0], cur()!), p.unit)}</span>
      </Show>
    </div>
  );
}
