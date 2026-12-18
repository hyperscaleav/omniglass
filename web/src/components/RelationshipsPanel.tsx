import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel, UnmatchedPanel } from "./RelatedPanel";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import FlatTable, { type FlatColumn, type SortState } from "./FlatTable";
import Tabs from "./ui/Tabs";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { withBase } from "../lib/base";
import { Check, Plus, RefreshCw, Search, X } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, rel } from "../lib/format";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { useMe } from "../lib/auth";
import { componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentWithAddress, distinctTexts, systemWithAddress, wherePath } from "../lib/system_name";
import { confirmAction } from "../lib/confirm";
import {
  endHref,
  endPorts,
  endSentence,
  groupByEnd,
  matches,
  matchTip,
  otherLabel,
  panelRows,
  wherePaths,
  endDetails,
  endKey,
  endCarriesData,
  dataEnd,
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
  unmatchedHas,
  unmatchedRecordsQuery,
  whatItIs,
  type DownstreamKind,
  type RecordMatch,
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
const FILTER_FROM = 12;
// A record can carry a dozen keys; the row names the first few and the tip the rest.
const KEYS_SHOWN = 4;

const stableKeys = { equals: (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]) };

// What a button for more says: how many it shows, and of how many when that is
// not all of them.
const moreWords = (left: number) => (left > PAGE ? `Show ${PAGE} more of ${left}` : `Show ${left} more`);

// A browser breaks a line at a hyphen, which would cut a serial number in two.
// A longer word than this may break, since it would not fit its column.
const WHOLE_WORD_MAX = 32;
const whole = (word: string) => word.includes("-") && word.length <= WHOLE_WORD_MAX;

// MatchReason is what the driver's match found, in the server's words, with a
// link to each thing it found that the caller can read. The server stops
// counting at two, so the rest are said to be there, never counted.
function MatchReason(props: { match: RecordMatch }): JSX.Element {
  const found = () => props.match.candidates ?? [];
  const others = () => props.match.found - found().length;
  return (
    <>
      <For each={(props.match.reason ?? "").split(" ")}>
        {(word, i) => <>{i() > 0 ? " " : ""}<Show when={whole(word)} fallback={word}><span class="whitespace-nowrap">{word}</span></Show></>}
      </For>
      <Show when={found().length > 0}>
        {": "}
        <For each={found()}>
          {(c, i) => <>{i() > 0 ? ", " : ""}<a href={withBase(endHref(c.kind, c.id))} class="font-medium hover:underline">{entityLabel(c)}</a></>}
        </For>
        <Show when={others() > 0}>{" "}and more</Show>
      </Show>
    </>
  );
}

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
  // Where a thing is, root first, the way the page's breadcrumb reads: the
  // locations from the top down, then the system a component is in.
  const whereChain = (row: PanelRow): string[] => {
    const hit = (row.other.kind === "system" ? systemById() : componentById()).get(row.other.id);
    return hit ? wherePath(hit, row.other.kind as "system" | "component", systemById(), locationById()) : [];
  };
  const addressOf = (row: PanelRow) => whereChain(row).join(" ") || undefined;

  // The search and how many rows of each tab show.
  const [filter, setFilter] = createSignal("");
  const [limits, setLimits] = createSignal<Record<string, number>>({});
  const [sort, setSort] = createSignal<SortState>(null);
  const [tab, setTab] = createSignal("");
  const filterShown = () => rows().length + unmatched().length > FILTER_FROM;
  // The rows again, in the order of the locations the lists above gave.
  const ordered = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id, (r) => addressOf(r)));
  // One row of a table is one thing, holding every relationship with it; the
  // search keeps a thing when any of them matches.
  const allEnds = createMemo(() => groupByEnd(ordered()));
  // What tells two rows that read the same apart, for each thing; never an ID.
  const details = createMemo(() => endDetails(allEnds(), (r) => addressOf(r)));
  const endByKey = createMemo(() => new Map(allEnds().map((e) => [e.key, e])));
  const wheres = createMemo(() =>
    wherePaths(allEnds().map((e) => ({ key: e.key, label: otherLabel(e.rows[0]!), name: e.other.name, path: whereChain(e.rows[0]!) }))),
  );
  type Thing = { end: PanelEnd; label: string; where: string; port: string };
  const things = createMemo<Thing[]>(() =>
    allEnds().map((end) => ({ end, label: otherLabel(end.rows[0]!), where: wheres().get(end.key) ?? "", port: endPorts(end).join(", ") })),
  );
  const kept = (kind: "system" | "component") =>
    things().filter((t) => t.end.other.kind === kind && t.end.rows.some((r) => matches(r, filter(), addressOf(r))));
  const keptUnmatched = createMemo(() => unmatched().filter((u) => unmatchedHas(u, filter())));
  // What a service says a thing is, and why its driver did not link it: a
  // service whose driver matches nothing has neither, and then no column.
  const described = () => unmatched().some((u) => whatItIs(u).length > 0);
  const explained = () => unmatched().some((u) => u.match?.reason);
  const total = (kind: "system" | "component") => things().filter((t) => t.end.other.kind === kind).length;
  // A tab is drawn when it has rows at all; the count on it is what the search keeps.
  const tabs = createMemo(() =>
    [
      total("system") > 0 && { value: "systems", label: `Systems (${kept("system").length})` },
      total("component") > 0 && { value: "components", label: `Components (${kept("component").length})` },
      unmatched().length > 0 && { value: "unmatched", label: `Unmatched (${keptUnmatched().length})` },
    ].filter((t): t is { value: string; label: string } => !!t),
  );
  const activeTab = () => (tabs().some((t) => t.value === tab()) ? tab() : (tabs()[0]?.value ?? ""));
  const limitOf = (k: string) => limits()[k] ?? PAGE;
  const typing = (v: string) => {
    setFilter(v);
    setLimits({});
  };
  const shownUnmatched = createMemo(() => keptUnmatched().slice(0, limitOf("unmatched")).map((u) => recordRowKey(u.key, u.value)), stableKeys);
  const unmatchedByKey = createMemo(() => new Map(unmatched().map((u) => [recordRowKey(u.key, u.value), u])));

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
    // A match is not allowed to undo what a person did, and it made the
    // managed line too.
    const alsoManaged = rows().some((x) => x.rel.type === "management" && x.rel.by === "match" && x.other.id === row.other.id && x.instance === row.instance);
    const matchedBody = observation && row.rel.by === "match"
      ? ` The driver's match will not link it to ${entityLabel({ label: row.rel.downstream_label, name: row.rel.downstream })} again.${alsoManaged ? " This also ends managing it." : ""}`
      : "";
    const body = observation
      ? `Values already there stay. New ones land nowhere until you relate it again, from Unmatched on ${entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream })}'s page.${matchedBody}`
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
  // The name of a row: a button that opens its panel, with the one mark a row
  // wears when something is not fine. A fresh row wears nothing, so a quiet
  // state takes no space. The mark goes here, beside the name, so later
  // marks (an outlet that is off) drop in next to it.
  const matchedBy = (t: Thing) => t.end.rows.find((r) => r.rel.by === "match");
  const differs = (t: Thing) => t.end.rows.find((r) => r.rel.type === "observation" && r.rel.match?.differs_from_link)?.rel.match;
  const nameCell = (t: Thing): JSX.Element => {
    const open = (e: MouseEvent) => { e.stopPropagation(); showPanel(t.end.key); };
    const buttonClass = "min-w-0 truncate rounded-field text-left font-medium focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60";
    return (
      <span class="flex min-w-0 flex-col">
        <span class="flex min-w-0 items-baseline gap-2">
          <Show when={endCarriesData(t.end)} fallback={<span class="font-medium">{t.label}</span>}>
            <Show
              when={matchedBy(t)}
              fallback={
                <button type="button" class={buttonClass} aria-label={endName(t.end)} aria-haspopup="dialog" onClick={open}>
                  {t.label}
                </button>
              }
            >
              {(m) => (
                <Tooltip content={matchTip(m().rel)} class={buttonClass} aria-label={endName(t.end)} aria-haspopup="dialog" onClick={open}>
                  {t.label}
                </Tooltip>
              )}
            </Show>
          </Show>
          <Freshness
            state={endFreshness(t.end)}
            at={worstRow(t.end).rel.last_reported_at}
            since={worstRow(t.end).rel.missing_since}
            why={endFreshness(t.end) === "late" ? `${t.label} has gone quiet, so this may be out of date.` : undefined}
            now={now()}
          />
        </span>
        <Show when={differs(t)}>
          {(m) => <span data-testid="match-differs" class="block whitespace-normal text-xs text-warning"><MatchReason match={m()} /></span>}
        </Show>
      </span>
    );
  };
  // One badge for each kind of relationship the row has, in the API's words for
  // this page's side. Two IDs of one kind are one badge: the IDs are in the panel.
  const badgeCell = (t: Thing): JSX.Element => (
    <span class="inline-flex flex-wrap justify-end gap-1">
      <For each={[...new Set(t.end.rows.map((r) => r.verb))]}>
        {(verb) => <span data-testid="relationship-badge" class="badge badge-ghost badge-sm whitespace-nowrap">{verb}</span>}
      </For>
    </span>
  );
  const tableColumns = (kind: "system" | "component"): FlatColumn<Thing>[] => [
    { key: "name", label: "Name", sortVal: (t) => t.label.toLowerCase(), cell: nameCell },
    {
      key: "where",
      label: "Where",
      sortVal: (t) => t.where.toLowerCase(),
      cellClass: "max-w-0 w-1/2",
      // The whole path; when it must be cut, the front goes, so the room stays in sight.
      cell: (t) => <Truncate start class="text-muted" text={t.where} />,
    },
    ...(things().some((t) => t.end.other.kind === kind && t.port)
      ? [{ key: "port", label: "Port", sortVal: (t: Thing) => t.port, width: "110px", cell: (t: Thing) => <span class="font-data text-xs">{t.port}</span> }]
      : []),
    { key: "relationships", label: "Relationship", headClass: "text-right", cellClass: "text-right", cell: badgeCell },
  ];
  const sorted = (list: Thing[], cols: FlatColumn<Thing>[]) => {
    const by = sort() && cols.find((c) => c.key === sort()!.key)?.sortVal;
    if (!by) return list;
    const dir = sort()!.dir;
    return [...list].sort((a, b) => {
      const x = by(a);
      const y = by(b);
      return dir * (typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true }));
    });
  };
  const onSort = (key: string) => {
    const at = sort();
    setSort(!at || at.key !== key ? { key, dir: 1 } : at.dir === 1 ? { key, dir: -1 } : null);
  };
  const moreButton = (k: string, left: number) => (
    <Show when={left > 0}>
      <div class="mt-1.5">
        <Button size="xs" onClick={() => setLimits({ ...limits(), [k]: limitOf(k) + PAGE })}>
          {moreWords(left)}
        </Button>
      </div>
    </Show>
  );
  const thingsTable = (kind: "system" | "component", label: string): JSX.Element => {
    const cols = createMemo(() => tableColumns(kind));
    const list = createMemo(() => sorted(kept(kind), cols()));
    return (
      <Show when={list().length > 0} fallback={<p class="mt-2 text-xs text-muted">No relationship matches.</p>}>
        <div class="overflow-x-auto">
          <FlatTable
            label={label}
            columns={cols()}
            rows={list().slice(0, limitOf(kind))}
            rowKey={(t) => t.end.key}
            sort={sort()}
            onSort={onSort}
            rowClass={(t) => (endCarriesData(t.end) ? "cursor-pointer hover:bg-base-200/60" : "")}
            rowProps={(t) => ({ "data-testid": `relationship-${t.end.rows[0]!.rel.id}`, "data-end": t.end.key })}
            onRowClick={(t) => endCarriesData(t.end) && showPanel(t.end.key)}
          />
        </div>
        {moreButton(kind, list().length - limitOf(kind))}
      </Show>
    );
  };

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

  const unmatchedTable = (): JSX.Element => (
    <Show when={keptUnmatched().length > 0} fallback={<p class="mt-2 text-xs text-muted">No unmatched ID matches.</p>}>
      <div class="overflow-x-auto rounded-field border border-base-300">
              <table data-testid="unmatched-records" class={["table table-sm table-fixed", { "min-w-[52rem]": explained() }]}>
                <thead>
                  <tr class="text-[11px] text-faint">
                    <th class={described() ? "w-52" : "w-64"}>ID</th>
                    <Show when={described()}><th class="w-56">What it is</th></Show>
                    <Show when={explained()}><th>Not linked because</th></Show>
                    <th class={explained() ? "w-36" : "w-56"}>Heard</th>
                    <Show when={!explained()}><th>Values</th></Show>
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
                                <Show when={described()}>
                                  <td class="text-xs text-base-content/70">
                                    <For each={whatItIs(u())}>{(line) => <Truncate text={line} />}</For>
                                  </td>
                                </Show>
                                <Show when={explained()}>
                                  <td class="text-xs"><Show when={u().match}>{(m) => <MatchReason match={m()} />}</Show></td>
                                </Show>
                                <td class="text-xs text-base-content/70">
                                  <span class="tabular-nums">heard {u().count} {u().count === 1 ? "time" : "times"}</span>
                                  <span class={explained() ? "block text-faint" : "text-faint"}><Show when={!explained()}>{" "}· </Show>last {rel(u().last_heard_at, now())}</span>
                                  <Show when={explained() && (u().keys_carried ?? []).length > 0}>
                                    <Tooltip as="span" tabIndex={0} content={(u().keys_carried ?? []).join(", ")} class="text-faint underline decoration-dotted">
                                      {(u().keys_carried ?? []).length} {(u().keys_carried ?? []).length === 1 ? "value" : "values"}
                                    </Tooltip>
                                  </Show>
                                </td>
                                <Show when={!explained()}>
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
                                </Show>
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
                                  <td colspan={5}>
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

      {moreButton("unmatched", keptUnmatched().length - limitOf("unmatched"))}
    </Show>
  );
  const tabBody = (v: string): JSX.Element =>
    v === "systems" ? thingsTable("system", "Systems") : v === "components" ? thingsTable("component", "Components") : v === "unmatched" ? unmatchedTable() : null;

  const failure = () => relsQ.error ?? unmatchedQ.error;
  const shown = () => !!failure() || content();

  return (
    <Show when={shown()}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          label="Relationships"
          hint="What this is joined to. A service, such as a meeting platform, observes things: it reports on each, and the values land on that component or system. A service can also manage a component: its commands go through the service. Each row is one thing, with a badge for each way it is joined. Open a row to see what the service reports on it, the IDs it uses, and to end or add a relationship, which needs update on both ends. Unmatched lists what a service reported that is not joined to anything yet, kept for seven days after last heard."
          right={
            <Show when={filterShown()}>
              <label class="flex h-8 w-56 items-center gap-1.5 rounded-field border border-[color-mix(in_oklch,var(--color-base-content)_14%,transparent)] bg-base-200 px-2.5 focus-within:border-primary/60">
                <span class="inline-flex text-faint" aria-hidden="true"><Search size={14} /></span>
                <input
                  type="search"
                  class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint"
                  aria-label="Search relationships"
                  placeholder="name, location, ID, serial"
                  value={filter()}
                  onInput={(e) => typing(e.currentTarget.value)}
                />
              </label>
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

        <Show when={notHeard()}>
          <p data-testid="service-quiet" class="mt-3 text-xs text-muted">
            This service has gone quiet, so what is below may be out of date.
            <Show when={lastOfAll()}>{(at) => <Freshness class="ml-2" state="late" at={at()} now={now()} />}</Show>
          </p>
        </Show>

        <Show when={tabs().length > 0}>
          <div class="mt-3">
            <Show when={tabs().length > 1} fallback={tabBody(activeTab())}>
              <Tabs tabs={tabs()} value={activeTab()} onChange={setTab} label="Relationships" variant="border" panelClass="mt-2 focus:outline-none">
                {tabBody}
              </Tabs>
            </Show>
          </div>
        </Show>
        <Show when={hidden() > 0}>
          <p class="mt-2 text-xs text-muted">and {hidden()} more you cannot see</p>
        </Show>
        <Show when={actionRefusal()}>
          {(r) => <div role="alert" class="mt-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
        </Show>
        <Show when={openEnd()}>
          {(end) => (
            <EndPanel
              end={end()}
              subject={{ kind: props.kind, id: props.id }}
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
