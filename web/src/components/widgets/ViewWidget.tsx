// What every view widget shares (#1831, #1832): the binding, its live state,
// and the faces for a wrong primitive, loading, no access, a failed read and a
// selector that matched nothing.
import { Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";
import Button from "../Button";
import { createViewBinding, viewRunQuery, type ViewBinding, type ViewHub, type ViewResult, type ViewTail } from "../../lib/binding";
import { createClock } from "../../lib/clock";
import { CursorProvider } from "../../lib/cursor";

export type WidgetProps<O> = {
  binding: ViewBinding;
  options: O;
  // The page's live stream; a test passes its own.
  hub?: ViewHub;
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

const PLURAL = { metric: "metrics", property: "properties", event: "events", log: "log lines" } as const;

export default function ViewWidget<S extends { entities: unknown[] }, V>(props: {
  primitive: ViewBinding["primitive"];
  binding: ViewBinding;
  hub?: ViewHub;
  init: (r: ViewResult, receivedAt: number) => S;
  fold: (state: S, rows: ViewTail, clock: number) => S;
  view: (state: S, clock: number) => V;
  // Drawn over the widget, and kept while a changed binding reads again.
  head?: (state: () => S | undefined) => JSX.Element;
  children: (view: () => V) => JSX.Element;
  // One of several in a stack: it takes its own height and does not scroll.
  stacked?: boolean;
}): JSX.Element {
  const binding = () => (props.binding.primitive === props.primitive ? props.binding : undefined);
  const { state, error } = createViewBinding<S>({
    binding,
    init: (r) => props.init(r, arrivedAt(r)),
    fold: (s, t, now) => props.fold(s, t, now),
    hub: props.hub,
  });
  const clock = createClock(SLIDE_MS);
  const view = createMemo(() => {
    const s = state();
    return s === undefined ? undefined : props.view(s, clock());
  });
  const refused = () => {
    const status = (error() as { status?: number } | undefined)?.status;
    return status === 403 || status === 404;
  };
  const alert = (text: string) => (
    <div role="alert" class="alert alert-soft alert-warning text-sm">
      <span>{text}</span>
    </div>
  );
  return (
    <div class={["@container flex w-full min-w-0 flex-col", props.stacked ? "gap-1" : "h-full min-h-0 gap-3 overflow-auto"]}>
      <Show when={binding()} fallback={alert(`This widget reads ${PLURAL[props.primitive]} only.`)}>
        <Show when={!refused()} fallback={alert(UNSEEN)}>
          {props.head?.(state)}
          <Show
            when={view()}
            fallback={
              <Show when={error()} fallback={<div data-testid="widget-pending" class="skeleton min-h-16 w-full flex-1" />}>
                <LoadError error={error()} onRetry={() => void revalidate(viewRunQuery.keyFor(props.binding))} />
              </Show>
            }
          >
            <Show when={state()!.entities.length > 0} fallback={<p class="text-sm text-faint">No {props.binding.kind}s.</p>}>
              <CursorProvider>{props.children(() => view()!)}</CursorProvider>
            </Show>
          </Show>
        </Show>
      </Show>
    </div>
  );
}

// A failed read in an operator's words. A widget set up wrong reads the same
// however often it is tried, so only the other failures offer Retry.
export function LoadError(props: { error: unknown; onRetry?: () => void }): JSX.Element {
  const wrong = () => [400, 422].includes((props.error as { status?: number } | undefined)?.status ?? 0);
  return (
    <div role="alert" class="alert alert-error alert-soft text-sm">
      <span class="flex-1">{wrong() ? "This widget's settings are not valid." : "Couldn't load this."}</span>
      <Show when={!wrong() && props.onRetry}>
        <Button reads size="xs" onClick={() => props.onRetry!()}>Retry</Button>
      </Show>
    </div>
  );
}
