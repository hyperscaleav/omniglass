import { For, Show, createMemo } from "solid-js";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import KeyedFor from "./KeyedFor";
import Time from "./Time";
import TimeseriesChart from "./TimeseriesChart";
import AlarmOnThis from "./AlarmOnThis";
import { confirmAction } from "../lib/confirm";
import { entityLabel } from "../lib/entities";
import { instanceName } from "../lib/component_leaf";
import { expiryWords, instanceValueText, missingWords, staleTables, whenWords, type ComponentInstance, type ComponentKeyInstances, type SparkLine } from "../lib/component_instances";

// The teaching line (pedagogy doctrine): what an instance is, and why a row
// goes missing and then ends.
export const INSTANCE_HINT =
  "An instance is one value of this key on the component: one row of the table its endpoint reads, such as an outlet or a port. A row a complete read no longer sees goes missing (dimmed here) and keeps its last value; it ends after its table's expiry unless a read sees it again, or when an operator ends it. An ended row leaves this table, its history kept.";

// InstanceTable draws one key of a component as its instances (#2889,
// ADR-2877): each live row with its value, when it was last observed and its
// recent series as a sparkline, then each missing row dimmed with the sentence
// that says since when and when it ends. An operator who may update the
// component ends a missing row from here, through a confirm; anyone else sees
// no action. Plain props: the page owns the reads (the instance read and the
// series), so this is testable with data alone.
export default function InstanceTable(props: {
  entry: ComponentKeyInstances;
  componentId: string;
  // Each instance's sparkline over the window, by instance (sparkLines).
  series?: Map<string, SparkLine>;
  seriesHours: number;
  seriesNow: number;
  now: number;
  canEnd: boolean;
  onEnd: (instance: string) => Promise<unknown>;
}) {
  const label = () => entityLabel({ name: props.entry.key, label: props.entry.label });
  const rows = () => props.entry.instances ?? [];
  const live = () => rows().filter((i) => i.presence === "live").length;
  const missing = () => rows().length - live();
  const stale = createMemo(() => staleTables(props.entry));
  const windowWords = () => (props.seriesHours === 1 ? "Last hour" : `Last ${props.seriesHours} hours`);
  const isMissing = (i: ComponentInstance) => i.presence === "missing";

  async function end(i: ComponentInstance) {
    const until = i.ends_at ? ` instead of at its table's expiry (${whenWords(i.ends_at, props.now)})` : "";
    await confirmAction({
      // :end ends the row on the component, so every key its read emits
      // (a port's link state, speed and power) loses it, not this one alone.
      title: `End instance ${instanceName(i.instance)}?`,
      body: `Its row ends now${until}: it leaves this table and every other one read from the same row, and any alarm held on it clears. Its history stays. If a later read sees the row again, it comes back as live.`,
      confirmLabel: "End instance",
      tone: "danger",
      run: () => props.onEnd(i.instance),
    });
  }

  return (
    <section data-testid={`instances-${props.entry.key}`} class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
      <Eyebrow
        label={label()}
        hint={INSTANCE_HINT}
        right={
          <span class="flex items-baseline gap-2 text-xs text-base-content/55">
            <span data-testid="instances-count">
              {live()} live
              <Show when={missing() > 0}> · {missing()} missing</Show>
            </span>
            <AlarmOnThis reads={props.entry.key} componentId={props.componentId} label={label()} />
          </span>
        }
      />
      <For each={stale()}>
        {(t) => (
          <p role="status" data-testid="instances-stale" class="mt-1.5 text-xs text-warning">
            The reads of {t.poll} on {t.endpoint} are failing since {whenWords(t.stale_since!, props.now)}: these rows are as the read at {whenWords(t.read_at, props.now)} left them.
          </p>
        )}
      </For>
      <div class="mt-2 overflow-x-auto">
        <table class="table table-sm table-fixed" aria-label={`${label()} by instance`}>
          <thead>
            <tr>
              <th class="w-28">Instance</th>
              <th class="w-28">Value</th>
              <th class="w-36">Last observed</th>
              <th class="w-44">{windowWords()}</th>
              <th class="w-24"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <KeyedFor each={rows()} by={(i) => i.instance}>
              {(i) => (
                <>
                  <tr data-testid={`instance-row-${i().instance}`} data-presence={i().presence} classList={{ "[&>td]:border-b-0": isMissing(i()) }}>
                    <td class="font-data text-xs" classList={{ "text-base-content/45": isMissing(i()) }}>{instanceName(i().instance)}</td>
                    <td class="font-data text-xs" classList={{ "text-base-content/45": isMissing(i()) }}>
                      {instanceValueText(i().value)}
                      <Show when={props.entry.unit}>{" "}<span class="text-base-content/50">{props.entry.unit}</span></Show>
                    </td>
                    <td class="text-xs" classList={{ "text-base-content/45": isMissing(i()), "text-base-content/70": !isMissing(i()) }}>
                      {/* A table's row: when a complete read last saw it. Any
                          other value has no read to have seen it: a property
                          is stored when it changes, so its time is that, and
                          a metric lands every sample, so its time is the last. */}
                      <Show when={i().last_observed_at} fallback={<span>{props.entry.lane === "property" ? "changed" : "sampled"} <Time iso={i().ts} now={props.now} /></span>}>
                        {(at) => <Time iso={at()} now={props.now} />}
                      </Show>
                    </td>
                    <td classList={{ "opacity-45": isMissing(i()) }}>
                      <TimeseriesChart
                        spark
                        mode={props.entry.lane === "property" ? "step" : "line"}
                        samples={props.series?.get(i().instance)?.samples ?? []}
                        carriedIn={props.series?.get(i().instance)?.carriedIn}
                        now={props.seriesNow}
                        windowMs={props.seriesHours * 3600_000}
                      />
                    </td>
                    <td class="text-right">
                      <Show when={props.canEnd && isMissing(i())}>
                        <Button size="xs" intent="quiet" onClick={() => void end(i())} label={`End instance ${instanceName(i().instance)}`}>End</Button>
                      </Show>
                    </td>
                  </tr>
                  <Show when={isMissing(i())}>
                    <tr data-testid={`instance-missing-${i().instance}`}>
                      <td colSpan={5} class="pt-0 text-[11px] text-base-content/55">{missingWords(i(), props.now)}</td>
                    </tr>
                  </Show>
                </>
              )}
            </KeyedFor>
          </tbody>
        </table>
      </div>
      <Show when={(props.entry.tables ?? []).length > 0}>
        <p class="mt-1 text-[11px] text-base-content/45">
          Read as a table by <For each={props.entry.tables ?? []}>{(t, n) => <><Show when={n() > 0}>, </Show><span class="font-data">{t.endpoint}/{t.poll}</span> (ends a missing row {expiryWords(t.expiry_seconds)} after last observed)</>}</For>.
        </p>
      </Show>
    </section>
  );
}
