import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel, UnmatchedPanel } from "./RelatedPanel";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import SystemName from "./SystemName";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { Check, Plus, RefreshCw, X } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, rel } from "../lib/format";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { useMe } from "../lib/auth";
import { componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentAddress, componentWithAddress, distinctTexts, systemAddress, systemWithAddress } from "../lib/system_name";
import { confirmAction } from "../lib/confirm";
import {
  endPorts,
  endSentence,
  groupByEnd,
  joinVerbs,
  matches,
  otherLabel,
  panelRows,
  endDetails,
  endKey,
  endCarriesData,
  dataEnd,
  rowGroup,
  ROW_GROUPS,
  sentence,
  subjectRelationshipsQuery,
  worstFreshness,
  type PanelEnd,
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

export default function RelationshipsPanel(props: { kind: SubjectKind; id: string; canUpdate: boolean; range?: TimeRange }): JSX.Element {
  const [search, setSearch] = useSearchParams();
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
  // The rows again, in the order of the addresses the lists above gave.
  const ordered = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id, addressOf));
  // One row of the list is one thing, holding every relationship with it; the
  // filter keeps a thing when any of them matches.
  const allEnds = createMemo(() => groupByEnd(ordered()));
  // What tells two rows that read the same apart, for each thing; never an ID.
  const details = createMemo(() => endDetails(allEnds(), addressOf));
  const endByKey = createMemo(() => new Map(allEnds().map((e) => [e.key, e])));
  const keptEnds = createMemo(() => allEnds().filter((e) => e.rows.some((r) => matches(r, filter(), addressOf(r)))));
  const keptUnmatched = createMemo(() => unmatched().filter((u) => !text() || u.value.toLowerCase().includes(text()) || u.key.toLowerCase().includes(text())));
  const groups = ROW_GROUPS.map((g) => {
    const [limit, setLimit] = createSignal(GROUP_PAGE);
    const kept = createMemo(() => keptEnds().filter((e) => rowGroup(e.rows[0]!) === g.key));
    return {
      label: g.label,
      kept,
      // A row is a thing, so the count is things, not relationships.
      ends: () => kept().length,
      shown: createMemo(() => kept().slice(0, limit()).map((e) => e.key), stableKeys),
      left: () => kept().length - limit(),
      more: () => setLimit(limit() + PAGE),
      reset: () => setLimit(GROUP_PAGE),
    };
  });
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

  async function endRow(row: PanelRow) {
    const observation = row.rel.type === "observation";
    const body = observation
      ? `Values already there stay. New ones land nowhere until you relate it again, from Unmatched on ${entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream })}'s page.`
      : "Commands can no longer be sent through it. What was already sent stays in the history.";
    if (!(await confirmAction({ title: `End "${sentence(row, details().get(endKey(row)))}"?`, body, confirmLabel: "End", tone: "danger" }))) return;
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

  // The mark a row wears is the worst of its relationships.
  const endFreshness = (end: PanelEnd): FreshnessState => worstFreshness(end.rows.map(freshness));
  const worstRow = (end: PanelEnd) => end.rows.find((r) => freshness(r) === endFreshness(end)) ?? end.rows[0]!;

  // The side panel is in the address (?related=), so Back closes it and a link
  // to it opens it: a thing by "side:kind:id", an unmatched record by
  // "unmatched:key:value".
  const relatedParam = () => {
    const v = search.related;
    return Array.isArray(v) ? v[0] : v;
  };
  const openEnd = createMemo(() => {
    const v = relatedParam();
    const end = v ? endByKey().get(v) : undefined;
    return end && dataEnd(end);
  });
  const openUnmatched = createMemo(() => {
    const v = relatedParam();
    return v?.startsWith("unmatched:") ? unmatchedByKey().get(v.slice("unmatched:".length)) : undefined;
  });
  const showPanel = (key: string) => setSearch({ related: key });
  // Closing follows the value drawer's way (TelemetryTab.closeDrawer): the
  // drawer plays its exit, then the address drops the key as a step of its own,
  // so Back opens the panel again, and the row it came from takes the focus.
  const [closing, setClosing] = createSignal(false);
  const closePanel = () => {
    const key = relatedParam();
    setClosing(true);
    setTimeout(() => {
      setSearch({ related: undefined });
      setClosing(false);
      if (key) document.querySelector<HTMLElement>(`[data-end="${CSS.escape(key)}"] button, [data-unmatched="${CSS.escape(key)}"] button`)?.focus();
    }, 0);
  };
  // A key that names nothing is dropped from the address (replacing, so Back
  // does not return to it) once both reads have answered: a stale link, or the
  // last relationship ended from inside its own panel. It is never dropped on a
  // failed read, which could not tell.
  createEffect(
    () => ({
      key: relatedParam(),
      known: !!openEnd() || !!openUnmatched(),
      ready: !relsQ.isPending && !relsQ.error && (props.kind === "system" || (!unmatchedQ.isPending && !unmatchedQ.error)),
    }),
    (v) => {
      if (v.key && v.ready && !v.known) setSearch({ related: undefined }, { replace: true });
    },
  );
  // What a row says about its own panel to a screen reader.
  const endName = (end: PanelEnd) => `${endSentence(end)}: what it reports`;
  // The line of a row: the verbs, the other end by name and address, the port
  // when it is on one, and the name that tells two alike apart. Never an ID.
  const endLine = (end: PanelEnd): JSX.Element => (
    <>
      {capital(joinVerbs(end.rows.map((r) => r.verb)))}{" "}
      <span class="font-medium">
        <Show when={end.other.kind === "system" || addressOf(end.rows[0]!)} fallback={otherLabel(end.rows[0]!)}>
          <SystemName label={otherLabel(end.rows[0]!)} address={addressOf(end.rows[0]!)} />
        </Show>
      </span>
      <Show when={endPorts(end).length > 0}>
        <> on port{endPorts(end).length > 1 ? "s" : ""} <span class="font-data text-xs">{endPorts(end).join(", ")}</span></>
      </Show>
      <Show when={details().get(end.key)}>{(d) => <span class="ml-1.5 font-data text-xs text-muted break-all">{d()}</span>}</Show>
    </>
  );

  // The picker that relates a record to what it is about: in its row, and in
  // its side panel.
  const relateForm = (u: () => UnmatchedRecord): JSX.Element => (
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
  );

  const failure = () => relsQ.error ?? unmatchedQ.error;
  const shown = () => !!failure() || content();

  return (
    <Show when={shown()}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          label="Relationships"
          hint="What this is joined to. A service, such as a meeting platform, observes things: it reports on each, and the values land on that component or system. A service can also manage a component: its commands go through the service. A row says nothing about time while it is fresh. Open a row to see what the service reports on it and the IDs it uses. Making or ending one needs update on both ends."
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
                    {(key) => (
                      <Show when={endByKey().get(key)}>
                        {(end) => (
                          <li
                            data-testid={`relationship-${end().rows[0]!.rel.id}`}
                            data-end={end().key}
                            class={["group flex min-h-6 items-start gap-x-2 rounded-field px-1", { "cursor-pointer hover:bg-base-200/60": endCarriesData(end()) }]}
                            onClick={() => endCarriesData(end()) && showPanel(end().key)}
                          >
                            <span class="min-w-0 flex-1">
                              <Show
                                when={endCarriesData(end())}
                                fallback={<span>{endLine(end())}</span>}
                              >
                                <button
                                  type="button"
                                  class="text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60 rounded-field"
                                  aria-label={endName(end())}
                                  aria-haspopup="dialog"
                                  onClick={(e) => { e.stopPropagation(); showPanel(end().key); }}
                                >
                                  {endLine(end())}
                                </button>
                              </Show>
                              <Freshness
                                class="ml-2"
                                state={endFreshness(end())}
                                at={worstRow(end()).rel.last_reported_at}
                                since={worstRow(end()).rel.missing_since}
                                why={endFreshness(end()) === "late" ? `${otherLabel(end().rows[0]!)} has gone quiet, so this may be out of date.` : undefined}
                                now={now()}
                              />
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
            <Show when={filter().trim() && keptEnds().length === 0 && rows().length > 0}>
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
                              <tr data-testid={`unmatched-${u().key}-${u().value}`} data-unmatched={`unmatched:${key}`} class="cursor-pointer hover:bg-base-200/60" onClick={() => showPanel(`unmatched:${key}`)}>
                                <td class="font-data text-xs">
                                  <button
                                    type="button"
                                    class="block max-w-full rounded-field text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
                                    aria-label={`What is known of ${u().value}`}
                                    aria-haspopup="dialog"
                                    onClick={(e) => { e.stopPropagation(); showPanel(`unmatched:${key}`); }}
                                  >
                                    <Truncate text={u().value} />
                                    <span class="block text-faint">{u().key}</span>
                                  </button>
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
                                      onClick={(e: MouseEvent) => { e.stopPropagation(); openPicker(key); }}
                                    >
                                      Relate
                                    </Button>
                                  </td>
                                </Show>
                              </tr>
                              <Show when={props.canUpdate && open() === key && relatedParam() !== `unmatched:${key}`}>
                                <tr id={`relate-picker-${pickerId}`} data-testid={`relate-row-${u().value}`} class="bg-base-200/60">
                                  <td colspan={4}>
                                    {relateForm(u)}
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
        <Show when={openEnd()}>
          {(end) => (
            <EndPanel
              end={end()}
              subject={{ kind: props.kind, id: props.id }}
              address={addressOf(end().rows[0]!)}
              range={props.range ?? DEFAULT_RANGE}
              now={now()}
              closing={closing()}
              onClose={closePanel}
              actions={{
                busy: busy(),
                mayWrite,
                canManage,
                detail: (r) => details().get(endKey(r)),
                freshness,
                onEnd: (r) => void endRow(r),
                onManage: (r) => void makeManaged(r),
                refusal: actionRefusal(),
              }}
            />
          )}
        </Show>
        <Show when={openUnmatched()}>
          {(u) => (
            <UnmatchedPanel
              record={u()}
              now={now()}
              closing={closing()}
              onClose={closePanel}
              relate={
                <Show when={props.canUpdate}>
                  <div class="flex flex-col gap-2">
                    <div>
                      <Button size="xs" icon={Plus} label={`Relate ${u().value}`} expanded={open() === recordRowKey(u().key, u().value)} onClick={() => openPicker(recordRowKey(u().key, u().value))}>
                        Relate
                      </Button>
                    </div>
                    <Show when={open() === recordRowKey(u().key, u().value)}>{relateForm(u)}</Show>
                  </div>
                </Show>
              }
            />
          )}
        </Show>
      </section>
    </Show>
  );
}
