// The metric chart widget (#1831): a metric binding over time, one line per
// entity (and instance). Each key has its own plot, so two units never share
// an axis. The legend names every line and reads its value: the latest, or the
// one at the cursor.
import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import TimeseriesChart from "../TimeseriesChart";
import { nearestByTime } from "../../lib/chart";
import { useCursor } from "../../lib/cursor";
import type { MetricSeries, MetricViewModel } from "../../lib/metric_series";
import type { NoOptions } from "../../lib/widget_options";
import MetricWidget, { type MetricWords, type WidgetProps } from "./MetricWidget";
import { seriesLook } from "./series_look";

export default function MetricChart(props: WidgetProps<NoOptions>): JSX.Element {
  return (
    <MetricWidget binding={props.binding} hub={props.hub}>
      {(view, words) => (
        <For each={props.binding.keys ?? []}>
          {(key) => <Plot metric={key} view={view()} words={words} titled={(props.binding.keys?.length ?? 0) > 1} />}
        </For>
      )}
    </MetricWidget>
  );
}

function Plot(props: { metric: string; view: MetricViewModel; words: MetricWords; titled: boolean }): JSX.Element {
  const series = createMemo(() => props.view.series.filter((s) => s.key === props.metric));
  const lines = createMemo(() => series().map((s) => ({ id: s.id, label: s.label, samples: s.samples, buckets: s.buckets, ...seriesLook(s.slot) })));
  return (
    <div data-testid="metric-plot" data-key={props.metric} class="flex min-w-0 flex-1 flex-col gap-1">
      <Show when={props.titled}>
        <div class="text-xs font-medium text-base-content/70">{props.words.label(props.metric)}</div>
      </Show>
      {/* The box takes its height from the widget, the chart from the box. */}
      <div class="relative min-h-[170px] flex-1">
        <div class="absolute inset-0">
          <TimeseriesChart series={lines()} fill resolutionMs={props.view.stepMs} now={props.view.now} windowMs={props.view.windowMs} unit={props.words.unit(props.metric)} />
        </div>
      </div>
      <Legend series={series()} view={props.view} words={props.words} />
    </div>
  );
}

function Legend(props: { series: MetricSeries[]; view: MetricViewModel; words: MetricWords }): JSX.Element {
  const cursor = useCursor();
  const read = (s: MetricSeries) => {
    const at = cursor.at();
    if (at === undefined) return s.last;
    const points = s.buckets
      ? s.buckets.filter((b) => b.count > 0).map((b) => ({ t: Date.parse(b.ts) + (props.view.stepMs ?? 0) / 2, value: b.avg! }))
      : (s.samples ?? []).map((p) => ({ t: Date.parse(p.ts), value: p.value }));
    return nearestByTime(points, at, s.buckets ? props.view.stepMs : Infinity)?.value;
  };
  return (
    <ul class="flex max-h-24 flex-none flex-wrap gap-x-4 gap-y-1 overflow-auto text-xs">
      <KeyedFor each={props.series} by={(s) => s.id}>
        {(s) => (
              <li data-testid="legend-entry" class="flex min-w-0 max-w-full items-center gap-1.5">
                <svg width="18" height="8" class="flex-none" aria-hidden="true">
                  <line x1="0" x2="18" y1="4" y2="4" stroke={seriesLook(s().slot).color} stroke-dasharray={seriesLook(s().slot).dash} stroke-width="3" />
                </svg>
                <span class="min-w-0 text-base-content/70 [overflow-wrap:anywhere]">{s().label}</span>
                <span class="tnum flex-none font-data">{props.words.value(s().key, read(s()))}</span>
              </li>
        )}
      </KeyedFor>
    </ul>
  );
}
