// What every metric widget shares (#1831): the binding, its live rows, the
// catalog's words for its keys, and the faces for loading, no access, a failed
// read and a selector that matched nothing.
import { Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";
import Button from "../Button";
import { createViewBinding, viewRunQuery, type ViewBinding, type ViewHub, type ViewResult } from "../../lib/binding";
import { createClock } from "../../lib/clock";
import { CursorProvider } from "../../lib/cursor";
import { entityLabel } from "../../lib/entities";
import { describeError } from "../../lib/format";
import { foldMetricState, initMetricState, metricView, type MetricState, type MetricViewModel } from "../../lib/metric_series";
import { metricTypesQuery } from "../../lib/metric_types";
import { useRead } from "../../lib/read";
import { valueWords } from "../../lib/value_format";

export type WidgetProps<O> = {
  binding: ViewBinding;
  options: O;
  // The page's live stream; a test passes its own.
  hub?: ViewHub;
};

export type MetricWords = {
  // A key's catalog label, else the key.
  label: (key: string) => string;
  unit: (key: string) => string | undefined;
  // A value with its unit; "-" for none, never 0.
  value: (key: string, v: number | undefined) => string;
};

// When each history arrived here. A history shared by two widgets, or read
// from the cache, keeps the time it first did.
const arrived = new WeakMap<ViewResult, number>();
function arrivedAt(r: ViewResult): number {
  let t = arrived.get(r);
  if (t === undefined) arrived.set(r, (t = Date.now()));
  return t;
}

// How often a window slides when nothing new lands.
const SLIDE_MS = 10_000;

const UNSEEN = "You can't see this. It may not exist, or you may not have access.";

export default function MetricWidget(props: {
  binding: ViewBinding;
  hub?: ViewHub;
  children: (view: () => MetricViewModel, words: MetricWords) => JSX.Element;
}): JSX.Element {
  const metric = () => (props.binding.primitive === "metric" ? props.binding : undefined);
  const { state, error } = createViewBinding<MetricState>({
    binding: metric,
    init: (r) => initMetricState(r, arrivedAt(r)),
    fold: (s, t, now) => foldMetricState(props.binding, s, t, now),
    hub: props.hub,
  });
  const clock = createClock(SLIDE_MS);
  const view = createMemo(() => {
    const s = state();
    return s && metricView(props.binding, s, clock());
  });
  // Without the catalog a widget still draws, with keys for labels and no units.
  const types = useRead(metricTypesQuery);
  const type = (key: string) => types.data?.find((t) => t.name === key);
  const words: MetricWords = {
    label: (key) => entityLabel({ name: key, label: type(key)?.label }),
    unit: (key) => type(key)?.unit,
    value: (key, v) => (v === undefined ? "-" : valueWords(v, type(key)?.unit)),
  };
  const refused = () => {
    const status = (error() as { status?: number } | undefined)?.status;
    return status === 403 || status === 404;
  };
  const alert = (text: string, tone = "alert-warning") => (
    <div role="alert" class={`alert alert-soft text-sm ${tone}`}>
      <span>{text}</span>
    </div>
  );
  return (
    <div class="flex h-full min-h-0 w-full min-w-0 flex-col gap-3 overflow-auto">
      <Show when={metric()} fallback={alert("This widget reads metrics only.")}>
        <Show when={!refused()} fallback={alert(UNSEEN)}>
          <Show
            when={view()}
            fallback={
              <Show when={error()} fallback={<div data-testid="widget-pending" class="skeleton min-h-16 w-full flex-1" />}>
                <div role="alert" class="alert alert-error alert-soft text-sm">
                  <span class="flex-1">{describeError(error())}</span>
                  <Button reads size="xs" onClick={() => void revalidate(viewRunQuery.keyFor(props.binding))}>Retry</Button>
                </div>
              </Show>
            }
          >
            <Show when={state()!.entities.length > 0} fallback={<p class="text-sm text-faint">No {props.binding.kind}s.</p>}>
              <CursorProvider>{props.children(() => view()!, words)}</CursorProvider>
            </Show>
          </Show>
        </Show>
      </Show>
    </div>
  );
}
