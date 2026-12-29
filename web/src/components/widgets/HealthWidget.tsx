// The health timeline widget (#1832): each system's or component's recorded
// health over the binding's range, as its stretches, and a system's Uptime from
// the same 30-day read its page leads with (#2751). Health is not a view
// primitive, so the binding gives only who and when. A selector that names
// nobody is the whole fleet, which has no health of its own (#4173): its
// systems are counted by health, for a reader who may see every one.
import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";

import HealthBadge from "../HealthBadge";
import HealthHistory from "../HealthHistory";
import KeyedFor from "../KeyedFor";
import type { ViewBinding, ViewHub } from "../../lib/binding";
import { canFleet, useMe } from "../../lib/auth";
import { createMinuteClock } from "../../lib/clock";
import { describeError } from "../../lib/format";
import { systemHealthLive, systemHealthsQuery } from "../../lib/health";
import { healthCounts } from "../../lib/health_counts";
import { liveRead } from "../../lib/live";
import { useRead } from "../../lib/read";
import { healthOver, type TimelineKind } from "../../lib/timeline_reads";
import type { NoOptions } from "../../lib/widget_options";
import { uptimeOver } from "../../lib/uptime";
import { entityNames, serverNow, viewClock, type ViewClock } from "../../lib/view_window";
import ViewWidget, { type WidgetProps } from "./ViewWidget";

// The rows drawn: each reads its own health.
const ROWS = 20;

const rangedHealth = liveRead("widget-health", healthOver, (kind: TimelineKind, id: string) => [`${kind === "systems" ? "system" : "component"}:${id}`]);

type Entity = { id: string; name: string };
type State = ViewClock & { entities: Entity[] };

export default function HealthWidget(props: WidgetProps<NoOptions>): JSX.Element {
  const fleet = () => props.binding.kind === "system" && !props.binding.refs?.length && !props.binding.filter;
  return (
    <Show when={!fleet()} fallback={<Fleet />}>
      <Entities binding={props.binding} hub={props.hub} />
    </Show>
  );
}

function Entities(props: { binding: ViewBinding; hub?: ViewHub }): JSX.Element {
  // Who the selector names, by the one scoped read every widget makes.
  const who = createMemo<ViewBinding>(() => {
    const { kind, refs, filter, from, to, window_seconds } = props.binding;
    const selector = Object.fromEntries(Object.entries({ refs, filter, from, to, window_seconds }).filter(([, v]) => v !== undefined));
    return { primitive: "event", kind, ...selector, limit: 1 };
  });
  return (
    <ViewWidget<State, State>
      primitive="event"
      binding={who()}
      hub={props.hub}
      init={(r, at) => ({ ...viewClock(r, at), entities: r.entities ?? [] })}
      fold={(s) => s}
      view={(s) => s}
    >
      {(view) => {
        const names = createMemo(() => entityNames(view().entities));
        return (
          <div class="flex min-w-0 flex-col gap-4">
            <KeyedFor each={view().entities.slice(0, ROWS)} by={(e) => e.id}>
              {(e) => <Row binding={props.binding} read={view()} id={e().id} name={names().get(e().id)!} />}
            </KeyedFor>
            <Show when={view().entities.length > ROWS}>
              <p class="text-[11px] text-faint">
                {ROWS} of {view().entities.length}
              </p>
            </Show>
          </div>
        );
      }}
    </ViewWidget>
  );
}

function Row(props: { binding: ViewBinding; read: ViewClock; id: string; name: string }): JSX.Element {
  const kind = (): TimelineKind => (props.binding.kind === "system" ? "systems" : "components");
  // A running range ends at the next whole minute, so what just happened is in it.
  const clock = createMinuteClock();
  const range = createMemo(
    () => {
      const b = props.binding;
      // The server's clock, so a browser set wrong does not move the range.
      const now = (Math.floor(serverNow(props.read, clock()) / 60_000) + 1) * 60_000;
      const to = b.to ? Date.parse(b.to) : now;
      return { from: b.window_seconds ? to - b.window_seconds * 1000 : Date.parse(b.from ?? "") || to - 30 * 86400_000, to };
    },
    { equals: (a, b) => a.from === b.from && a.to === b.to },
  );
  const over = useRead(rangedHealth, () => [kind(), props.id, range().from, range().to] as const, { keepPrevious: true });
  const now = () => Math.min(range().to, serverNow(props.read, clock()));
  return (
    <section data-testid="health-row" class="flex min-w-0 flex-col gap-1.5">
      <div class="flex flex-wrap items-baseline gap-x-3">
        <span class="min-w-0 text-sm font-medium [overflow-wrap:anywhere]">{props.name}</span>
        <Show when={kind() === "systems"}>
          <Uptime id={props.id} />
        </Show>
      </div>
      <Show when={over.data} fallback={<Pending error={over.error} />}>
        {(h) => (
          <HealthHistory
            share={false}
            transitions={h().transitions}
            health={h().health}
            carriedIn={h().carriedIn}
            from={range().from}
            now={props.binding.to ? range().to : Math.max(now(), range().from)}
            endLabel={props.binding.to ? undefined : "now"}
            window="the recorded transitions over this widget's range"
          />
        )}
      </Show>
    </section>
  );
}

function Pending(props: { error: unknown }): JSX.Element {
  return (
    <Show when={props.error} fallback={<div data-testid="widget-pending" class="skeleton h-6 w-full" />}>
      <p role="alert" class="text-xs text-error">{describeError(props.error)}</p>
    </Show>
  );
}

// The Uptime figure keeps its own fixed 30 days, whatever the range.
function Uptime(props: { id: string }): JSX.Element {
  const health = useRead(systemHealthLive, () => [props.id] as const);
  const kpi = createMemo(() => {
    const d = health.data;
    if (!d) return undefined;
    return uptimeOver({ transitions: d.transitions ?? [], health: d.health, carriedIn: d.carried_in, firstRecordedAt: d.first_recorded_at, now: Date.now() });
  });
  return (
    <Show when={kpi()?.pct}>
      <span data-testid="health-uptime" class="text-xs text-muted">
        Uptime <span class="font-data text-base-content">{kpi()!.pct}%</span> {kpi()!.label}
      </span>
    </Show>
  );
}

function Fleet(): JSX.Element {
  const me = useMe();
  // Counts are of every system, so only one who may read them all gets them (#4100).
  const all = () => canFleet(me.data, "system", "read");
  const healths = useRead(systemHealthsQuery, () => all() && ([] as const));
  const counts = createMemo(() => (healths.data ? healthCounts([...healths.data.values()]) : undefined));
  return (
    <Show
      when={!me.data || all()}
      fallback={
        <div role="alert" class="alert alert-soft alert-warning text-sm">
          <span>You can't see every system, so there are no counts.</span>
        </div>
      }
    >
      <Show when={counts()} fallback={<Pending error={healths.error} />}>
        <div data-testid="health-counts" class="flex flex-wrap items-center gap-x-5 gap-y-2">
          <span class="text-sm font-medium">{healths.data!.size === 1 ? "1 system" : `${healths.data!.size} systems`}</span>
          <For each={counts()}>
            {(c) => (
              <span class="flex items-center gap-1.5 text-sm">
                <span class="font-data text-lg tabular-nums">{c.count}</span>
                <HealthBadge health={c.health} size="sm" />
              </span>
            )}
          </For>
        </div>
      </Show>
    </Show>
  );
}
