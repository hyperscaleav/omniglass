import { For, Show, createEffect, createMemo, createSignal, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel } from "./RelatedPanel";
import MatchFacts from "./MatchFacts";
import { CardSearch, PAGE, SEARCH_FROM, ShowMore } from "./CardList";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import FlatTable, { type FlatColumn, type SortState } from "./FlatTable";
import Tabs from "./ui/Tabs";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { RefreshCw } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError } from "../lib/format";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { APPROVALS_PREFIX } from "../lib/approvals";
import { useMe } from "../lib/auth";
import { componentRef, componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { wherePath } from "../lib/system_name";
import { UNMATCHED_KEY, createOpenPanel } from "../lib/open_panel";
import type { DetailHost } from "../lib/tabstate";
import { confirmAction } from "../lib/confirm";
import {
  carried,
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
import { endRelationship, mayUpdateEnd, refusalWords, unmatchedRecordsQuery, type DownstreamKind } from "../lib/service_records";

// RelationshipsPanel is where a component or a system says what manages or
// schedules it, and what it manages or schedules (#3633, #3739, Epic #3624).
// The section is one card for each verb, headed by it in the API's own words
// from this page's side (#4036): Managed by and Scheduled by, then Manages and
// Schedules. A card shows only when it has rows, and each is the same table on
// both pages, the managed thing's and the managing component's.
//
// A card has a tab for each kind of row it has, Systems and Components, with how
// many rows the reader can view; a card with one kind draws its table with no
// tab bar. From six rows on it has a search box. A row is one thing, never a
// sentence: its name, its location, the record the managing component knows it
// by and what comes through it. Two things with one name are told apart by
// their location, and a thing with two verbs is once in each card.
//
// Rows carry no buttons. A click on a row, or Enter on its name, opens a side
// panel with what the managing component reported on that one thing, and End.
// The records it sent that match nothing yet are a card of their own
// (UnmatchedRecords, #4036).
//
// A relationship whose other end the caller cannot read is not here at all,
// and nothing says it was left out: no count, no line (the server never sends
// it). Making one takes rights on both ends, and someone who may update either
// end ends it (#3889), so its controls show by that. The server has the
// last word, and its refusal is shown in plain words.
//
// A quiet component renders nothing.

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

// The cards, in the order they are drawn: a type, and the side of it this page is
// on, with a hint written for that side.
const CARDS: { type: string; side: PanelRow["side"]; hint: string }[] = [
  {
    type: "manages",
    side: "downstream",
    hint: "What reports on this one, such as a meeting platform. The values it reports show here, and a component's commands can go through it. Record is the ID it knows this one by. Open a row to see what it reported, or to end the relationship.",
  },
  {
    type: "schedules",
    side: "downstream",
    hint: "The booking service that schedules this system. The bookings it reports show here. Record is the calendar it knows this system by. Open a row to see what it reported, or to end the relationship.",
  },
  {
    type: "manages",
    side: "upstream",
    hint: "The systems and components this one reports on. The values it reports show on them, and a component's commands can go through it. Record is the ID it knows each one by. Open a row to see what was reported on it, or to end the relationship.",
  },
  {
    type: "schedules",
    side: "upstream",
    hint: "The systems this booking service schedules. The bookings it reports show on them. Record is the calendar it knows each one by. Open a row to see what was reported on it, or to end the relationship.",
  },
];
const cardKey = (type: string, side: PanelRow["side"]) => `${type}:${side}`;
const CARD_BY_KEY = new Map(CARDS.map((c) => [cardKey(c.type, c.side), c]));

// A thing as a card's row sees it.
type Thing = { end: PanelEnd; label: string; where: string; record: string; through: string };

export default function RelationshipsPanel(props: {
  kind: SubjectKind;
  id: string;
  canUpdate: boolean;
  // A page keeps the open side panel in its address, a blade to itself.
  host: DetailHost;
  range?: TimeRange;
  // Whether to poll while there is nothing here yet.
  live?: boolean;
  // Which list a card opens on.
  list?: string;
}): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  // A page with nothing to show does not poll. The host may know better: its
  // unmatched records say a first relationship may be on its way (#4036).
  const [content, setContent] = createSignal(false);
  const relsQ = useRead(subjectRelationshipsQuery, () => [props.kind, props.id] as const, { refetchInterval: () => (props.live || content() ? LEAF_POLL_MS : false) });

  const rows = createMemo(() => panelRows(relsQ.data?.relationships, props.kind, props.id));
  const any = () => rows().length > 0;
  createEffect(any, (v) => { setContent(v); });

  // The lists that name the other ends are read once there is something to show.
  const need = () => any() && ([] as const);
  const systems = useRead(systemsQuery, need);
  const components = useRead(componentsQuery, need);
  const locations = useRead(locationsQuery, need);
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const systemById = createMemo(() => byId(systems.data));
  const componentById = createMemo(() => byId(components.data));
  const locationById = createMemo(() => byId(locations.data));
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
  // The things of one card: its rows, one per thing.
  const thingsOf = (key: string): Thing[] =>
    groupByEnd(ordered().filter((r) => cardKey(r.rel.type, r.side) === key)).map((end) => ({
      end,
      label: otherLabel(end.rows[0]!),
      where: wheres().get(end.key) ?? "",
      record: endRecords(end).join(", "),
      through: carried(end.rows.map((r) => r.rel)),
    }));

  // Whether the caller may end a row's relationships: it may update this page,
  // or the row's other end.
  const mayEnd = (row: PanelRow) => {
    if (props.canUpdate) return true;
    const hit = (row.other.kind === "system" ? systemById() : componentById()).get(row.other.id);
    return !!hit && mayUpdateEnd(me.data, row.other.kind as DownstreamKind, hit.actions);
  };

  const serviceRef = createMemo(() => componentRef(components.data, props.id));

  const [actionRefusal, setActionRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const refresh = () => revalidated([subjectRelationshipsQuery.keyFor(props.kind, props.id), unmatchedRecordsQuery.keyFor(props.id), APPROVALS_PREFIX]);

  async function endRow(row: PanelRow) {
    const upstream = entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream });
    // A match is not allowed to undo what a person did (#3760).
    const matched = row.rel.by === "match"
      ? ` The driver's match will not link it to ${entityLabel({ label: row.rel.downstream_label, name: row.rel.downstream })} again.`
      : "";
    const body =
      `Values already there stay. New ones are kept, but do not show there until you match it again, from Unmatched on ${upstream}'s page.` +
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

  // The side panel a row opens, by "side:kind:id".
  const panel = createOpenPanel({
    host: props.host,
    mine: (k) => props.kind === "system" || !k.startsWith(UNMATCHED_KEY),
    known: (k) => !!endByKey().get(k) && !!dataEnd(endByKey().get(k)!),
    ready: () => !relsQ.isPending && !relsQ.error,
  });
  const openEnd = createMemo(() => {
    const k = panel.key();
    const end = k ? endByKey().get(k) : undefined;
    return end && dataEnd(end);
  });

  const failure = () => relsQ.error;
  // The cards with anything in them, in order.
  const cards = createMemo(() => [...CARD_BY_KEY.keys()].filter((key) => rows().some((r) => cardKey(r.rel.type, r.side) === key)));

  return (
    <Show when={!!failure() || any()}>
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
          {(key) => (
            <VerbCard
              verb={rows().find((r) => cardKey(r.rel.type, r.side) === key)?.verb ?? ""}
              hint={CARD_BY_KEY.get(key)!.hint}
              things={thingsOf(key)}
              service={props.kind === "component" && props.canUpdate ? serviceRef() : undefined}
              now={now()}
              freshness={endFreshness}
              worstRow={worstRow}
              quiet={key === cardKey("manages", "upstream") && notHeard() ? lastOfAll() || "quiet" : ""}
              onOpen={panel.open}
              list={props.list}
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
              closing={panel.closing()}
              onClose={panel.close}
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
      </div>
    </Show>
  );
}

// VerbCard is the card of one verb: its search, its tabs and its tables. It
// holds no action: a row opens the side panel, which does.
function VerbCard(props: {
  // In the API's words, from this page's side: "managed by".
  verb: string;
  hint: string;
  things: Thing[];
  // This page, when the reader may approve what waits on its records.
  service?: string;
  now: number;
  freshness: (end: PanelEnd) => FreshnessState;
  worstRow: (end: PanelEnd) => PanelRow;
  // The last time a quiet managing component reported, or "quiet" when it
  // never did; empty while it is heard.
  quiet: string;
  onOpen: (key: string) => void;
  // The tab it opens on: systems or components.
  list?: string;
}): JSX.Element {
  const [filter, setFilter] = createSignal("");
  const [limits, setLimits] = createSignal<Record<string, number>>({});
  const [sort, setSort] = createSignal<SortState>(null);
  const [tab, setTab] = createSignal(untrack(() => props.list) ?? "");
  const limitOf = (k: string) => limits()[k] ?? PAGE;
  const typing = (v: string) => {
    setFilter(v);
    setLimits({});
  };

  const title = () => capital(props.verb);
  // A short card has no search, so what was typed while it was long is let go.
  const text = () => (props.things.length >= SEARCH_FROM ? filter() : "");
  // The search keeps a thing when any of its relationships matches, by name,
  // label, location or record.
  const ofKind = (kind: "system" | "component") => props.things.filter((t) => t.end.other.kind === kind);
  const kept = (kind: "system" | "component") =>
    ofKind(kind).filter((t) => t.end.rows.some((r) => matches(r, text(), t.where)));
  // A tab is drawn when it has rows at all, and says how many the reader can
  // view, whatever the search keeps.
  const tabs = createMemo(() =>
    [
      ofKind("system").length > 0 && { value: "systems", label: `Systems (${ofKind("system").length})` },
      ofKind("component").length > 0 && { value: "components", label: `Components (${ofKind("component").length})` },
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
  const tableColumns = (kind: "system" | "component"): FlatColumn<Thing>[] => [
    { key: "name", label: "Name", sortVal: (t) => t.label.toLowerCase(), cell: nameCell },
    ...(ofKind(kind).some((t) => t.where) ? [{
      key: "location",
      label: "Location",
      sortVal: (t: Thing) => t.where.toLowerCase(),
      // A floor of width, so on a narrow window two look-alikes still show the
      // part of the path that tells them apart; the table scrolls sideways past it.
      cellClass: "max-w-0 min-w-48 w-2/5",
      // The whole path; when it must be cut, the front goes, so the system stays in sight.
      cell: (t: Thing) => <Truncate start class="text-muted" text={t.where} />,
    }] : []),
    ...(ofKind(kind).some((t) => t.record)
      ? [{ key: "record", label: "Record", sortVal: (t: Thing) => t.record, cell: (t: Thing) => <span class="font-data text-xs whitespace-nowrap">{t.record}</span> }]
      : []),
    ...(ofKind(kind).some((t) => t.through)
      ? [{ key: "through", label: "Comes through", sortVal: (t: Thing) => t.through, cell: (t: Thing) => <span class="text-xs text-base-content/70 whitespace-nowrap">{t.through}</span> }]
      : []),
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
            rowProps={(t) => ({ "data-testid": `relationship-${t.end.rows[0]!.rel.id}`, "data-panel-key": t.end.key })}
            onRowClick={(t) => endCarriesData(t.end) && props.onOpen(t.end.key)}
          />
        </div>
        <ShowMore left={list().length - limitOf(kind)} onClick={() => setLimits({ ...limits(), [kind]: limitOf(kind) + PAGE })} />
      </Show>
    );
  };

  const tabBody = (v: string): JSX.Element =>
    v === "systems" ? thingsTable("system", "Systems") : v === "components" ? thingsTable("component", "Components") : null;

  return (
    <section data-testid={`relationships-${props.verb.replaceAll(" ", "-")}`} class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
      <Eyebrow
        label={title()}
        hint={props.hint}
        right={
          <Show when={props.things.length >= SEARCH_FROM}>
            <CardSearch label={`Search ${title()}`} placeholder="name, location, record" value={filter()} onInput={typing} />
          </Show>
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
            <Tabs tabs={tabs()} value={activeTab()} onChange={setTab} label={title()} variant="border" panelClass="mt-2 focus:outline-none">
              {tabBody}
            </Tabs>
          </Show>
        </div>
      </Show>
    </section>
  );
}
