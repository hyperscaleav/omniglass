import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel, UnmatchedPanel } from "./RelatedPanel";
import MatchedOn from "./MatchedOn";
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
import { APPROVALS_PREFIX } from "../lib/approvals";
import { useMe } from "../lib/auth";
import { componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentWithAddress, distinctTexts, systemWithAddress, wherePath } from "../lib/system_name";
import { confirmAction } from "../lib/confirm";
import {
  carried,
  endHref,
  endRecords,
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
  mayLink,
  mayUpdateEnd,
  recordRowKey,
  relate as relateRecord,
  refusalWords,
  unmatchedHas,
  unmatchedRecordsQuery,
  whatItIs,
  type DownstreamKind,
  type RecordMatch,
  type UnmatchedRecord,
} from "../lib/service_records";

// RelationshipsPanel is where a component or a system says what manages or
// schedules it, and what it manages or schedules (#3633, #3739, Epic #3624).
// The section is one card per relationship type: a Manages card, and a
// Schedules card for a booking service and the systems it books. Each card is the
// same table on both pages, the managed thing's and the managing component's.
//
// A card has a search box and a tab for each kind of row it has: Systems,
// Components, and Unmatched. Each tab says how many rows the reader can view,
// and a tab with no rows is not drawn; a card with one kind draws its table
// with no tab bar. A row is one thing, never a sentence: its name, its location,
// the record the managing component knows it by, what comes through it, and on
// the right a badge in the type's own words from this page's side ("manages",
// "managed by"). Two things with one name are told apart by their location.
//
// Rows carry no buttons. A click on a row, or Enter on its name, opens a side
// panel with what the managing component reported on that one thing, and End.
// An unmatched record opens its own panel, which holds Manage (or Schedule for
// a booking service's calendar). Only someone who may update the managing
// component sees its unmatched records, since matching one is the only thing
// to do with them.
//
// A relationship whose other end the caller cannot read is not here at all,
// and nothing says it was left out: no count, no line (the server never sends
// it). Making one takes rights on both ends, and someone who may update either
// end ends it (#3889), so its controls show by that. The server has the
// last word, and its refusal is shown in plain words.
//
// A quiet component renders nothing.

const PAGE = 25;
// A record can carry a dozen keys; the row names the first few and the tip the rest.
const KEYS_SHOWN = 4;
// The cards, in the order they are drawn.
const CARD_TYPES = ["manages", "schedules"] as const;
type CardType = (typeof CARD_TYPES)[number];

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);
// The action that matches an unmatched record, in its type's own word: Manage,
// Schedule.
const matchVerb = (type: string) => capital(type.replace(/s$/, ""));

const HINTS: Record<CardType, string> = {
  manages:
    "A managing component, such as a meeting platform, reports on the systems and components it manages. Their values land on them, and a managed component's commands can go through it. Each row is one thing, with its location, the record the managing component knows it by, and what comes through. Open a row to see what was reported on that thing, or to end the relationship, which someone who can edit either end may do. A service matches at its own location and below. Unmatched lists records that are not matched to anything yet, kept for seven days after they were last heard; open one to manage it.",
  schedules:
    "A booking service schedules systems: the bookings it reports land on the system it schedules. Each row is one thing, with its location and the calendar the booking service knows it by. Open a row to see what was reported on that thing, or to end the relationship, which someone who can edit either end may do. Unmatched lists calendars that are not matched to a system yet; open one to schedule it.",
};

// What a button for more says: how many it shows, and of how many when that is
// not all of them.
const moreWords = (left: number) => (left > PAGE ? `Show ${PAGE} more of ${left}` : `Show ${left} more`);

// The kind of proposal a finding waits in Approvals as.
const waitsAs = (m: RecordMatch) => (m.outcome === "several" ? "ambiguous_match" : m.outcome === "shared" ? "re_point" : m.differs_from_link ? "link_move" : "first_match");

// listed joins words as a list: "a", "a and b", "a, b and c".
const listed = (words: string[]) => (words.length < 2 ? words.join("") : `${words.slice(0, -1).join(", ")} and ${words.at(-1)}`);

// MatchFacts is what the driver's match looked up for a record and what came of
// it (#3760, #3889), a line for each fact, with a link to each thing the caller
// can read. approvals is the service whose Approvals the reader can open.
function MatchFacts(props: { match: RecordMatch; approvals?: string }): JSX.Element {
  const m = () => props.match;
  const found = () => m().candidates ?? [];
  // The service's other records on the same thing: some by name, then how many
  // more there are and how many the reader cannot see.
  const others = () => {
    const names = m().also_on ?? [];
    const more = m().also_on_count - m().also_on_hidden - names.length;
    return listed([...names, ...(more > 0 ? [`${more} more`] : []), ...(m().also_on_hidden > 0 ? [`${m().also_on_hidden} you cannot see`] : [])]);
  };
  const things = () => (
    <For each={found()}>
      {(c, i) => <>{i() > 0 ? ", " : ""}<a href={withBase(endHref(c.kind, c.id))} class="font-medium hover:underline">{entityLabel(c)}</a></>}
    </For>
  );
  const facts = (): JSX.Element => {
    switch (m().outcome) {
      case "none":
        return "no match";
      case "no_field":
        return "not reported";
      case "several":
        // The server stops counting past 20, so the rest are said to be there, never counted.
        return <>{things()}{m().found > found().length ? " and more" : ""}</>;
      case "shared":
        return `also on ${others() || "another record"}`;
      case "disagrees":
        return found().length > 0 ? <>two values on {things()}</> : "two values";
      case "loop":
        return found().length > 0 ? <>{things()} manages this service</> : "manages this service";
      case "unlinked":
        return "link ended by a person";
      case "matched":
        // One that waits says so by its link to Approvals.
        return m().differs_from_link ? <>matches {found().length > 0 ? things() : "something you cannot see"}</> : null;
      default:
        return null;
    }
  };
  return (
    <Show when={m().matched_on.field}>
      <MatchedOn on={m().matched_on}>
        <Show when={facts()}>{(f) => <span class="text-muted">{f()}</span>}</Show>
        <Show when={m().rejected}>
          <span class="text-muted">rejected</span>
        </Show>
        <Show when={m().waiting && props.approvals}>
          {(id) => (
            <span>
              <a href={withBase(`/approvals?upstream=${encodeURIComponent(id())}&kind=${waitsAs(m())}`)} class="link link-hover" onClick={(e: MouseEvent) => e.stopPropagation()}>Approvals</a>
            </span>
          )}
        </Show>
      </MatchedOn>
    </Show>
  );
}

// A thing as a card's row sees it.
type Thing = { end: PanelEnd; label: string; where: string; record: string; through: string };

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
  // Only a component can have records of its own, and only someone who may
  // update it, and so match a record, reads them.
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => props.kind === "component" && props.canUpdate && ([props.id] as const), poll);

  const rows = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id));
  const unmatched = createMemo(() => (props.canUpdate ? (unmatchedQ.data?.records ?? []) : []));
  const content = () => rows().length + unmatched().length > 0;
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

  // The rows again, in the order of the locations the lists above gave, folded
  // into one per thing. The side panel opens any of them by its key.
  const ordered = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id, (r) => addressOf(r)));
  const allEnds = createMemo(() => groupByEnd(ordered()));
  // What tells two rows that read the same apart, for each thing; never an ID.
  const details = createMemo(() => endDetails(allEnds(), (r) => addressOf(r)));
  const endByKey = createMemo(() => new Map(allEnds().map((e) => [e.key, e])));
  const wheres = createMemo(() =>
    wherePaths(allEnds().map((e) => ({ key: e.key, label: otherLabel(e.rows[0]!), name: e.other.name, path: whereChain(e.rows[0]!) }))),
  );
  // The things of one card: its type's rows, one per thing.
  const thingsOf = (type: CardType): Thing[] =>
    groupByEnd(ordered().filter((r) => r.rel.type === type)).map((end) => ({
      end,
      label: otherLabel(end.rows[0]!),
      where: wheres().get(end.key) ?? "",
      record: endRecords(end).join(", "),
      through: carried(end.rows.map((r) => r.rel)),
    }));
  const unmatchedOf = (type: CardType) => unmatched().filter((u) => (u.relationship_type ?? "manages") === type);
  const unmatchedByKey = createMemo(() => new Map(unmatched().map((u) => [recordRowKey(u.key, u.value), u])));

  // Whether the caller may end a row's relationships: it may update this page,
  // or the row's other end.
  const mayEnd = (row: PanelRow) => {
    if (props.canUpdate) return true;
    const hit = (row.other.kind === "system" ? systemById() : componentById()).get(row.other.id);
    return !!hit && mayUpdateEnd(me.data, row.other.kind as DownstreamKind, hit.actions);
  };

  // Whether the caller may link a record to a candidate, by its own row's
  // actions; one whose row is not found cannot be chosen.
  const mayChoose = (c: { kind: string; id: string }) => {
    const hit = (c.kind === "system" ? systemById() : componentById()).get(c.id);
    return !!hit && mayLink(me.data, componentById().get(props.id), c.kind as DownstreamKind, hit.actions);
  };

  // This component as an address names it: its name, or its uuid when another
  // component has the same name.
  const serviceRef = createMemo(() => {
    const name = componentById().get(props.id)?.name;
    return name && (components.data ?? []).filter((c) => c.name === name).length === 1 ? name : props.id;
  });

  const choices = createMemo(() => {
    const { systems: s, components: c } = downstreamChoices(systems.data ?? [], components.data ?? [], props.id, me.data);
    return {
      systems: distinctTexts(s.map((x) => ({ id: x.id, name: x.name, text: systemWithAddress(x, placeOf(x)) }))),
      components: distinctTexts(c.map((x) => ({ id: x.id, name: x.name, text: componentWithAddress(x, systemById(), locationById()) })))
        .sort((a, b) => a.text.localeCompare(b.text, undefined, { numeric: true })),
    };
  });

  // The picker in an unmatched record's panel: whether it is open, what was
  // picked, and the server's refusal when it said no.
  const [picking, setPicking] = createSignal(false);
  const [picked, setPicked] = createSignal("");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [actionRefusal, setActionRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const refresh = () => revalidated([subjectRelationshipsQuery.keyFor(props.kind, props.id), unmatchedRecordsQuery.keyFor(props.id), APPROVALS_PREFIX]);

  const openPicker = () => {
    setPicking(!picking());
    setPicked("");
    setRefusal(null);
  };

  async function relate(u: UnmatchedRecord, pick = picked()) {
    const [kind, downstream] = pick.split(":") as [DownstreamKind, string];
    if (!downstream) return;
    setBusy(true);
    setRefusal(null);
    try {
      await relateRecord(props.id, u, kind, downstream);
      setPicking(false);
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

  async function endRow(row: PanelRow) {
    const upstream = entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream });
    // A match is not allowed to undo what a person did (#3760).
    const matched = row.rel.by === "match"
      ? ` The driver's match will not link it to ${entityLabel({ label: row.rel.downstream_label, name: row.rel.downstream })} again.`
      : "";
    const body =
      `Values already there stay. New ones land nowhere until you match it again, from Unmatched on ${upstream}'s page.` +
      (row.rel.type === "manages" ? " Commands can no longer be sent through it, and what was already sent stays in the history." : "") +
      matched;
    if (!(await confirmAction({ title: `End "${sentence(row, details().get(endKey(row)))}"?`, body, confirmLabel: "End", tone: "danger" }))) return;
    setBusy(true);
    setActionRefusal(null);
    try {
      await endRelationship(row.rel.id);
      await refresh();
    } catch (e) {
      if ((e as { status?: number } | null)?.status === 404) {
        setActionRefusal(`${otherLabel(row)}: This relationship is already gone, or outside what you can see.`);
        void refresh();
      } else {
        setActionRefusal(`${otherLabel(row)}: ${refusalWords(e)}`);
      }
    } finally {
      setBusy(false);
    }
  }

  // How fresh a row is. A row that is fresh says nothing: its time is on its
  // name's tip. A scheduled row keeps no time of its own to be late with. A
  // managing component that has gone quiet can tell nothing about any of its
  // rows, so its own page says that once, and only the other end's page marks
  // the row.
  const freshness = (row: PanelRow): FreshnessState => {
    const r = row.rel;
    if (r.presence === "missing") return "missing";
    if (r.presence === "never_reported") return "never";
    if (r.type !== "manages") return "fresh";
    if (!r.last_reported_at) return "never";
    return r.presence === "unknown" && row.side === "downstream" ? "late" : "fresh";
  };
  const notHeard = createMemo(() => rows().some((r) => r.side === "upstream" && r.rel.type === "manages" && r.rel.presence === "unknown"));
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
  const showPanel = (key: string) => {
    setPicking(false);
    setRefusal(null);
    setSearch({ related: key });
  };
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
      setPicking(false);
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
      ready: !relsQ.isPending && !relsQ.error && (props.kind === "system" || !props.canUpdate || (!unmatchedQ.isPending && !unmatchedQ.error)),
    }),
    (v) => {
      if (v.key && v.ready && !v.known) setSearch({ related: undefined }, { replace: true });
    },
  );

  // The picker that matches a record to what it is about, in its side panel. A
  // booking service's calendar is about a system, never a component.
  const relateForm = (u: () => UnmatchedRecord): JSX.Element => {
    const systemsOnly = () => u().relationship_type === "schedules";
    return (
      <div class="flex flex-col gap-1.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-muted">Its values land on</span>
          <select
            class="select select-bordered select-sm min-w-0 max-w-xs flex-1"
            aria-label={`What ${u().value} is about`}
            onChange={(e) => setPicked(e.currentTarget.value)}
          >
            <option value="">{systemsOnly() ? "Pick a system…" : "Pick a system or component…"}</option>
            <Show when={choices().systems.length > 0}>
              <optgroup label="Systems">
                <For each={choices().systems}>{(s) => <option value={`system:${s.id}`}>{s.text}</option>}</For>
              </optgroup>
            </Show>
            <Show when={!systemsOnly() && choices().components.length > 0}>
              <optgroup label="Components">
                <For each={choices().components}>{(c) => <option value={`component:${c.id}`}>{c.text}</option>}</For>
              </optgroup>
            </Show>
          </select>
          <Button
            size="sm"
            intent="action"
            icon={Check}
            label={`${matchVerb(u().relationship_type)} ${u().value} as the one picked`}
            loading={busy()}
            disabled={!picked()}
            onClick={() => void relate(u())}
          >
            {matchVerb(u().relationship_type)}
          </Button>
          <Button square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={() => setPicking(false)} />
        </div>
        <Show when={refusal()}>
          {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
        </Show>
      </div>
    );
  };

  const failure = () => relsQ.error ?? unmatchedQ.error;
  // The cards with anything in them, in order.
  const cards = createMemo(() => CARD_TYPES.filter((t) => rows().some((r) => r.rel.type === t) || unmatchedOf(t).length > 0));

  return (
    <Show when={!!failure() || content()}>
      <div data-testid="relationships" class="flex flex-col gap-3">
        <Show when={failure()}>
          {(err) => (
            <div role="alert" class="flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its relationships: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => void refresh()}>Retry</Button>
            </div>
          )}
        </Show>
        <For each={cards()}>
          {(type) => (
            <TypeCard
              type={type}
              things={thingsOf(type)}
              unmatched={unmatchedOf(type)}
              service={props.kind === "component" && props.canUpdate ? serviceRef() : undefined}
              now={now()}
              freshness={endFreshness}
              worstRow={worstRow}
              quiet={type === "manages" && notHeard() ? lastOfAll() || "quiet" : ""}
              onOpen={showPanel}
            />
          )}
        </For>
        <Show when={actionRefusal()}>
          {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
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
                mayEnd,
                detail: (r) => details().get(endKey(r)),
                freshness,
                onEnd: (r) => void endRow(r),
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
                    <Show when={(u().match?.outcome === "several" || u().match?.outcome === "matched") && (u().match?.candidates ?? []).length > 0}>
                      <section data-testid="unmatched-candidates" class="flex flex-col gap-1.5">
                        <Eyebrow
                          label="Found by the match"
                          hint="What the driver's match found for this record. The record also waits in Approvals."
                        />
                        <ul class="flex flex-col gap-1">
                          <For each={u().match?.candidates ?? []}>
                            {(c) => (
                              <li class="flex items-center gap-2 text-xs">
                                <a href={withBase(endHref(c.kind, c.id))} class="link link-hover min-w-0 flex-1 truncate">{entityLabel(c)}</a>
                                <span class="text-faint">{c.kind}</span>
                                <Button
                                  size="xs"
                                  icon={Check}
                                  label={`${matchVerb(u().relationship_type)} ${u().value} as ${entityLabel(c)}`}
                                  loading={busy()}
                                  disabled={!mayChoose(c)}
                                  onClick={() => void relate(u(), `${c.kind}:${c.id}`)}
                                >
                                  This one
                                </Button>
                              </li>
                            )}
                          </For>
                        </ul>
                        {/* Found counts things the reader may not see and, past what the
                            match keeps, things it never named: either way, not listed. */}
                        <Show when={(u().match?.found ?? 0) > (u().match?.candidates ?? []).length}>
                          <span class="text-xs text-faint">and more not listed here</span>
                        </Show>
                        <Show when={!picking() && refusal()}>
                          {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
                        </Show>
                      </section>
                    </Show>
                    <div>
                      <Button size="xs" icon={Plus} label={`${matchVerb(u().relationship_type)} ${u().value}`} expanded={picking()} onClick={openPicker}>
                        {matchVerb(u().relationship_type)}
                      </Button>
                    </div>
                    <Show when={picking()}>{relateForm(u)}</Show>
                  </div>
                </Show>
              }
            />
          )}
        </Show>
      </div>
    </Show>
  );
}

// TypeCard is one relationship type's card: its search, its tabs and its
// tables. It holds no action: a row opens the side panel, which does.
function TypeCard(props: {
  type: CardType;
  things: Thing[];
  unmatched: UnmatchedRecord[];
  // This page, when the reader may approve what waits on its records.
  service?: string;
  now: number;
  freshness: (end: PanelEnd) => FreshnessState;
  worstRow: (end: PanelEnd) => PanelRow;
  // The last time a quiet managing component reported, or "quiet" when it
  // never did; empty while it is heard.
  quiet: string;
  onOpen: (key: string) => void;
}): JSX.Element {
  const [filter, setFilter] = createSignal("");
  const [limits, setLimits] = createSignal<Record<string, number>>({});
  const [sort, setSort] = createSignal<SortState>(null);
  const [tab, setTab] = createSignal("");
  const limitOf = (k: string) => limits()[k] ?? PAGE;
  const typing = (v: string) => {
    setFilter(v);
    setLimits({});
  };

  // The search keeps a thing when any of its relationships matches, by name,
  // label, location or record.
  const ofKind = (kind: "system" | "component") => props.things.filter((t) => t.end.other.kind === kind);
  const kept = (kind: "system" | "component") =>
    ofKind(kind).filter((t) => t.end.rows.some((r) => matches(r, filter(), t.where)));
  const keptUnmatched = createMemo(() => props.unmatched.filter((u) => unmatchedHas(u, filter())));
  // What a managing component says a thing is, and why its driver did not link
  // it (#3760): one whose driver matches nothing has neither, and then no column.
  const described = () => props.unmatched.some((u) => whatItIs(u).length > 0);
  const explained = () => props.unmatched.some((u) => u.match?.matched_on.field);
  // A tab is drawn when it has rows at all, and says how many the reader can
  // view, whatever the search keeps.
  const tabs = createMemo(() =>
    [
      ofKind("system").length > 0 && { value: "systems", label: `Systems (${ofKind("system").length})` },
      ofKind("component").length > 0 && { value: "components", label: `Components (${ofKind("component").length})` },
      props.unmatched.length > 0 && { value: "unmatched", label: `Unmatched (${props.unmatched.length})` },
    ].filter((t): t is { value: string; label: string } => !!t),
  );
  const activeTab = () => (tabs().some((t) => t.value === tab()) ? tab() : (tabs()[0]?.value ?? ""));

  // What a row says about its own panel to a screen reader.
  const endName = (end: PanelEnd) => `${endSentence(end)}: what it reports`;
  // The name of a row: a button that opens its panel, with the one mark a row
  // wears when something is not fine. A fresh row wears nothing, so a quiet
  // state takes no space. A link the driver's match made says so on the name's
  // tip, and one the match now disagrees with says what it finds instead, under
  // the name (#3760).
  const matchedBy = (t: Thing) => t.end.rows.find((r) => r.rel.by === "match");
  const differs = (t: Thing) => t.end.rows.find((r) => r.rel.match?.differs_from_link);
  const nameCell = (t: Thing): JSX.Element => {
    const open = (e: MouseEvent) => { e.stopPropagation(); props.onOpen(t.end.key); };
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
            state={props.freshness(t.end)}
            at={props.worstRow(t.end).rel.last_reported_at}
            since={props.worstRow(t.end).rel.missing_since}
            why={props.freshness(t.end) === "late" ? `${t.label} has gone quiet, so this may be out of date.` : undefined}
            now={props.now}
          />
        </span>
        <Show when={differs(t)}>
          {(r) => <div data-testid="match-differs" class="whitespace-normal text-xs font-normal"><MatchFacts match={r().rel.match!} approvals={r().side === "upstream" ? props.service : undefined} /></div>}
        </Show>
      </span>
    );
  };
  // The badge, in the API's words for this page's side. Two records of one type
  // are one badge: the records are in their own column.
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
      key: "location",
      label: "Location",
      sortVal: (t) => t.where.toLowerCase(),
      // A floor of width, so on a narrow window two look-alikes still show the
      // part of the path that tells them apart; the table scrolls sideways past it.
      cellClass: "max-w-0 min-w-48 w-2/5",
      // The whole path; when it must be cut, the front goes, so the system stays in sight.
      cell: (t) => <Truncate start class="text-muted" text={t.where} />,
    },
    ...(ofKind(kind).some((t) => t.record)
      ? [{ key: "record", label: "Record", sortVal: (t: Thing) => t.record, cell: (t: Thing) => <span class="font-data text-xs whitespace-nowrap">{t.record}</span> }]
      : []),
    ...(ofKind(kind).some((t) => t.through)
      ? [{ key: "through", label: "Comes through", sortVal: (t: Thing) => t.through, cell: (t: Thing) => <span class="text-xs text-base-content/70 whitespace-nowrap">{t.through}</span> }]
      : []),
    { key: "relationship", label: "Relationship", headClass: "text-right", cellClass: "text-right", cell: badgeCell },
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
      <Show when={list().length > 0} fallback={<p class="mt-2 text-xs text-muted">Nothing matches.</p>}>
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
            onRowClick={(t) => endCarriesData(t.end) && props.onOpen(t.end.key)}
          />
        </div>
        {moreButton(kind, list().length - limitOf(kind))}
      </Show>
    );
  };

  // The Unmatched tab draws the same table as the other two, so the card reads
  // as one list whichever tab is open.
  const unmatchedKey = (u: UnmatchedRecord) => `unmatched:${recordRowKey(u.key, u.value)}`;
  const valuesCell = (u: UnmatchedRecord): JSX.Element => (
    <span class="flex flex-wrap gap-1">
      <For each={(u.keys_carried ?? []).slice(0, KEYS_SHOWN)}>
        {(k) => <span class="badge badge-ghost badge-sm font-data">{k}</span>}
      </For>
      <Show when={(u.keys_carried ?? []).length > KEYS_SHOWN}>
        <Tooltip as="span" content={(u.keys_carried ?? []).join(", ")} class="badge badge-ghost badge-sm">
          +{(u.keys_carried ?? []).length - KEYS_SHOWN} more
        </Tooltip>
      </Show>
    </span>
  );
  // With a match to show, the Heard cell takes the count of values too, so the
  // match has the room.
  const unmatchedColumns = createMemo((): FlatColumn<UnmatchedRecord>[] => [
    {
      key: "record",
      label: "Record",
      cellClass: "font-data text-xs",
      cell: (u) => (
        <button
          type="button"
          class="block max-w-full rounded-field text-left focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
          aria-label={`What is known of ${u.value}`}
          aria-haspopup="dialog"
          onClick={(e) => { e.stopPropagation(); props.onOpen(unmatchedKey(u)); }}
        >
          <span class="block whitespace-nowrap">{u.value}</span>
          <span class="block text-faint">{u.key}</span>
        </button>
      ),
    },
    ...(described()
      ? [{
          key: "what",
          label: "What it is",
          headClass: "w-56",
          cellClass: "text-xs text-base-content/70",
          cell: (u: UnmatchedRecord) => <For each={whatItIs(u)}>{(line) => <Truncate text={line} />}</For>,
        }]
      : []),
    ...(explained()
      ? [{
          key: "matched",
          label: "Matched on",
          cellClass: "text-xs min-w-56",
          cell: (u: UnmatchedRecord) => <Show when={u.match}>{(m) => <MatchFacts match={m()} approvals={props.service} />}</Show>,
        }]
      : []),
    {
      key: "heard",
      label: "Heard",
      cellClass: "text-xs text-base-content/70 whitespace-nowrap",
      cell: (u) =>
        explained() ? (
          <>
            <span class="block tabular-nums">{u.count} {u.count === 1 ? "time" : "times"}</span>
            <span class="block text-faint">last {rel(u.last_heard_at, props.now)}</span>
            <Show when={(u.keys_carried ?? []).length > 0}>
              <Tooltip as="span" tabIndex={0} content={(u.keys_carried ?? []).join(", ")} class="text-faint underline decoration-dotted">
                {(u.keys_carried ?? []).length} {(u.keys_carried ?? []).length === 1 ? "value" : "values"}
              </Tooltip>
            </Show>
          </>
        ) : (
          <>
            <span class="tabular-nums">{u.count} {u.count === 1 ? "time" : "times"}</span>
            <span class="text-faint"> · last {rel(u.last_heard_at, props.now)}</span>
          </>
        ),
    },
    ...(explained() ? [] : [{ key: "values", label: "Values", cell: valuesCell }]),
  ]);
  const unmatchedTable = (): JSX.Element => (
    <Show when={keptUnmatched().length > 0} fallback={<p class="mt-2 text-xs text-muted">Nothing matches.</p>}>
      <Show when={props.unmatched.some((u) => u.match?.outcome === "no_location")}>
        <p class="mt-2 text-xs text-warning">This service has no location, so none of its records can match. Give it one, or give one to the component it is inside.</p>
      </Show>
      <div data-testid="unmatched-records" class="overflow-x-auto">
        <FlatTable
          label="Unmatched"
          columns={unmatchedColumns()}
          rows={keptUnmatched().slice(0, limitOf("unmatched"))}
          rowKey={(u) => unmatchedKey(u)}
          rowClass={() => "cursor-pointer hover:bg-base-200/60"}
          rowProps={(u) => ({ "data-testid": `unmatched-${u.key}-${u.value}`, "data-unmatched": unmatchedKey(u) })}
          onRowClick={(u) => props.onOpen(unmatchedKey(u))}
        />
      </div>
      {moreButton("unmatched", keptUnmatched().length - limitOf("unmatched"))}
    </Show>
  );
  const tabBody = (v: string): JSX.Element =>
    v === "systems" ? thingsTable("system", "Systems") : v === "components" ? thingsTable("component", "Components") : v === "unmatched" ? unmatchedTable() : null;

  return (
    <section data-testid={`relationships-${props.type}`} class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
      <Eyebrow
        label={capital(props.type)}
        hint={HINTS[props.type]}
        right={
          <label class="flex h-8 w-40 items-center sm:w-72 gap-1.5 rounded-field border border-[color-mix(in_oklch,var(--color-base-content)_14%,transparent)] bg-base-200 px-2.5 focus-within:border-primary/60">
            <span class="inline-flex text-faint" aria-hidden="true"><Search size={14} /></span>
            <input
              type="search"
              class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint"
              aria-label={`Search ${capital(props.type)}`}
              placeholder="name, location, record, serial"
              value={filter()}
              onInput={(e) => typing(e.currentTarget.value)}
            />
          </label>
        }
      />
      <Show when={props.quiet}>
        <p data-testid="service-quiet" class="mt-3 text-xs text-muted">
          This component has gone quiet, so what is below may be out of date.
          <Show when={props.quiet !== "quiet"}><Freshness class="ml-2" state="late" at={props.quiet} now={props.now} /></Show>
        </p>
      </Show>
      <Show when={tabs().length > 0}>
        <div class="mt-3">
          <Show when={tabs().length > 1} fallback={tabBody(activeTab())}>
            <Tabs tabs={tabs()} value={activeTab()} onChange={setTab} label={capital(props.type)} variant="border" panelClass="mt-2 focus:outline-none">
              {tabBody}
            </Tabs>
          </Show>
        </div>
      </Show>
    </section>
  );
}
