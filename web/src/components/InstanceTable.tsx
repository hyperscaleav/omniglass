import { For, Show, createMemo, type JSX } from "solid-js";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import KeyedFor from "./KeyedFor";
import Time from "./Time";
import TimeseriesChart from "./TimeseriesChart";
import AlarmOnThis from "./AlarmOnThis";
import ValueOrigin from "./ValueOrigin";
import { ChevronRight } from "./icons";
import { confirmAction } from "../lib/confirm";
import { entityLabel } from "../lib/entities";
import { instanceName } from "../lib/component_leaf";
import { displayUnit, unitGap } from "../lib/value_format";
import { createToggles } from "../lib/toggles";
import { expiryWords, instanceValueText, missingWords, staleTables, whenWords, type ComponentKeyInstances, type SparkLine } from "../lib/component_instances";
import { countWords, tableLabel, nounWords, removeWords, type InstanceGroup, type InstanceRow } from "../lib/instance_groups";

// The teaching line (pedagogy doctrine): what a row of the table is, and why
// one goes missing and then leaves.
export function instanceHint(noun: string): string {
  const w = nounWords(noun);
  return `Each row is one ${w.one}: one row of the table its endpoint reads, each column one value the read takes of it. A ${w.one} a complete read no longer sees goes missing (dimmed here) and keeps its last values; it leaves the list after its table's expiry unless a read sees it again, or when an operator removes it. Its history stays either way, and it returns if a read reports it again.`;
}

// InstanceTable draws one table read of a component (#2889, ADR-2877; the
// architect's rulings of 2026-11-29 on #2910): a row per instance, named by
// the read's row noun ("Outlet", "Port", else "Instance"), and a column per
// key the read emits, each cell the key's latest value. One key reads as a
// value and a sparkline per row; several open a row in place (the vitals'
// spread pattern) to each key's sparkline, so a key's history per row stays
// one click away. Missing rows are dimmed under the sentence that says since
// when and when they leave; an operator who may update the component removes
// one through a confirm. Plain props: the page owns the reads.
export default function InstanceTable(props: {
  group: InstanceGroup;
  componentId: string;
  // Who reports the rows, as the remove's confirm says it ("the PDU").
  reporter: string;
  // A key's sparklines over its window, by instance.
  series: (key: string) => Map<string, SparkLine> | undefined;
  seriesHours: (lane: string) => number;
  seriesNow: number;
  now: number;
  canRemove: boolean;
  onRemove: (instance: string) => Promise<unknown>;
}) {
  const keys = () => props.group.keys;
  const single = () => keys().length === 1;
  const words = createMemo(() => nounWords(props.group.noun));
  const labelOf = (k: ComponentKeyInstances) => entityLabel({ name: k.key, label: k.label });
  const label = () => tableLabel(props.group);
  const rows = () => props.group.rows;
  const live = () => rows().filter((r) => r.presence === "live").length;
  const missing = () => rows().length - live();
  const isMissing = (r: InstanceRow) => r.presence === "missing";
  const columns = () => (single() ? 6 : keys().length + 4);
  const windowWords = (lane: string) => (props.seriesHours(lane) === 1 ? "Last hour" : `Last ${props.seriesHours(lane)} hours`);
  const opened = createToggles("instance-history");
  // Each of the group's tables once (its keys share them), and those whose
  // reads are failing.
  const tables = createMemo(() => {
    const seen = new Map<string, NonNullable<ComponentKeyInstances["tables"]>[number]>();
    for (const k of keys()) for (const t of k.tables ?? []) seen.set(`${t.endpoint}/${t.poll}`, t);
    return [...seen.values()];
  });
  const stale = createMemo(() => staleTables({ tables: tables() }));

  async function remove(r: InstanceRow) {
    const w = removeWords(props.group.noun, instanceName(r.instance), props.reporter);
    await confirmAction({ title: w.title, body: w.body, confirmLabel: w.confirm, tone: "danger", run: () => props.onRemove(r.instance) });
  }

  // A row's origin is its first value's: the cells of one row are read by one
  // poll of one table, so they share it.
  const rowOrigin = (r: InstanceRow) => keys().map((k) => r.cells.get(k.key)?.value_origin).find(Boolean);
  const dim = (r: InstanceRow) => ({ "text-faint": isMissing(r) });

  function valueCell(r: InstanceRow, k: ComponentKeyInstances): JSX.Element {
    const c = () => r.cells.get(k.key);
    return (
      <Show when={c()} fallback={<span class="text-faint">-</span>}>
        {instanceValueText(c()!.value, k.unit)}
        <Show when={displayUnit(k.unit)}>{(u) => <>{unitGap(u())}<span class="text-faint">{u()}</span></>}</Show>
      </Show>
    );
  }

  // A table's row: when a complete read last saw it. Any other value has no
  // read to have seen it: a property is stored when it changes, so its time
  // is that, and a metric lands every sample, so its time is the last.
  function observedCell(r: InstanceRow): JSX.Element {
    const cells = () => keys().flatMap((k) => (r.cells.get(k.key) ? [{ k, i: r.cells.get(k.key)! }] : []));
    const seen = () => cells().map((c) => c.i.last_observed_at).filter((x): x is string => !!x).sort().at(-1);
    const newest = () => [...cells()].sort((a, b) => Date.parse(b.i.ts) - Date.parse(a.i.ts))[0];
    return (
      <Show when={seen()} fallback={<Show when={newest()}>{(n) => <span>{n().k.lane === "property" ? "changed" : "sampled"} <Time iso={n().i.ts} now={props.now} /></span>}</Show>}>
        {(at) => <Time iso={at()} now={props.now} />}
      </Show>
    );
  }

  function spark(k: ComponentKeyInstances, instance: string) {
    const line = () => props.series(k.key)?.get(instance);
    return (
      <TimeseriesChart
        spark
        mode={k.lane === "property" ? "step" : "line"}
        samples={line()?.samples ?? []}
        carriedIn={line()?.carriedIn}
        now={props.seriesNow}
        windowMs={props.seriesHours(k.lane) * 3600_000}
      />
    );
  }

  return (
    <section data-testid={`instances-${keys().map((k) => k.key).join("+")}`} class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
      <Eyebrow
        label={label()}
        hint={instanceHint(props.group.noun)}
        right={
          <span class="flex items-baseline gap-2 text-xs text-muted">
            <span data-testid="instances-count">{countWords(live(), missing(), props.group.noun)}</span>
            <Show when={single()}>
              <AlarmOnThis reads={keys()[0].key} componentId={props.componentId} label={label()} />
            </Show>
          </span>
        }
      />
      <For each={stale()}>
        {(t) => (
          <p role="status" data-testid="instances-stale" class="mt-1.5 text-xs text-warning">
            The reads of {t.poll} on {t.endpoint} have not completed since {whenWords(t.stale_since!, props.now)}: these rows are as the read at {whenWords(t.read_at, props.now)} left them.
          </p>
        )}
      </For>
      <div class="mt-2 overflow-x-auto">
        <table class="table table-sm" classList={{ "table-fixed": single() }} aria-label={single() ? `${label()} by ${words().one}` : `${label()}, a column per value read`}>
          <thead>
            <tr>
              <th class="w-28">{words().title}</th>
              <Show
                when={single()}
                fallback={
                  <For each={keys()}>
                    {(k) => (
                      <th class="align-bottom">
                        <span class="block">{labelOf(k)}</span>
                        <AlarmOnThis reads={k.key} componentId={props.componentId} label={labelOf(k)} />
                      </th>
                    )}
                  </For>
                }
              >
                <th class="w-28">Value</th>
              </Show>
              <th class="w-36">Last observed</th>
              <th class="w-44">Read by</th>
              <Show when={single()}>
                <th class="w-44">{windowWords(keys()[0].lane)}</th>
              </Show>
              <th class="w-24"><span class="sr-only">Actions</span></th>
            </tr>
          </thead>
          <tbody>
            <KeyedFor each={rows()} by={(r) => r.instance}>
              {(r) => (
                <>
                  <tr data-testid={`instance-row-${r().instance}`} data-presence={r().presence} classList={{ "[&>td]:border-b-0": isMissing(r()) || (!single() && opened.isOpen(r().instance)) }}>
                    <td class="font-data text-xs" classList={dim(r())}>
                      <Show when={!single()} fallback={instanceName(r().instance)}>
                        <button
                          type="button"
                          class="inline-flex cursor-pointer items-center gap-0.5 hover:text-base-content"
                          aria-expanded={opened.isOpen(r().instance)}
                          aria-controls={opened.panelId(r().instance)}
                          aria-label={`History of ${words().one} ${instanceName(r().instance)}`}
                          onClick={() => opened.toggle(r().instance)}
                        >
                          <span class={`text-faint transition-transform ${opened.isOpen(r().instance) ? "rotate-90" : ""}`}><ChevronRight size={11} /></span>
                          {instanceName(r().instance)}
                        </button>
                      </Show>
                    </td>
                    <For each={keys()}>
                      {(k) => <td data-testid={`cell-${k.key}`} class="font-data text-xs" classList={dim(r())}>{valueCell(r(), k)}</td>}
                    </For>
                    <td class="text-xs" classList={{ "text-faint": isMissing(r()), "text-base-content/70": !isMissing(r()) }}>{observedCell(r())}</td>
                    <td class="max-w-44 text-xs" classList={dim(r())}><ValueOrigin origin={rowOrigin(r())} class="max-w-44" /></td>
                    <Show when={single()}>
                      <td classList={{ "opacity-45": isMissing(r()) }}>{spark(keys()[0], r().instance)}</td>
                    </Show>
                    <td class="text-right">
                      <Show when={props.canRemove && isMissing(r())}>
                        <Button size="xs" intent="quiet" onClick={() => void remove(r())} label={removeWords(props.group.noun, instanceName(r().instance), props.reporter).label}>Remove</Button>
                      </Show>
                    </td>
                  </tr>
                  <Show when={!single() && opened.isOpen(r().instance)}>
                    <tr data-testid={`instance-detail-${r().instance}`} classList={{ "[&>td]:border-b-0": isMissing(r()) }}>
                      <td colSpan={columns()} class="pt-0">
                        <ul id={opened.panelId(r().instance)} class="flex flex-wrap gap-x-6 gap-y-2 border-l border-base-300 pl-2.5" classList={{ "opacity-45": isMissing(r()) }}>
                          <For each={keys()}>
                            {(k) => (
                              <li class="flex w-48 flex-col gap-0.5">
                                <span class="text-[11px] text-muted">{labelOf(k)} <span class="text-faint">· {windowWords(k.lane)}</span></span>
                                {spark(k, r().instance)}
                              </li>
                            )}
                          </For>
                        </ul>
                      </td>
                    </tr>
                  </Show>
                  <Show when={isMissing(r()) ? r().missing : undefined}>
                    {(m) => (
                      <tr data-testid={`instance-missing-${r().instance}`}>
                        <td colSpan={columns()} class="pt-0 text-[11px] text-muted">{missingWords(m(), props.now)}</td>
                      </tr>
                    )}
                  </Show>
                </>
              )}
            </KeyedFor>
          </tbody>
        </table>
      </div>
      <Show when={tables().length > 0}>
        <p class="mt-1 text-[11px] text-faint">
          Read as a table by <For each={tables()}>{(t, n) => <><Show when={n() > 0}>, </Show><span class="font-data">{t.endpoint}/{t.poll}</span> (a missing {words().one} leaves {expiryWords(t.expiry_seconds)} after last observed)</>}</For>.
        </p>
      </Show>
    </section>
  );
}
