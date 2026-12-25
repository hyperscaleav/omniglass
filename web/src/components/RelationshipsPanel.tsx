import { For, Show, createEffect, createMemo, createSignal, createUniqueId, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import AddRelationship from "./AddRelationship";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import HealthBadge from "./HealthBadge";
import { EndPanel } from "./RelatedPanel";
import MatchFacts from "./MatchFacts";
import { CardSearch, PAGE, SEARCH_FROM, ShowMore } from "./CardList";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import FlatTable, { type FlatColumn, type SortState } from "./FlatTable";
import ConfirmDialog from "./ui/ConfirmDialog";
import Tabs from "./ui/Tabs";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { Plus, RefreshCw, Trash, X } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError } from "../lib/format";
import { dotHealth, LEAF_POLL_MS } from "../lib/component_leaf";
import { APPROVALS_PREFIX } from "../lib/approvals";
import { useMe } from "../lib/auth";
import { componentRef, componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { fleetViewQuery } from "../lib/fleet";
import { reachabilityQuery } from "../lib/reachability";
import { wherePath } from "../lib/system_name";
import { UNMATCHED_KEY, createOpenPanel } from "../lib/open_panel";
import type { DetailHost } from "../lib/tabstate";
import { confirmAction } from "../lib/confirm";
import { dependenciesQuery, distantHolders, edgeKey, portDown, refusalWords as dependencyRefusal, removeDependency, upstreamHolds, type Dependency } from "../lib/dependencies";
import { joinRows, joinedCounts, joinedWords, orderRows, rowHas, type Joined, type ListedRow } from "../lib/joined";
import {
  dataEnd,
  endCarriesData,
  endDetails,
  endKey,
  endSentence,
  groupByEnd,
  matchTip,
  otherLabel,
  panelRow,
  panelRows,
  relationshipsHref,
  sentence,
  subjectRelationshipsQuery,
  wherePaths,
  worstFreshness,
  type PanelEnd,
  type PanelRow,
  type SubjectKind,
} from "../lib/relationships";
import { endRelationship, mayUpdateEnd, refusalWords, unmatchedRecordsQuery, type DownstreamKind } from "../lib/service_records";

// RelationshipsPanel is the one card that says what a component or a system is
// joined to (#3633, #3739, #4036, Epic #3624), whatever joins them: what manages or
// schedules it, what it manages or schedules, and what it needs or is needed for by
// power, host, path or signal. A dependency is a relationship, so it is a row like
// any other. The API has the two in reads of their own until #3752 makes them one,
// and lib/joined puts them together; a system has only the first.
//
// A row is one thing joined in one way, and its Relationship column says how from
// this page's side, with the outlet, port or role after it: "power from, outlet 1".
// What this page relies on comes first, then the rest. A column shows only when some
// row has something for it, the lists of systems and of components are a tab each when
// there are both, and from six rows on there is a search over all of it.
//
// A managed or scheduled row opens a side panel, with what the managing component
// reported on that one thing, and End. A dependency's name links to the other
// component, and one this component has on another is removed on its row, after a
// confirm, by someone who may update this component; the other direction is the
// other component's own fact. The upstream that holds this component right now, and
// a port its switch reports down, are marked beside the words that say how the two
// are joined.
//
// A relationship whose other end the caller cannot read is not here at all, and
// nothing says it was left out. A dependency that needs this one and cannot be read
// is counted, never named, as the server sends it. The server has the last word on
// every write, and its refusal is shown in plain words.
//
// With no row it is only the button that adds one, for someone who may.

const HINT: Record<SubjectKind, string> = {
  component:
    "What this component is joined to: what manages or schedules it, what powers, hosts or connects it, and what counts on it in turn. What it relies on comes first. Record is the ID a managing component knows the other one by. Click a managed row to see what was reported, or to end it.",
  system:
    "What manages or schedules this system. Record is the ID it knows this system by, and Comes through is what it passes on. Click a row to see what it reported, or to end it.",
};

export default function RelationshipsPanel(props: {
  kind: SubjectKind;
  id: string;
  canUpdate: boolean;
  // A page keeps the open side panel in its address, a blade to itself.
  host: DetailHost;
  range?: TimeRange;
  // Whether to poll the relationships while there are none yet.
  live?: boolean;
  // Which list the card opens on: systems or components.
  list?: string;
}): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  // A page that manages nothing does not poll for it. The host may know better: its
  // unmatched records say a first one may be on its way.
  const [content, setContent] = createSignal(false);
  const relsQ = useRead(subjectRelationshipsQuery, () => [props.kind, props.id] as const, { refetchInterval: () => (props.live || content() ? LEAF_POLL_MS : false) });
  const isComponent = () => props.kind === "component";
  const depsQ = useRead(dependenciesQuery, () => isComponent() && ([props.id] as const), { refetchInterval: LEAF_POLL_MS });
  const rels = createMemo(() => (relsQ.data?.relationships ?? []).map((r) => panelRow(r, props.kind, props.id)));
  createEffect(() => rels().length > 0, (v) => { setContent(v); });

  const joined = createMemo(() => joinRows(props.kind, props.id, relsQ.data?.relationships, depsQ.data));
  const any = () => joined().length > 0;
  // The lists that name and place the other ends, and the view that has their health,
  // are read once there is something to show; the page reads them all itself.
  const need = () => any() && ([] as const);
  const systems = useRead(systemsQuery, need);
  const components = useRead(componentsQuery, need);
  const locations = useRead(locationsQuery, need);
  const view = useRead(fleetViewQuery, need);
  // The read the page's Collection polls: an endpoint's gate names what holds it.
  const reach = useRead(reachabilityQuery, () => isComponent() && any() && ([props.id] as const));
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const systemById = createMemo(() => byId(systems.data));
  const componentById = createMemo(() => byId(components.data));
  const locationById = createMemo(() => byId(locations.data));
  // Where a thing is, root first, the way the page's breadcrumb reads: the
  // locations from the top down, then the system a component is in.
  const whereChain = (other: { kind: string; id: string }): string[] => {
    const hit = (other.kind === "system" ? systemById() : componentById()).get(other.id);
    return hit ? wherePath(hit, other.kind as "system" | "component", systemById(), locationById()) : [];
  };
  const addressOf = (row: PanelRow) => whereChain(row.other).join(" ") || undefined;

  // A relationship names the other end by its label; a dependency only by its name.
  const componentLabel = (id: string, name: string) => entityLabel(componentById().get(id) ?? { name });
  const labelOf = (r: Joined) => (r.edge ? componentLabel(r.other.id, r.other.name) : entityLabel(r.other));
  const healthOf = (other: { kind: string; id: string }): string | undefined =>
    view.data && ((other.kind === "system" ? view.data.systems?.find((s) => s.id === other.id)?.health : dotHealth(view.data, other.id)) || undefined);

  // Each thing once, for the side panel, which holds every managed relationship with
  // it, and for the paths, which add a name where two things read alike.
  const ends = createMemo(() => groupByEnd(panelRows(relsQ.data?.relationships, props.kind, props.id, (r) => addressOf(r))));
  const endByKey = createMemo(() => new Map(ends().map((e) => [e.key, e])));
  // What tells two of them that read the same apart in a confirm; never an ID.
  const details = createMemo(() => endDetails(ends(), (r) => addressOf(r)));
  const thingKey = (other: { kind: string; id: string }) => `${other.kind}:${other.id}`;
  const wheres = createMemo(() => {
    const things = new Map(joined().map((r) => [thingKey(r.other), r]));
    return wherePaths([...things].map(([key, r]) => ({ key, label: labelOf(r), name: r.other.name, path: whereChain(r.other) })));
  });
  const rows = createMemo(() =>
    orderRows(joined().map((r): ListedRow => ({ ...r, label: labelOf(r), where: wheres().get(thingKey(r.other)) ?? "", health: healthOf(r.other) }))),
  );

  // Whether the caller may end a row's relationships: it may update this page,
  // or the row's other end.
  const mayEnd = (row: PanelRow) => {
    if (props.canUpdate) return true;
    const hit = (row.other.kind === "system" ? systemById() : componentById()).get(row.other.id);
    return !!hit && mayUpdateEnd(me.data, row.other.kind as DownstreamKind, hit.actions);
  };

  // This page, when the reader may approve what waits on its records.
  const service = createMemo(() => (isComponent() && props.canUpdate ? componentRef(components.data, props.id) : undefined));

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
  const notHeard = createMemo(() => rels().some((r) => r.side === "upstream" && r.rel.type === "manages" && r.rel.presence === "unknown"));
  // The last time it reported on anything, for the line that says it has gone quiet.
  const lastOfAll = createMemo(() =>
    rels()
      .filter((r) => r.side === "upstream")
      .map((r) => r.rel.last_reported_at ?? "")
      .reduce((a, b) => (Date.parse(b) > (Date.parse(a) || 0) ? b : a), ""),
  );

  // The mark a row wears is the worst of its relationships.
  const endFreshness = (end: PanelEnd): FreshnessState => worstFreshness(end.rows.map(freshness));
  const worstRow = (end: PanelEnd) => end.rows.find((r) => freshness(r) === endFreshness(end)) ?? end.rows[0]!;

  // The side panel a managed row opens, by "side:kind:id".
  const panel = createOpenPanel({
    host: props.host,
    mine: (k) => !isComponent() || !k.startsWith(UNMATCHED_KEY),
    known: (k) => !!endByKey().get(k) && !!dataEnd(endByKey().get(k)!),
    ready: () => !relsQ.isPending && !relsQ.error,
  });
  const openEnd = createMemo(() => {
    const k = panel.key();
    const end = k ? endByKey().get(k) : undefined;
    return end && dataEnd(end);
  });

  // What holds this component right now, and the holders further up a chain, which
  // are no row of its own.
  const holds = createMemo(() => upstreamHolds(reach.data));
  const further = createMemo(() => distantHolders(holds(), depsQ.data?.upstreams ?? []));
  const hidden = () => depsQ.data?.hidden ?? 0;

  // The form and the button that opens it give way to each other, so the focus goes
  // to the form's first field and comes back to the button when it closes.
  const [adding, setAdding] = createSignal(false);
  const canAdd = () => isComponent() && props.canUpdate;
  const addId = `add-relationship-${createUniqueId()}`;
  const AddButton = () => <div id={addId}><Button size="xs" icon={Plus} onClick={() => setAdding(true)}>Add relationship</Button></div>;
  const closeForm = () => {
    setAdding(false);
    setTimeout(() => document.getElementById(addId)?.querySelector("button")?.focus(), 0);
  };

  // The dependency a remove is asked of: the dialog is open while it is set, and a
  // refusal shows in the dialog, beside the button that asked.
  const [removing, setRemoving] = createSignal<Dependency | null>(null);
  const [removeRefusal, setRemoveRefusal] = createSignal<string | null>(null);
  async function remove(d: Dependency) {
    setBusy(true);
    setRemoveRefusal(null);
    try {
      await removeDependency(props.id, d.kind, d.upstream_id);
      setRemoving(null);
      await revalidated(dependenciesQuery.keyFor(props.id));
    } catch (e) {
      setRemoveRefusal(dependencyRefusal(e));
      if ((e as { status?: number } | null)?.status === 404) void revalidated(dependenciesQuery.keyFor(props.id));
    } finally {
      setBusy(false);
    }
  }
  const mayRemove = (r: ListedRow) => isComponent() && props.canUpdate && !!r.edge && r.relies;

  const [filter, setFilter] = createSignal("");
  const [limits, setLimits] = createSignal<Record<string, number>>({});
  const [sort, setSort] = createSignal<SortState>(null);
  const [tab, setTab] = createSignal(untrack(() => props.list) ?? "");
  const limitOf = (k: string) => limits()[k] ?? PAGE;
  // A short table has no search, so what was typed while it was long is let go.
  const searchable = () => rows().length >= SEARCH_FROM;
  const text = () => (searchable() ? filter() : "");
  const typing = (v: string) => {
    setFilter(v);
    setLimits({});
  };
  const ofKind = (kind: ListKind) => rows().filter((r) => (r.other.kind === "system" ? "systems" : "components") === kind);
  // A tab says how many rows its list has, whatever the search keeps, and is drawn
  // when it has any. The Overview's counts are the same ones.
  const tabs = createMemo(() => {
    const n = joinedCounts(rows());
    return LISTS.filter((l) => n[l.kind] > 0).map((l) => ({ value: l.kind as string, label: `${l.label} (${n[l.kind]})` }));
  });
  const activeTab = () => (tabs().some((t) => t.value === tab()) ? tab() : (tabs()[0]?.value ?? ""));

  // What a managed row says about its own panel to a screen reader.
  const endName = (end: PanelEnd) => `${endSentence(end)}: what it reports`;
  const NAME = "min-w-0 truncate rounded-field text-left font-medium focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60";
  // The name of a row: a managed one is a button that opens its panel, with the one
  // mark it wears when something is not fine. A link the driver's match made says so
  // on the name's tip, and one the match now disagrees with says what it finds
  // instead, under the name (#3760). A dependency's is a link to the other component.
  const nameCell = (r: ListedRow): JSX.Element => {
    const end = r.end;
    if (!end) {
      return (
        <span class="flex min-w-0 flex-col">
          <a href={withBase(relationshipsHref(r.other.kind, r.other.id))} class="font-medium hover:underline @3xl:whitespace-nowrap">{r.label}</a>
          <Under text={r.where} />
        </span>
      );
    }
    const open = (e: MouseEvent) => { e.stopPropagation(); panel.open(end.key); };
    const matched = end.rows.find((x) => x.rel.by === "match");
    const differs = end.rows.find((x) => x.rel.match?.differs_from_link);
    const state = endFreshness(end);
    return (
      <span class="flex min-w-0 flex-col">
        <span class="flex min-w-0 items-baseline gap-2">
          <Show when={endCarriesData(end)} fallback={<span class="font-medium">{r.label}</span>}>
            <Show
              when={matched}
              fallback={<button type="button" class={NAME} aria-label={endName(end)} aria-haspopup="dialog" onClick={open}>{r.label}</button>}
            >
              {(m) => <Tooltip content={matchTip(m().rel)} class={NAME} aria-label={endName(end)} aria-haspopup="dialog" onClick={open}>{r.label}</Tooltip>}
            </Show>
          </Show>
          <Freshness
            state={state}
            at={worstRow(end).rel.last_reported_at}
            since={worstRow(end).rel.missing_since}
            why={state === "late" ? `${r.label} has gone quiet, so this may be out of date.` : undefined}
            now={now()}
          />
        </span>
        <Under text={r.where} />
        <Show when={differs}>
          {(x) => <div data-testid="match-differs" class="whitespace-normal text-xs font-normal"><MatchFacts match={x().rel.match!} approvals={x().side === "upstream" ? service() : undefined} /></div>}
        </Show>
      </span>
    );
  };
  // How a row is joined, and what is wrong with it: the upstream that holds this
  // component, and a port its switch reports down or reports no link on.
  const joinedCell = (r: () => ListedRow): JSX.Element => {
    const port = () => r().edge?.port;
    const at = () => (r().relies ? r().label : "This component");
    // Where there is no room for both on one line, the outlet or port goes on a second.
    const words = () => (
      <>
        <span class="whitespace-nowrap">{r().verb}{r().on ? "," : ""}</span>
        <Show when={r().on}>{(on) => <> <span class="whitespace-nowrap">{on()}</span></>}</Show>
      </>
    );
    return (
      <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
        <Show when={r().hint} fallback={words()}>
          {(hint) => <Tooltip as="span" tabIndex={0} class="@3xl:whitespace-nowrap" content={hint()}>{words()}</Tooltip>}
        </Show>
        <Show when={r().edge && portDown(r().edge!)}>
          <Tooltip as="span" tabIndex={0} data-testid="dep-port-down" class="badge badge-error badge-sm badge-outline whitespace-nowrap" content={`${at()} reports port ${port()} down: no link, and no PoE through it. Whatever is plugged into it is dark until the port comes back.`}>
            port down
          </Tooltip>
        </Show>
        <Show when={!!port() && r().edge!.port_state === "unknown"}>
          <Tooltip as="span" tabIndex={0} data-testid="dep-port-unknown" class="badge badge-ghost badge-sm whitespace-nowrap text-muted" content={`${at()} reports no link for a port named ${port()}: it has not read its port table yet, or names its ports otherwise. Check the spelling against the port names its port table reads, or a port going down here will explain nothing.`}>
            no link reported
          </Tooltip>
        </Show>
        <Show when={!!r().edge && r().relies && holds().some((h) => h.id === r().other.id)}>
          <Tooltip as="span" tabIndex={0} data-testid="dep-holding" class="badge badge-error badge-sm badge-outline whitespace-nowrap" content="It does not answer, so this component's endpoints wait until it does.">holding this</Tooltip>
        </Show>
      </span>
    );
  };
  const tableColumns = (kind: ListKind): FlatColumn<ListedRow>[] => {
    const has = (f: (r: ListedRow) => unknown) => ofKind(kind).some((r) => !!f(r));
    const cols: (FlatColumn<ListedRow> | false)[] = [
      { key: "name", label: "Name", sortVal: (r) => r.label.toLowerCase(), cell: nameCell },
      has((r) => r.where) && {
        key: "location",
        label: "Location",
        sortVal: (r: ListedRow) => r.where.toLowerCase(),
        headClass: "@max-3xl:hidden",
        cellClass: "@max-3xl:hidden max-w-0 min-w-40 w-1/3",
        // The whole path; when it must be cut, the front goes, so the system stays in sight.
        cell: (r: ListedRow) => <Truncate start class="text-muted" text={r.where} />,
      },
      { key: "relationship", label: "Relationship", sortVal: (r: ListedRow) => joinedWords(r), cellAt: joinedCell },
      has((r) => r.record) && {
        key: "record",
        label: "Record",
        sortVal: (r: ListedRow) => r.record,
        cell: (r: ListedRow) => (
          <span class="flex flex-col">
            <span class="font-data text-xs whitespace-nowrap">{r.record}</span>
            <Under text={r.through} />
          </span>
        ),
      },
      has((r) => r.through) && { key: "through", label: "Comes through", headClass: "whitespace-nowrap @max-3xl:hidden", cellClass: "@max-3xl:hidden", sortVal: (r: ListedRow) => r.through, cell: (r: ListedRow) => <span class="text-xs text-base-content/70 whitespace-nowrap">{r.through}</span> },
      has((r) => r.health) && { key: "health", label: "Health", sortVal: (r: ListedRow) => WORST_FIRST.indexOf(r.health ?? ""), cell: (r: ListedRow) => <Show when={r.health}>{(h) => <HealthBadge health={h()} size="sm" />}</Show> },
    ];
    return cols.filter((c) => c !== false);
  };
  const sorted = (list: ListedRow[], cols: FlatColumn<ListedRow>[]) => {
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
  const removeCell = (r: () => ListedRow): JSX.Element => (
    <Show when={mayRemove(r())}>
      <Button square size="xs" icon={X} label={`Remove ${r().label} as ${r().edge!.kind} upstream`} title="Remove" disabled={busy()} onClick={(e) => { e.stopPropagation(); setRemoveRefusal(null); setRemoving(r().edge!); }} />
    </Show>
  );
  const table = (kind: ListKind): JSX.Element => {
    const cols = createMemo(() => tableColumns(kind));
    const list = createMemo(() => sorted(ofKind(kind).filter((r) => rowHas(r, text())), cols()));
    const removable = createMemo(() => ofKind(kind).some(mayRemove));
    const opens = (r: ListedRow) => !!r.end && endCarriesData(r.end);
    return (
      <Show when={list().length > 0} fallback={<p class="mt-2 text-xs text-muted">Nothing matches.</p>}>
        <div class="overflow-x-auto">
          <FlatTable
            label={LISTS.find((l) => l.kind === kind)!.label}
            columns={cols()}
            rows={list().slice(0, limitOf(kind))}
            rowKey={(r) => r.key}
            sort={sort()}
            onSort={onSort}
            rowClass={(r) => (opens(r) ? "cursor-pointer hover:bg-base-200/60" : "")}
            rowProps={(r) =>
              r.end
                ? { "data-testid": `relationship-${r.end.rows[0]!.rel.id}`, "data-panel-key": r.end.key }
                : { "data-testid": `${r.relies ? "dep-up" : "dep-down"}-${edgeKey(r.edge!)}` }}
            onRowClick={(r) => opens(r) && panel.open(r.end!.key)}
            trailingAt={removable() ? removeCell : undefined}
            trailingLabel="Remove"
          />
        </div>
        <ShowMore left={list().length - limitOf(kind)} onClick={() => setLimits({ ...limits(), [kind]: limitOf(kind) + PAGE })} />
      </Show>
    );
  };
  const tabBody = (v: string): JSX.Element => (v === "systems" || v === "components" ? table(v) : null);

  const failures = () => [
    ...(relsQ.error ? [{ what: "relationships", error: relsQ.error, retry: () => void refresh() }] : []),
    ...(depsQ.error ? [{ what: "dependencies", error: depsQ.error, retry: () => void revalidated(dependenciesQuery.keyFor(props.id)) }] : []),
  ];
  const quiet = () => (notHeard() ? lastOfAll() || "quiet" : "");
  const shown = () => any() || hidden() > 0 || failures().length > 0 || (canAdd() && adding());

  return (
    <Show when={shown()} fallback={<Show when={canAdd() && !relsQ.isPending && depsQ.data}><AddButton /></Show>}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          class="flex-wrap gap-y-2"
          label="Relationships"
          hint={HINT[props.kind]}
          right={
            <span class="flex flex-wrap items-center justify-end gap-2">
              <Show when={searchable()}>
                <CardSearch label="Search relationships" placeholder="name, location, relationship, record" value={filter()} onInput={typing} />
              </Show>
              <Show when={canAdd() && !adding()}><AddButton /></Show>
            </span>
          }
        />
        <For each={failures()} keyed={(f) => f.what}>
          {(f) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its {f().what}: {describeError(f().error)}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => f().retry()}>Retry</Button>
            </div>
          )}
        </For>
        <Show when={canAdd() && adding()}><AddRelationship component={props.id} onClose={closeForm} /></Show>
        <Show when={quiet()}>
          {(at) => (
            <p data-testid="service-quiet" class="mt-3 text-xs text-muted">
              This component has gone quiet, so what it manages may be out of date.
              <Show when={at() !== "quiet"}><Freshness class="ml-2" state="late" at={at()} now={now()} /></Show>
            </p>
          )}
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
          <p data-testid="dep-hidden" class="mt-2 text-xs text-muted">{any() ? "and " : ""}{hidden()} more you cannot see</p>
        </Show>
        <Show when={further().length > 0}>
          <p data-testid="dep-held-through" class="mt-2 text-xs text-base-content/70">
            Held through <For each={further()}>{(h, i) => <>{i() > 0 ? ", " : ""}<Show when={h.id} fallback={<>{h.name || "a deleted component"}</>}><a href={withBase(relationshipsHref("component", h.id))} class="underline">{componentLabel(h.id, h.name)}</a></Show></>}</For>, further up the chain.
          </p>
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
        <ConfirmDialog
          open={!!removing()}
          onClose={() => setRemoving(null)}
          title="Remove this dependency?"
          confirmLabel="Remove"
          confirmIcon={Trash}
          busy={busy()}
          error={removeRefusal()}
          onConfirm={() => { const d = removing(); if (d) void remove(d); }}
        >
          <Show when={removing()}>
            {(d) => (
              <p class="text-sm">
                <span class="font-semibold">{componentLabel(d().upstream_id, d().upstream)}</span> stops being a {d().kind} upstream of this
                component, so when it goes down it no longer {d().kind === "signal" ? "explains" : "holds"} this one.
              </p>
            )}
          </Show>
        </ConfirmDialog>
      </section>
    </Show>
  );
}

// In a side panel or on a phone the location goes under the name and what comes
// through under the record, so how the two are joined stays in sight.
const Under = (p: { text: string }) => (
  <Show when={p.text}><span data-testid="under" class="hidden min-w-40 text-xs font-normal text-muted @max-3xl:block">{p.text}</span></Show>
);

const LISTS = [
  { kind: "systems", label: "Systems" },
  { kind: "components", label: "Components" },
] as const;
type ListKind = (typeof LISTS)[number]["kind"];
// How Health sorts: what needs a person first.
const WORST_FIRST = ["outage", "degraded", "impacted", "unknown", "healthy", ""];
