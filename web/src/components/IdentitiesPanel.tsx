import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { ArrowRight, Check, Plus, RefreshCw, X } from "./icons";
import { componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { systemAddress, systemWithAddress } from "../lib/system_name";
import SystemName from "./SystemName";
import { entityLabel } from "../lib/entities";
import { useMe } from "../lib/auth";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { describeError, rel } from "../lib/format";
import {
  componentRelationshipsQuery,
  downstreamChoices,
  endRelationship,
  mayUpdateDownstream,
  observe,
  observedRecords,
  recordRowKey,
  refusalWords,
  unmatchedRecordsQuery,
  type ComponentRelationships,
  type DownstreamKind,
  type Relationship,
  type UnmatchedRecord,
  type UnmatchedRecords,
} from "../lib/service_records";
import { confirmAction } from "../lib/confirm";
import Truncate from "./ui/Truncate";
import { withBase } from "../lib/base";

// IdentitiesPanel is a service's records (#1389, #3633): the things it reports
// on, each named by a key and a value. It shows two lists under one card: the
// records it OBSERVES (each with the system or component its values land on),
// and the UNMATCHED ones (nothing says what they are about, so their values
// land nowhere), each with a button that makes its relationship in place. A
// component that has neither renders nothing: most report only on themselves.
//
// A relationship whose other end the caller cannot read is counted, never named
// (the server already leaves it out of the list). Only the ones this component
// is the upstream of count here: a service the caller cannot read that observes
// THIS component is no record of its own. Making or ending one writes
// onto both ends, so the controls show only when the caller may update this
// component, and the picker offers only what the caller may update too. The
// server has the last word, and its refusal is shown in plain words on the row
// that asked.
//
// Rows iterate stable keys (record key and value), never the objects a poll
// hands back, so an open picker and its focus survive the next read.

const hasContent = (observed: number, r?: ComponentRelationships, u?: UnmatchedRecords) =>
  observed + (r?.hidden_downstreams ?? 0) + (u?.records ?? []).length > 0;

const stableKeys = { equals: (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]) };

export default function IdentitiesPanel(props: { component: string; canUpdate: boolean }): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  // Both reads poll while the panel shows (the unmatched records move as the
  // service reports), and neither polls on a component with nothing to show.
  // Whether to poll is one reactive fact over both reads, read by both
  // queries' options, so the read that answered first re-applies its
  // interval when the other lands (a read of the cache from inside the
  // interval is recomputed only when that query's own data moves).
  const [live, setLive] = createSignal(false);
  const relationshipsQ = useRead(componentRelationshipsQuery, () => [props.component] as const, { refetchInterval: () => (live() ? LEAF_POLL_MS : false) });
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => [props.component] as const, { refetchInterval: () => (live() ? LEAF_POLL_MS : false) });
  const systems = useRead(systemsQuery);
  const components = useRead(componentsQuery);
  // A system is named with the address of the room it sits at (#2757).
  const locations = useRead(locationsQuery);
  const placeOf = (s: System) => (s.location_id ? (locations.data ?? []).find((l) => l.id === s.location_id) : undefined);

  const serviceId = () => (components.data ?? []).find((c) => c.id === props.component || c.name === props.component)?.id ?? props.component;
  const observed = createMemo(() => observedRecords(relationshipsQ.data, serviceId()));
  const unmatched = createMemo(() => unmatchedQ.data?.records ?? []);
  const content = () => hasContent(observed().length, relationshipsQ.data, unmatchedQ.data);
  createEffect(content, (v) => { setLive(v); });
  const hidden = () => relationshipsQ.data?.hidden_downstreams ?? 0;
  const observedKeys = createMemo(() => observed().map((b) => b.id), stableKeys);
  const observedByKey = createMemo(() => new Map(observed().map((b) => [b.id, b])));
  const unmatchedKeys = createMemo(() => unmatched().map((u) => recordRowKey(u.key, u.value)), stableKeys);
  const unmatchedByKey = createMemo(() => new Map(unmatched().map((u) => [recordRowKey(u.key, u.value), u])));

  const downstreamLabel = (b: Relationship) => entityLabel({ label: b.downstream_label, name: b.downstream });
  // A system's address: the label of its location, when that says more than
  // its own label does.
  const downstreamAddress = (b: Relationship) => {
    if (b.downstream_kind !== "system") return undefined;
    const hit = (systems.data ?? []).find((r) => r.id === b.downstream_id);
    return hit ? systemAddress(hit, placeOf(hit)) : undefined;
  };
  const downstreamHref = (b: Relationship) => (b.downstream_kind === "system" ? `/systems/${b.downstream_id}` : `/components/${b.downstream_id}`);
  // Ending one writes onto both ends, so it shows only where the other end's
  // own row says the caller may update it; one the console has not listed gets
  // no button.
  const canEnd = (b: Relationship) => {
    if (!props.canUpdate) return false;
    const rows: { id: string; actions?: string[] }[] = b.downstream_kind === "system" ? (systems.data ?? []) : (components.data ?? []);
    const hit = rows.find((r) => r.id === b.downstream_id);
    return !!hit && mayUpdateDownstream(me.data, b.downstream_kind as DownstreamKind, hit.actions);
  };
  const choices = createMemo(() => downstreamChoices(systems.data ?? [], components.data ?? [], serviceId(), me.data));

  // One picker open at a time: the row it belongs to, what was picked, and
  // the server's refusal when it said no.
  const [open, setOpen] = createSignal<string | null>(null);
  const [picked, setPicked] = createSignal("");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [endRefusal, setEndRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const refresh = () =>
    revalidated([componentRelationshipsQuery.keyFor(props.component), unmatchedRecordsQuery.keyFor(props.component)]);

  const openPicker = (row: string) => {
    setOpen(open() === row ? null : row);
    setPicked("");
    setRefusal(null);
  };

  async function relate(u: UnmatchedRecord) {
    const [kind, downstream] = picked().split(":") as [DownstreamKind, string];
    if (!downstream) return;
    setBusy(true);
    setRefusal(null);
    try {
      await observe(props.component, u.key, u.value, kind, downstream);
      setOpen(null);
      setPicked("");
      await refresh();
    } catch (e) {
      setRefusal(refusalWords(e));
      // It went away since the picker filled: read the lists again, so the
      // picker stops offering it.
      if ((e as { status?: number } | null)?.status === 404) {
        setPicked("");
        void revalidated([systemsQuery.key, componentsQuery.key]);
      }
    } finally {
      setBusy(false);
    }
  }

  async function end(b: Relationship) {
    if (!(await confirmAction({ title: `End the relationship from ${b.value} to ${downstreamLabel(b)}?`, body: "Values already there stay. New ones land nowhere, and the record waits under Unmatched until you relate it again.", confirmLabel: "End", tone: "danger" }))) return;
    setBusy(true);
    setEndRefusal(null);
    try {
      await endRelationship(b.id);
      await refresh();
    } catch (e) {
      if ((e as { status?: number } | null)?.status === 404) {
        setEndRefusal(`${b.value}: This relationship is already gone, or its other end is outside what you can see.`);
        void refresh();
      } else {
        setEndRefusal(`${b.value}: ${refusalWords(e)}`);
      }
    } finally {
      setBusy(false);
    }
  }

  const failure = () => relationshipsQ.error ?? unmatchedQ.error;
  const shown = () => !!failure() || content();

  return (
    <Show when={shown()}>
      <section data-testid="leaf-identities" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          label="Records"
          hint="This component reports on other things, such as a meeting platform reporting on rooms. Each thing is a record: a key and a value, the id it uses. A relationship says which system or component a record is about, and the record's values land there instead of here. Making one needs update on both ends."
          right={
            <span class="text-xs tabular-nums text-muted">
              {observed().length} observed · {unmatched().length} unmatched
            </span>
          }
        />
        <Show when={failure()}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its records: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => void refresh()}>Retry</Button>
            </div>
          )}
        </Show>

        <div class="mt-3 flex flex-col gap-4">
          <div class="flex flex-col gap-1.5">
            <Eyebrow label="Observes" hint="Each record with a relationship. Its values land on that system or component, with this component named as their source." />
            <Show when={observed().length + hidden() > 0} fallback={<p class="text-muted">No relationships yet.</p>}>
              <div class="overflow-x-auto rounded-field border border-base-300">
                <table data-testid="observed-records" class="table table-sm table-fixed">
                  <thead>
                    <tr class="text-[11px] text-faint">
                      <th class="w-36">Key</th>
                      <th class="w-52">Value</th>
                      <th class="w-8" aria-hidden="true" />
                      <th>Lands on</th>
                      <Show when={props.canUpdate}><th class="w-10"><span class="sr-only">Actions</span></th></Show>
                    </tr>
                  </thead>
                  <tbody>
                    <For each={observedKeys()}>
                      {(key) => (
                        <Show when={observedByKey().get(key)}>
                          {(b) => (
                            <tr data-testid={`observed-${b().key}-${b().value}`}>
                              <td class="font-data text-xs text-muted">{b().key}</td>
                              <td class="font-data text-xs"><Truncate text={b().value ?? b().upstream_instance} /></td>
                              <td class="text-faint"><ArrowRight size={13} /></td>
                              <td>
                                <span class="inline-flex items-baseline gap-2">
                                  <a href={withBase(downstreamHref(b()))} class="min-w-0 hover:underline"><Show when={b().downstream_kind === "system"} fallback={downstreamLabel(b())}><SystemName label={downstreamLabel(b())} address={downstreamAddress(b())} /></Show></a>
                                  <span class="text-[11px] text-faint">{b().downstream_kind}</span>
                                </span>
                              </td>
                              <Show when={props.canUpdate}>
                                <td class="text-right">
                                  <Show when={canEnd(b())}>
                                  <Button square size="xs" icon={X} label={`End ${b().value}`} title="End relationship" disabled={busy()} onClick={() => void end(b())} />
                                  </Show>
                                </td>
                              </Show>
                            </tr>
                          )}
                        </Show>
                      )}
                    </For>
                    <Show when={hidden() > 0}>
                      <tr>
                        <td colspan={props.canUpdate ? 5 : 4} class="text-xs text-muted">
                          and {hidden()} more {hidden() === 1 ? "relationship" : "relationships"} you cannot see
                        </td>
                      </tr>
                    </Show>
                  </tbody>
                </table>
              </div>
            </Show>
            <Show when={endRefusal()}>
              {(r) => (
                <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>
              )}
            </Show>
          </div>

          <div class="flex flex-col gap-1.5">
            <Eyebrow label="Unmatched" hint="Records this component reported that no relationship names. Their values land nowhere until you relate them (the raw log line is still kept here), and the next value after that lands. Kept for seven days after last heard." />
            <Show when={unmatched().length > 0} fallback={<p class="text-muted">Every record it reported has a relationship.</p>}>
              <div class="overflow-x-auto rounded-field border border-base-300">
                <table data-testid="unmatched-records" class="table table-sm table-fixed">
                  <thead>
                    <tr class="text-[11px] text-faint">
                      <th class="w-36">Key</th>
                      <th class="w-52">Value</th>
                      <th class="w-56">Heard</th>
                      <th>Keys it carried</th>
                      <Show when={props.canUpdate}><th class="w-24"><span class="sr-only">Actions</span></th></Show>
                    </tr>
                  </thead>
                  <tbody>
                    <For each={unmatchedKeys()}>
                      {(key) => (
                        <Show when={unmatchedByKey().get(key)}>
                          {(u) => {
                            const pickerId = createUniqueId();
                            return (
                            <>
                              <tr data-testid={`unmatched-${u().key}-${u().value}`}>
                                <td class="font-data text-xs text-muted">{u().key}</td>
                                <td class="font-data text-xs"><Truncate text={u().value} /></td>
                                <td class="text-xs text-base-content/70">
                                  <span class="tabular-nums">heard {u().count} {u().count === 1 ? "time" : "times"}</span>
                                  <span class="text-faint"> · last {rel(u().last_heard_at, now())}</span>
                                </td>
                                <td>
                                  <span class="flex flex-wrap gap-1">
                                    <For each={u().keys_carried ?? []}>
                                      {(k) => <span class="badge badge-ghost badge-sm font-data">{k}</span>}
                                    </For>
                                  </span>
                                </td>
                                <Show when={props.canUpdate}>
                                  <td class="text-right">
                                    <Button
                                      size="xs"
                                      icon={Plus}
                                      label={`Relate ${u().value}`}
                                      expanded={open() === key}
                                      controls={`relate-picker-${pickerId}`}
                                      onClick={() => openPicker(key)}
                                    >
                                      Relate
                                    </Button>
                                  </td>
                                </Show>
                              </tr>
                              <Show when={props.canUpdate && open() === key}>
                                <tr id={`relate-picker-${pickerId}`} data-testid={`relate-row-${u().value}`} class="bg-base-200/60">
                                  <td colspan={5}>
                                    <div class="flex flex-col gap-1.5">
                                      <div class="flex flex-wrap items-center gap-1.5">
                                        <span class="text-xs text-muted">Its values land on</span>
                                        <select
                                          class="select select-bordered select-sm min-w-0 max-w-xs flex-1"
                                          aria-label={`What ${u().value} is about`}
                                          onChange={(e) => setPicked(e.currentTarget.value)}
                                        >
                                          <option value="">Pick a system or component…</option>
                                          <Show when={choices().systems.length > 0}>
                                            <optgroup label="Systems">
                                              <For each={choices().systems}>{(s) => <option value={`system:${s.id}`}>{systemWithAddress(s, placeOf(s))}</option>}</For>
                                            </optgroup>
                                          </Show>
                                          <Show when={choices().components.length > 0}>
                                            <optgroup label="Components">
                                              <For each={choices().components}>{(c) => <option value={`component:${c.id}`}>{entityLabel(c)}</option>}</For>
                                            </optgroup>
                                          </Show>
                                        </select>
                                        <Button
                                          size="sm"
                                          intent="action"
                                          icon={Check}
                                          label={`Relate ${u().value} to the one picked`}
                                          loading={busy()}
                                          disabled={!picked()}
                                          onClick={() => void relate(u())}
                                        >
                                          Relate
                                        </Button>
                                        <Button square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={() => setOpen(null)} />
                                      </div>
                                      <Show when={refusal()}>
                                        {(r) => (
                                          <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>
                                        )}
                                      </Show>
                                    </div>
                                  </td>
                                </tr>
                              </Show>
                            </>
                            );
                          }}
                        </Show>
                      )}
                    </For>
                  </tbody>
                </table>
              </div>
            </Show>
          </div>
        </div>
      </section>
    </Show>
  );
}
