import { For, Show, createMemo, createSignal } from "solid-js";
import { bucketLayout, chartLayout, nearestByTime, tickLabels, timeAtX, valueExtent, xAtTime, type ChartBucket, type ChartLayout, type ChartPoint, type ChartSample } from "../lib/chart";
import { useCursor } from "../lib/cursor";
import { fmtClock, fmtTime } from "../lib/format";
import { ratioTickLabels, valueWords } from "../lib/value_format";
import { createSizeWatch } from "../lib/size_watch";
import KeyedFor from "./KeyedFor";

// One line of a chart that draws several (#1831).
export type ChartSeries = { id: string; label: string; color: string; dash?: string; samples?: ChartSample[]; buckets?: ChartBucket[] };

// The timeseries chart (#794), drawn from chartLayout's pure geometry. One
// series needs no legend (the row or title names it); several (`series`,
// #1831) share one value axis, and the caller's legend names them and reads
// their values, so the plot prints none that could collide. A 2px
// line over a faint area fill, recessive grid, and the newest sample's value
// floating centered above its dot, intersecting the line (#795 review).
// `spark` renders the dense table form: the same geometry, no chrome.
//
// Three ways to give it a series (#1269): raw `samples` drawn as a line, or as
// steps in `mode="step"` (a property holds its value until it changes); or the
// bucketed read's `buckets`, drawn as the min/max band under the avg line so a
// one-sample spike survives any zoom.
//
// The crosshair rides the shared cursor (#2424, lib/cursor): under a
// CursorProvider every chart reads one instant, so hovering one draws the
// line and its own nearest value at that instant on all of them. The
// keyboard drives it too: focus lands on the newest point, the arrows step
// this chart's points, Home and End jump, Escape clears.
export default function TimeseriesChart(props: {
  samples?: ChartSample[];
  buckets?: ChartBucket[];
  // Several series on one plot, each its own colour and dash.
  series?: ChartSeries[];
  // `fill` draws at the size of the box it is in, both ways; the box must get
  // its height from somewhere other than the chart.
  fill?: boolean;
  resolutionMs?: number;
  mode?: "line" | "step";
  // The value in force when the window opens (#1488), step mode only: drawn
  // from the left edge to the first change.
  carriedIn?: number;
  now: number;
  windowMs: number;
  unit?: string;
  spark?: boolean;
  // `sync` (#3094): a fluid spark in a list of trends on one shared cursor
  // (the Telemetry list). It spans its cell edge to edge in a 16px row, so
  // one instant sits at one x in every row, and draws a dot where the cursor
  // crosses its line; the row around it sets the cursor and draws the
  // hairline, so it carries no pointer handling of its own.
  sync?: boolean;
  // How far from the cursor a point still stands for it (a sparse series in
  // fine buckets reaches its own cadence, lib/trends' reachOf); by default a
  // bucket.
  reachMs?: number;
  // `fluid` draws at the width it is given instead of scaling a 640-wide
  // frame (#2424): in a narrow card a scaled frame shrinks its text below
  // reading size, so a fluid chart measures itself and lays out at 1:1.
  fluid?: boolean;
}) {
  const [measured, setMeasured] = createSignal<number | undefined>(undefined);
  const [tall, setTall] = createSignal<number | undefined>(undefined);
  const fluid = () => !!(props.fluid || props.fill);
  const W = () => (fluid() && measured()) || (props.spark ? 160 : 640);
  const watch = createSizeWatch<SVGSVGElement>((e) => {
    setMeasured(Math.round(e.contentRect.width) || undefined);
    setTall(Math.round(e.contentRect.height) || undefined);
  });
  const observe = (el: SVGSVGElement) => {
    if (fluid()) watch(el);
  };
  const H = () => (props.sync ? 16 : props.spark ? 36 : (props.fill && tall()) || 170);
  const frame = createMemo(() => ({
    width: W(),
    height: H(),
    padLeft: props.sync ? 0 : props.spark ? 3 : 44,
    padRight: props.sync ? 0 : props.spark ? 6 : 16,
    padY: props.sync ? 2 : props.spark ? 5 : 20,
    now: props.now,
    windowMs: props.windowMs,
  }));
  type Line = { key: string; series?: ChartSeries; layout: ChartLayout };
  const lines = createMemo((): Line[] => {
    const many = props.series;
    const extent = many && valueExtent(many);
    const one = (samples?: ChartSample[], buckets?: ChartBucket[]) =>
      buckets
        ? bucketLayout(buckets, { ...frame(), extent, resolutionMs: props.resolutionMs ?? 3600_000 })
        : chartLayout(samples ?? [], { ...frame(), extent, mode: props.mode, carriedIn: props.carriedIn });
    if (!many) return [{ key: "", layout: one(props.samples, props.buckets) }];
    return many.map((s) => ({ key: s.id, series: s, layout: one(s.samples, s.buckets) }));
  });
  const drawn = createMemo(() => lines().filter((l) => l.layout.linePath !== ""));
  // The axes are the same on every line, so the first one drawn gives them.
  const layout = () => (drawn()[0] ?? lines()[0])?.layout ?? chartLayout([], frame());
  const several = () => lines().length > 1;
  const points = createMemo(() => drawn().flatMap((l) => l.layout.points).sort((a, b) => a.t - b.t));
  const endNearEdge = () => layout().endLabel.x > W() - 60;
  const last = () => (!props.series && layout().linePath ? layout().endDot : undefined);
  const tip = (p: ChartPoint) =>
    p.min !== undefined && p.max !== undefined
      ? `${fmtV(p.value)} avg, ${fmtV(p.min)} to ${fmtV(p.max)} (${p.count} sample${p.count === 1 ? "" : "s"}) · ${fmtTime(p.ts)}`
      : `${fmtV(p.value)} · ${fmtTime(p.ts)}`;
  const isRatio = () => props.unit?.trim() === "ratio";
  const fmtV = (v: number) => {
    if (isRatio()) return valueWords(v, "ratio");
    const n = Math.abs(v) >= 100 ? v.toFixed(0) : v.toFixed(1);
    const u = props.unit?.trim();
    return u ? `${n} ${u}` : n;
  };
  const tickText = createMemo(() => (isRatio() ? ratioTickLabels(layout().yTicks) : tickLabels(layout().yTicks)));
  // The crosshair: at the shared cursor's instant, the sample nearest it, an
  // exact time and value where a sample exists, never an interpolation (#795
  // review). A bucketed series has no point further than a bucket from the
  // cursor, so its gap reads as a gap; a raw one snaps as it always has.
  const cursor = useCursor();
  const hover = createMemo(() => {
    const t = cursor.at();
    if (t === undefined || (props.spark && !props.sync)) return null;
    const found = drawn().map((l) => {
      const reach = props.reachMs ?? ((l.series ? l.series.buckets : props.buckets) ? (props.resolutionMs ?? 3600_000) : Infinity);
      return { line: l, point: nearestByTime(l.layout.points, t, reach) };
    });
    return { x: xAtTime(t, frame()), point: several() ? null : (found[0]?.point ?? null), found };
  });
  const label = () => {
    const base = "The series over the window, newest at the right";
    const h = hover();
    const at = (h?.found ?? []).flatMap((f) => (f.point ? [`${f.line.series ? `${f.line.series.label}: ` : ""}${tip(f.point)}`] : []));
    return at.length ? `${base}. At the cursor: ${at.join("; ")}` : base;
  };
  // The handler reads the svg off the event it is attached to (the retired band canvas
  // pattern): no ref, no initialization-order question for a reader or an
  // analyzer to puzzle over.
  const onMove = (e: MouseEvent & { currentTarget: SVGSVGElement }) => {
    if (props.spark) return;
    const r = e.currentTarget.getBoundingClientRect();
    if (r.width <= 0) return;
    cursor.set(timeAtX(((e.clientX - r.left) / r.width) * W(), frame()));
  };
  const onKey = (e: KeyboardEvent) => {
    // By instant: series often share one, and a step must leave it.
    const pts = points().filter((p, i, all) => i === 0 || p.t !== all[i - 1].t);
    if (pts.length === 0) return;
    const at = cursor.at();
    const here = at === undefined ? pts.length - 1 : pts.indexOf(nearestByTime(pts, at)!);
    const step: Record<string, number | undefined> = {
      ArrowLeft: Math.max(here - 1, 0),
      ArrowRight: Math.min(here + 1, pts.length - 1),
      Home: 0,
      End: pts.length - 1,
    };
    if (e.key === "Escape") {
      cursor.set(undefined);
      return;
    }
    const next = step[e.key];
    if (next === undefined) return;
    e.preventDefault();
    cursor.set(pts[next].t);
  };
  const onFocus = () => {
    const pts = points();
    if (cursor.at() === undefined && pts.length > 0) cursor.set(pts[pts.length - 1].t);
  };
  return (
    <Show
      when={drawn().length > 0}
      fallback={
        <Show when={!props.spark} fallback={<span class="text-[10px] text-faint">no samples</span>}>
          <p class="text-sm text-faint">No samples in the window.</p>
        </Show>
      }
    >
      <svg
        data-testid={props.spark ? "sparkline" : "timeseries-chart"}
        viewBox={`0 0 ${W()} ${H()}`}
        ref={observe}
        class={props.sync ? "block h-4 w-full" : props.spark ? (fluid() ? "block h-9 w-full" : "h-9 w-40") : `${props.fill ? "block h-full " : ""}w-full ${fluid() ? "" : "max-w-3xl "}rounded-field focus:outline-none focus-visible:ring-2 focus-visible:ring-primary/50`}
        role="img"
        aria-label={label()}
        tabindex={props.spark ? undefined : 0}
        onMouseMove={onMove}
        onMouseLeave={() => cursor.set(undefined)}
        onFocus={onFocus}
        // Focus moving to another chart (a click on it) keeps the instant the
        // pointer set there; leaving the charts clears it.
        onBlur={(e) => {
          const next = e.relatedTarget as Element | null;
          if (!next?.closest?.("[data-testid=timeseries-chart]")) cursor.set(undefined);
        }}
        aria-keyshortcuts={props.spark ? undefined : "ArrowLeft ArrowRight Home End Escape"}
        onKeyDown={onKey}
      >
        <Show when={!props.spark}>
          <For each={layout().yTicks}>
            {(t, i) => {
              const y = () => 20 + (1 - (t - layout().yMin) / (layout().yMax - layout().yMin)) * (H() - 40);
              return (
                <>
                  <line x1="44" x2={W() - 16} y1={y()} y2={y()} class="stroke-base-content/10" stroke-width="1" />
                  <text x="38" y={y() + 3} text-anchor="end" class="fill-base-content/40" font-size="9">{tickText()[i()]}</text>
                </>
              );
            }}
          </For>
        </Show>
        <Show when={!props.spark}>
          <line x1="44" x2={W() - 16} y1={H() - 20} y2={H() - 20} class="stroke-base-content/15" stroke-width="1" />
          {/* By position: the four ticks are fresh objects each time the window slides. */}
          <For each={layout().xTicks} keyed={false}>
            {(t, i) => (
              <text
                x={t().x}
                y={H() - 7}
                text-anchor={i === 0 ? "start" : i === 3 ? "end" : "middle"}
                class="fill-base-content/40"
                font-size="9"
                style={{ "font-variant-numeric": "tabular-nums" }}
              >
                {fmtClock(t().ts)}
              </text>
            )}
          </For>
        </Show>
        {/* Keyed by id, so a live row redraws a line rather than replacing it. */}
        <KeyedFor each={lines()} by={(l) => l.key}>
          {(line) => {
            const color = () => line().series?.color;
            return (
              <Show when={line().layout.linePath !== ""}>
                <Show when={line().layout.bandPath && !props.sync}>
                  <path
                    data-testid="chart-band"
                    d={line().layout.bandPath}
                    class={color() ? undefined : "fill-primary/25"}
                    style={color() ? { fill: color(), "fill-opacity": "0.18" } : undefined}
                  />
                </Show>
                <Show when={line().layout.areaPath && !props.series}>
                  <path d={line().layout.areaPath} class="fill-primary/10" />
                </Show>
                <path
                  data-testid="chart-line"
                  d={line().layout.linePath}
                  class={color() ? undefined : "stroke-primary"}
                  style={color() ? { stroke: color() } : undefined}
                  stroke-dasharray={line().series?.dash}
                  stroke-width={props.spark ? "1.5" : "2"}
                  fill="none"
                  stroke-linejoin="round"
                />
                <Show when={color()}>
                  <circle data-testid="chart-end-dot" cx={line().layout.endDot.x} cy={line().layout.endDot.y} r={3} style={{ fill: color() }} />
                </Show>
                <Show when={!props.spark && !several()}>
                  <For each={line().layout.points}>
                    {(p) => (
                      <circle cx={p.x} cy={p.y} r="5" class="fill-transparent hover:fill-primary/40">
                        <title>{tip(p)}</title>
                      </circle>
                    )}
                  </For>
                </Show>
              </Show>
            );
          }}
        </KeyedFor>
        <Show when={props.sync && hover()?.point}>
          {(p) => <circle data-testid="spark-cursor-dot" cx={p().x} cy={p().y} r="2.5" class="fill-primary stroke-base-100" stroke-width="1" pointer-events="none" />}
        </Show>
        <Show when={!props.spark && hover()}>
          {(h) => (
            <g data-testid="chart-crosshair">
              <line data-testid="cursor-line" x1={h().x} x2={h().x} y1="12" y2={H() - 20} class="stroke-base-content/35" stroke-width="1" stroke-dasharray="3 2" />
              <Show when={several()}>
                <For each={h().found.filter((f) => f.point)}>
                  {(f) => <circle data-testid="cursor-dot" cx={f.point!.x} cy={f.point!.y} r="4" class="stroke-base-100" style={{ fill: f.line.series?.color }} stroke-width="1.5" />}
                </For>
              </Show>
              <Show when={h().point}>
                {(p) => (
                  <>
                    <circle cx={p().x} cy={p().y} r="4" class="fill-primary stroke-base-100" stroke-width="1.5" />
                    <text
                      data-testid="cursor-value"
                      // Beside the line, on the side with room: a readout
                      // centered on a line near an edge runs off the frame.
                      x={h().x < W() / 2 ? h().x + 6 : h().x - 6}
                      y="10"
                      text-anchor={h().x < W() / 2 ? "start" : "end"}
                      class="fill-base-content"
                      font-size="10"
                      style={{ "font-variant-numeric": "tabular-nums" }}
                    >
                      {tip(p())}
                    </text>
                  </>
                )}
              </Show>
            </g>
          )}
        </Show>
        <Show when={last()}>
          {(p) => (
            <>
              <circle data-testid="chart-end-dot" cx={p().x} cy={p().y} r={props.spark ? "2.5" : "3.5"} class="fill-primary stroke-base-100" stroke-width={props.spark ? "1" : "2"} />
              <Show when={!props.spark}>
                <text
                  // Near the right edge the label ends at the frame rather
                  // than centering past it, so a unit is never cut off.
                  x={endNearEdge() ? W() - 2 : layout().endLabel.x}
                  y={layout().endLabel.y}
                  class="fill-base-content"
                  font-size="11"
                  text-anchor={endNearEdge() ? "end" : "middle"}
                  style={{ "font-variant-numeric": "tabular-nums" }}
                >
                  {fmtV(layout().endValue ?? 0)}
                </text>
              </Show>
            </>
          )}
        </Show>
      </svg>
    </Show>
  );
}
