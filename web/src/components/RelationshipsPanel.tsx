import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { LastReported, type FreshnessState } from "./Freshness";
import SystemName from "./SystemName";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { Check, Plus, RefreshCw, X } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, rel } from "../lib/format";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { useMe } from "../lib/auth";
import { withBase } from "../lib/base";
import { componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentAddress, componentWithAddress, distinctTexts, systemAddress, systemWithAddress } from "../lib/system_name";
import { confirmAction } from "../lib/confirm";
import {
  endHref,
  matches,
  otherLabel,
  panelRows,
  instanceTip,
  rowDetails,
  rowGroup,
  ROW_GROUPS,
  sentence,
  subjectRelationshipsQuery,
  type PanelRow,
  type SubjectKind,
} from "../lib/relationships";
import {
  downstreamChoices,
  endRelationship,
  manage,
  mayUpdateEnd,
  observe,
  recordRowKey,
  refusalWords,
  unmatchedRecordsQuery,
  type DownstreamKind,
  type UnmatchedRecord,
} from "../lib/service_records";

// RelationshipsPanel is the one place a component or a system says what it is
// joined to by observation and management (#3633, Epic #3624). Each live
// relationship is one row that reads as a sentence from this page's side, in
// the type's own words, naming the other end and the row it is on:
//
//   on a codec:    Observed by UCC Platform as dev-42
//                  Managed by UCC Platform as dev-42
//   on a platform: Observes Codec as dev-42
//
// Two facts about one record (observed and managed) are two rows, side by side,
// each with its own time and its own End. A sentence that joins them ("Observed
// and managed by") would have to give up either the exact words a reader looks
// for or the one control that ends one fact and not the other.
//
// What this page relies on comes first, with no heading: that end is always a
// component. What it observes or manages is a system or a component, and a
// name alone does not say which, so each has its own heading and count.
//
// A service also lists here its records with no relationship, under
// Unmatched, and can relate one in place. A service can hold hundreds of
// records, so each list shows the first rows and a button of its own for more
// (many systems never push the components out of sight), and one filter for
// them all appears once there are enough rows to need it.
//
// A relationship whose other end the caller cannot read is counted, never
// named (the server already leaves it out). Making or ending one writes onto
// both ends, so its controls show only when the caller may update this page and
// the other end. The server has the last word, and its refusal is shown in
// plain words on the panel.
//
// A quiet component renders nothing. Rows iterate their relationship's id, so
// an open picker and its focus survive the next poll.

const PAGE = 25;
// How many lines each heading starts with.
const GROUP_PAGE = 10;
const FILTER_FROM = 12;
// A record can carry a dozen keys; the row names the first few and the tip the rest.
const KEYS_SHOWN = 4;

const stableKeys = { equals: (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]) };

// What a button for more says: how many it shows, and of how many when that is
// not all of them.
const moreWords = (left: number) => (left > PAGE ? `Show ${PAGE} more of ${left}` : `Show ${left} more`);

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

export default function RelationshipsPanel(props: { kind: SubjectKind; id: string; canUpdate: boolean }): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  // Whether to poll is one reactive fact over both reads, read by both
  // queries' options, so the read that answered first re-applies its interval
  // when the other lands. A page with nothing to show does not poll.
  const [live, setLive] = createSignal(false);
  const poll = { refetchInterval: () => (live() ? LEAF_POLL_MS : false) as number | false };
  const relsQ = useRead(subjectRelationshipsQuery, () => [props.kind, props.id] as const, poll);
  // Only a component can be a service with records of its own.
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => props.kind === "component" && ([props.id] as const), poll);

  const rows = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id));
  const unmatched = createMemo(() => unmatchedQ.data?.records ?? []);
  const hidden = () => relsQ.data?.hidden ?? 0;
  const content = () => rows().length + hidden() + unmatched().length > 0;
  createEffect(content, (v) => { setLive(v); });

  // The lists that name the other ends and fill the picker are read once there
  // is something to show.
  const need = () => content() && ([] as const);
  const systems = useRead(systemsQuery, need);
  const components = useRead(componentsQuery, need);
  const locations = useRead(locationsQuery, need);
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const systemById = createMemo(() => byId(systems.data));
  const componentById = createMemo(() => byId(components.data));
  const locationById = createMemo(() => byId(locations.data));
  const placeOf = (s: System) => (s.location_id ? locationById().get(s.location_id) : undefined);
  // What tells two ends with one name apart: a system's location, and the system a
  // component is in. A service that observes this page is named alone, since a
  // page has few of those and their names differ.
  const addressOf = (row: PanelRow) => {
    if (row.other.kind === "system") {
      const hit = systemById().get(row.other.id);
      return hit ? systemAddress(hit, placeOf(hit)) : undefined;
    }
    if (row.side === "downstream") return undefined;
    const hit = componentById().get(row.other.id);
    return hit ? componentAddress(hit, systemById(), locationById()) : undefined;
  };

  // The filter and how many rows of each list show.
  const [filter, setFilter] = createSignal("");
  const [unmatchedLimit, setUnmatchedLimit] = createSignal(PAGE);
  const filterShown = () => rows().length + unmatched().length > FILTER_FROM;
  const text = () => filter().trim().toLowerCase();
  const details = createMemo(() => rowDetails(rows(), addressOf));
  // The rows again, in the order of the addresses the lists above gave.
  const ordered = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id, addressOf));
  const keptRows = createMemo(() => ordered().filter((r) => matches(r, filter(), addressOf(r))));
  const keptUnmatched = createMemo(() => unmatched().filter((u) => !text() || u.value.toLowerCase().includes(text()) || u.key.toLowerCase().includes(text())));
  const groups = ROW_GROUPS.map((g) => {
    const [limit, setLimit] = createSignal(GROUP_PAGE);
    const kept = createMemo(() => keptRows().filter((r) => rowGroup(r) === g.key));
    return {
      label: g.label,
      kept,
      // A component both observed and managed is two lines and one component.
      ends: () => new Set(kept().map((r) => r.other.id)).size,
      shown: createMemo(() => kept().slice(0, limit()).map((r) => r.rel.id), stableKeys),
      left: () => kept().length - limit(),
      more: () => setLimit(limit() + PAGE),
      reset: () => setLimit(GROUP_PAGE),
    };
  });
  const rowById = createMemo(() => new Map(rows().map((r) => [r.rel.id, r])));
  const shownUnmatched = createMemo(() => keptUnmatched().slice(0, unmatchedLimit()).map((u) => recordRowKey(u.key, u.value)), stableKeys);
  const unmatchedByKey = createMemo(() => new Map(unmatched().map((u) => [recordRowKey(u.key, u.value), u])));
  const typing = (v: string) => {
    setFilter(v);
    groups.forEach((g) => g.reset());
    setUnmatchedLimit(PAGE);
  };

  // The counts beside the heading: only a service has records to count.
  const observed = () => rows().filter((r) => r.side === "upstream" && r.rel.type === "observation").length;
  const managed = () => rows().filter((r) => r.side === "upstream" && r.rel.type === "management").length;
  const isService = () => observed() + managed() + unmatched().length > 0;
  const counts = () =>
    [`${observed()} observed`, managed() > 0 ? `${managed()} managed` : "", `${unmatched().length} unmatched`].filter(Boolean).join(" · ");

  // What the caller may write: this page, and the row's other end.
  const mayWrite = (row: PanelRow) => {
    if (!props.canUpdate) return false;
    const hit = (row.other.kind === "system" ? systemById() : componentById()).get(row.other.id);
    return !!hit && mayUpdateEnd(me.data, row.other.kind as DownstreamKind, hit.actions);
  };
  // A component this service observes on a record can also be managed through
  // it, once, so the button shows where no management row exists yet.
  const managedKeys = createMemo(
    () => new Set(rows().filter((r) => r.side === "upstream" && r.rel.type === "management").map((r) => `${r.other.id}\u0000${r.instance}`)),
  );
  const canManage = (row: PanelRow) =>
    row.side === "upstream" && row.rel.type === "observation" && row.other.kind === "component" && !!row.rel.key && !managedKeys().has(`${row.other.id}\u0000${row.instance}`) && mayWrite(row);

  const choices = createMemo(() => {
    const { systems: s, components: c } = downstreamChoices(systems.data ?? [], components.data ?? [], props.id, me.data);
    return {
      systems: distinctTexts(s.map((x) => ({ id: x.id, name: x.name, text: systemWithAddress(x, placeOf(x)) }))),
      components: distinctTexts(c.map((x) => ({ id: x.id, name: x.name, text: componentWithAddress(x, systemById(), locationById()) })))
        .sort((a, b) => a.text.localeCompare(b.text, undefined, { numeric: true })),
    };
  });

  // One picker open at a time: the row it belongs to, what was picked, and
  // the server's refusal when it said no.
  const [open, setOpen] = createSignal<string | null>(null);
  const [picked, setPicked] = createSignal("");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [actionRefusal, setActionRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const refresh = () => revalidated([subjectRelationshipsQuery.keyFor(props.kind, props.id), unmatchedRecordsQuery.keyFor(props.id)]);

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
      await observe(props.id, u.key, u.value, kind, downstream);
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

  async function makeManaged(row: PanelRow) {
    setBusy(true);
    setActionRefusal(null);
    try {
      await manage(props.id, row.rel.key!, row.instance, row.other.id);
      await refresh();
    } catch (e) {
      setActionRefusal(`${otherLabel(row)}: ${refusalWords(e)}`);
    } finally {
      setBusy(false);
    }
  }

  async function end(row: PanelRow) {
    const observation = row.rel.type === "observation";
    const body = observation
      ? `Values already there stay. New ones land nowhere until you relate it again, from Unmatched on ${entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream })}'s page.`
      : "Commands can no longer be sent through it. What was already sent stays in the history.";
    if (!(await confirmAction({ title: `End "${sentence(row, details().get(row.rel.id))}"?`, body, confirmLabel: "End", tone: "danger" }))) return;
    setBusy(true);
    setActionRefusal(null);
    try {
      await endRelationship(row.rel.id);
      await refresh();
    } catch (e) {
      if ((e as { status?: number } | null)?.status === 404) {
        setActionRefusal(`${otherLabel(row)}: This relationship is already gone, or its other end is outside what you can see.`);
        void refresh();
      } else {
        setActionRefusal(`${otherLabel(row)}: ${refusalWords(e)}`);
      }
    } finally {
      setBusy(false);
    }
  }

  // How fresh a row is. A row that is fresh says nothing: its time is on its
  // name's tip. A managed row has no reports of its own to be late with. A
  // service that has gone quiet can tell nothing about any of its rows, so its
  // own page says that once, and only the other end's page marks the row.
  const freshness = (row: PanelRow): FreshnessState => {
    const r = row.rel;
    if (r.presence === "missing") return "missing";
    if (r.presence === "never_reported") return "never";
    if (r.type !== "observation") return "fresh";
    if (!r.last_reported_at) return "never";
    return r.presence === "unknown" && row.side === "downstream" ? "late" : "fresh";
  };
  const notHeard = createMemo(() => rows().some((r) => r.side === "upstream" && r.rel.presence === "unknown"));
  // The last time it reported on anything, for the line that says it has gone quiet.
  const lastOfAll = createMemo(() =>
    rows()
      .filter((r) => r.side === "upstream")
      .map((r) => r.rel.last_reported_at ?? "")
      .reduce((a, b) => (Date.parse(b) > (Date.parse(a) || 0) ? b : a), ""),
  );

  // What a name's tip says: the ID its service uses, and when it last reported.
  const nameTip = (row: PanelRow) => {
    const id = instanceTip(row);
    const at = row.rel.last_reported_at;
    return (id || at) && (
      <span class="flex flex-col gap-0.5">
        <Show when={id}>
          {(tip) => (
            <span>
              {tip().label} <span class="inline-block break-all font-data text-[11px]">{tip().id}</span>
            </span>
          )}
        </Show>
        <Show when={at}>{(t) => <LastReported at={t()} now={now()} />}</Show>
      </span>
    );
  };

  const failure = () => relsQ.error ?? unmatchedQ.error;
  const shown = () => !!failure() || content();

  return (
    <Show when={shown()}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          label="Relationships"
          hint="What this is joined to. A service, such as a meeting platform, observes things: it reports on each, and the values land on that component or system. A service can also manage a component: its commands go through the service. A row says nothing about time while it is fresh. Point at a name for when it was last reported and the ID the service uses. Making or ending one needs update on both ends."
          right={
            <Show when={isService()}>
              <span class="text-xs tabular-nums text-muted">{counts()}</span>
            </Show>
          }
        />
        <Show when={failure()}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its relationships: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => void refresh()}>Retry</Button>
            </div>
          )}
        </Show>

        <Show when={filterShown()}>
          <input
            type="search"
            class="input input-bordered input-sm mt-3 w-full max-w-xs"
            aria-label="Filter relationships"
            placeholder="filter by name or ID"
            value={filter()}
            onInput={(e) => typing(e.currentTarget.value)}
          />
        </Show>

        <Show when={notHeard()}>
          <p data-testid="service-quiet" class="mt-3 text-xs text-muted">
            This service has gone quiet, so what is below may be out of date.
            <Show when={lastOfAll()}>{(at) => <Freshness class="ml-2" state="late" at={at()} now={now()} />}</Show>
          </p>
        </Show>

        <Show when={rows().length + hidden() > 0}>
          <div class="mt-3 flex flex-col gap-4">
            {groups.map((g) => (
              <Show when={g.kept().length > 0}>
                <div class="flex flex-col gap-1.5">
                  <Show when={g.label}>{(label) => <Eyebrow label={`${label()} (${g.ends()})`} />}</Show>
                  <ul class="flex flex-col gap-1.5" aria-label={g.label}>
                  <For each={g.shown()}>
                    {(id) => (
                      <Show when={rowById().get(id)}>
                        {(row) => (
                          <li data-testid={`relationship-${id}`} class="flex min-h-6 items-start gap-x-2">
                            <span class="min-w-0 flex-1">
                              {capital(row().verb)}{" "}
                              <Tooltip as="a" content={nameTip(row())} href={withBase(endHref(row().other.kind, row().other.id))} class="font-medium hover:underline">
                                <Show when={row().other.kind === "system" || addressOf(row())} fallback={otherLabel(row())}>
                                  <SystemName label={otherLabel(row())} address={addressOf(row())} />
                                </Show>
                              </Tooltip>
                              <Show when={row().port}>{(p) => <> on port <span class="font-data text-xs">{p()}</span></>}</Show>
                              <Show when={details().get(id)}>{(d) => <span class="ml-1.5 font-data text-xs text-muted break-all">{d()}</span>}</Show>
                              <Freshness
                                class="ml-2"
                                state={freshness(row())}
                                at={row().rel.last_reported_at}
                                since={row().rel.missing_since}
                                why={freshness(row()) === "late" ? `${otherLabel(row())} has gone quiet, so this may be out of date.` : undefined}
                                now={now()}
                              />
                            </span>
                            <span class="flex shrink-0 items-center gap-1">
                              <Show when={canManage(row())}>
                                <Button size="xs" icon={Plus} label={`Manage ${otherLabel(row())}${details().get(id) ? ` (${details().get(id)})` : ""}`} disabled={busy()} onClick={() => void makeManaged(row())}>
                                  Manage
                                </Button>
                              </Show>
                              <Show when={mayWrite(row())}>
                                <Button square size="xs" icon={X} label={`End: ${sentence(row(), details().get(id))}`} title="End relationship" disabled={busy()} onClick={() => void end(row())} />
                              </Show>
                            </span>
                          </li>
                        )}
                      </Show>
                    )}
                  </For>
                  </ul>
                  <Show when={g.left() > 0}>
                    <div>
                      <Button size="xs" onClick={g.more}>
                        {moreWords(g.left())}
                      </Button>
                    </div>
                  </Show>
                </div>
              </Show>
            ))}
            <Show when={filter().trim() && keptRows().length === 0 && rows().length > 0}>
              <p class="text-xs text-muted">No relationship matches.</p>
            </Show>
            <Show when={hidden() > 0}>
              <p class="text-xs text-muted">and {hidden()} more you cannot see</p>
            </Show>
          </div>
        </Show>
        <Show when={actionRefusal()}>
          {(r) => <div role="alert" class="mt-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
        </Show>

        <Show when={unmatched().length > 0}>
          <div class="mt-4 flex flex-col gap-1.5">
            <Eyebrow label="Unmatched" hint="Things this component reports on that are not linked to a system or component yet. Their values land nowhere until you relate them (the raw log line is still kept here), and the next value after that lands. Kept for seven days after last heard." />
            <div class="overflow-x-auto rounded-field border border-base-300">
              <table data-testid="unmatched-records" class="table table-sm table-fixed">
                <thead>
                  <tr class="text-[11px] text-faint">
                    <th class="w-64">ID</th>
                    <th class="w-56">Heard</th>
                    <th>Values</th>
                    <Show when={props.canUpdate}><th class="w-24"><span class="sr-only">Actions</span></th></Show>
                  </tr>
                </thead>
                <tbody>
                  <For each={shownUnmatched()}>
                    {(key) => (
                      <Show when={unmatchedByKey().get(key)}>
                        {(u) => {
                          const pickerId = createUniqueId();
                          return (
                            <>
                              <tr data-testid={`unmatched-${u().key}-${u().value}`}>
                                <td class="font-data text-xs">
                                  <Truncate text={u().value} />
                                  <span class="block text-faint">{u().key}</span>
                                </td>
                                <td class="text-xs text-base-content/70">
                                  <span class="tabular-nums">heard {u().count} {u().count === 1 ? "time" : "times"}</span>
                                  <span class="text-faint"> · last {rel(u().last_heard_at, now())}</span>
                                </td>
                                <td>
                                  <span class="flex flex-wrap gap-1">
                                    <For each={(u().keys_carried ?? []).slice(0, KEYS_SHOWN)}>
                                      {(k) => <span class="badge badge-ghost badge-sm font-data">{k}</span>}
                                    </For>
                                    <Show when={(u().keys_carried ?? []).length > KEYS_SHOWN}>
                                      <Tooltip as="span" content={(u().keys_carried ?? []).join(", ")} class="badge badge-ghost badge-sm">
                                        +{(u().keys_carried ?? []).length - KEYS_SHOWN} more
                                      </Tooltip>
                                    </Show>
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
                                  <td colspan={4}>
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
                                              <For each={choices().systems}>{(s) => <option value={`system:${s.id}`}>{s.text}</option>}</For>
                                            </optgroup>
                                          </Show>
                                          <Show when={choices().components.length > 0}>
                                            <optgroup label="Components">
                                              <For each={choices().components}>{(c) => <option value={`component:${c.id}`}>{c.text}</option>}</For>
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
            <Show when={keptUnmatched().length > unmatchedLimit()}>
              <div>
                <Button size="xs" onClick={() => setUnmatchedLimit(unmatchedLimit() + PAGE)}>
                  {moreWords(keptUnmatched().length - unmatchedLimit())}
                </Button>
              </div>
            </Show>
          </div>
        </Show>
      </section>
    </Show>
  );
}
