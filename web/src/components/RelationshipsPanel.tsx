import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import AddRelationship from "./AddRelationship";
import { ChoicePicker, DecisionButtons, DecisionSaid, ItemNotes, Missing, ThingLink, movesFrom } from "./ApprovalPieces";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import HealthBadge from "./HealthBadge";
import { EndPanel } from "./RelatedPanel";
import MatchFacts from "./MatchFacts";
import PendingEvidence from "./PendingEvidence";
import Time from "./Time";
import UnmatchedRecordPanel from "./UnmatchedRecordPanel";
import { CardSearch, PAGE, SEARCH_FROM, ShowMore } from "./CardList";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import FlatTable, { type FlatColumn, type SortState } from "./FlatTable";
import ConfirmDialog from "./ui/ConfirmDialog";
import SegmentedControl from "./ui/SegmentedControl";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { Plus, RefreshCw, Trash, X } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError } from "../lib/format";
import { dotHealth, LEAF_POLL_MS } from "../lib/component_leaf";
import { APPROVALS_PREFIX, KIND_HINTS, approvalsOnQuery, choiceOf, decideApprovals, mayApprove, missingOnService, waitingCount, type Approval, type ApprovalResult } from "../lib/approvals";
import { createDecisions } from "../lib/decisions";
import type { GridFilter } from "../lib/grid_filter";
import { filterRows, gridRows, kindOptions, orderGrid, searchHas, stateOptions, type GridOption, type GridRow, type ShownRow } from "../lib/relationship_grid";
import { createLooseRecords } from "../lib/loose_records";
import { useMe } from "../lib/auth";
import { componentRef, componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { fleetViewQuery } from "../lib/fleet";
import { reachabilityQuery } from "../lib/reachability";
import { wherePath } from "../lib/system_name";
import { createOpenPanel } from "../lib/open_panel";
import type { DetailHost } from "../lib/tabstate";
import { confirmAction } from "../lib/confirm";
import { dependenciesQuery, acceptProposal, dismissProposal, distantHolders, edgeKey, portDown, proposalsQuery, refusalWords as dependencyRefusal, removeDependency, upstreamHolds, type Dependency } from "../lib/dependencies";
import { joinedWords } from "../lib/joined";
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

// RelationshipsPanel is the one grid of what a component or a system is joined to, or
// could be (#3633, #3739, #4036, Epic #3624). Every row is one thing:
//
//   - linked: what manages or schedules it, what it manages or schedules, and what it
//     needs or is needed for by power, host, path or signal. A dependency is a
//     relationship, so it is a row like any other.
//   - pending: a link a driver's match or discovery proposes, which waits for someone
//     to approve it. It is on the page of either end.
//   - unmatched: a record this component reports that is linked to nothing and waits
//     for nothing. Only someone who may update the component sees those.
//
// lib/relationship_grid makes the rows from the reads the API has them in. Two filters
// narrow the grid, by state and by kind, and one search goes over all of it. What waits
// comes first, then the links, what this page relies on ahead of the rest, then the
// unmatched. A column shows only when some row has something for it. In a side panel or
// on a phone the columns stack under two, so a row says what it links to with no
// scrolling.
//
// A pending row this person may decide has a box to pick it, and Approve and Reject are
// in the card's heading while something is picked. Only rows in view are ever picked or
// decided. A managed or scheduled row opens a side panel with what was reported, and End;
// an unmatched one opens its own, with Manage. A dependency this component has on another
// is removed on its row, after a confirm.
//
// A relationship whose other end the caller cannot read is not here at all, and
// nothing says it was left out. A dependency that needs this one and cannot be read
// is counted, never named, as the server sends it. The server has the last word on
// every write, and its refusal is shown in plain words.

const HINT: Record<SubjectKind, string> = {
  component:
    "What this component is joined to, and what could be. Pending is a link that waits for someone to approve it: it brings a record's values in and lets commands out, so deciding it takes edit and command rights on both components, or edit rights on the component and the system. Unmatched is a record this component reports that is linked to nothing. Record is the ID a managing component knows a thing by. Click a row for more.",
  system:
    "What manages or schedules this system, and what could. Pending is a link that waits for someone to approve it, which takes edit rights on this system and on the component. Record is the ID the component knows this system by. Click a row for more.",
};

export default function RelationshipsPanel(props: {
  kind: SubjectKind;
  id: string;
  canUpdate: boolean;
  // Whether the caller may update some component, which reading what waits takes.
  canDecide: boolean;
  // A page keeps the open side panel in its address, a blade to itself.
  host: DetailHost;
  range?: TimeRange;
  filter: GridFilter;
}): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  const isComponent = () => props.kind === "component";
  const seesUnmatched = () => isComponent() && props.canUpdate;
  // A page that manages nothing does not poll for it. One that does may report a new
  // thing, and one with only unmatched records may get its first link: either keeps
  // both reads polled.
  const [live, setLive] = createSignal(false);
  const poll = { refetchInterval: () => (live() ? LEAF_POLL_MS : false) as number | false };
  const relsQ = useRead(subjectRelationshipsQuery, () => [props.kind, props.id] as const, poll);
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => seesUnmatched() && ([props.id] as const), poll);
  const depsQ = useRead(dependenciesQuery, () => isComponent() && ([props.id] as const), { refetchInterval: LEAF_POLL_MS });
  // What waits; the page polls both, for the count on the tab.
  const approvalsQ = useRead(approvalsOnQuery, () => props.canDecide && ([props.kind, props.id] as const));
  const proposalsQ = useRead(proposalsQuery, () => isComponent() && ([props.id] as const));
  const waiting = () => (props.canDecide && approvalsQ.isPending ? undefined : (approvalsQ.data ?? []));
  const loose = createLooseRecords(() => (seesUnmatched() ? unmatchedQ.data && (unmatchedQ.data.records ?? []) : []), waiting);
  createEffect(() => (relsQ.data?.relationships ?? []).length + (unmatchedQ.data?.records ?? []).length > 0, (v) => { setLive(v); });
  // Nothing is drawn until every read has answered, so no row moves another.
  const reading = () =>
    relsQ.isPending || (isComponent() && (depsQ.isPending || proposalsQ.isPending)) || (props.canDecide && approvalsQ.isPending) || (seesUnmatched() && unmatchedQ.isPending);
  const rels = createMemo(() => (relsQ.data?.relationships ?? []).map((r) => panelRow(r, props.kind, props.id)));

  const grid = createMemo(() =>
    gridRows({
      kind: props.kind,
      id: props.id,
      relationships: relsQ.data?.relationships,
      dependencies: depsQ.data,
      approvals: approvalsQ.data,
      proposals: proposalsQ.data,
      unmatched: loose(),
    }),
  );
  const any = () => grid().length > 0;
  // The lists that name and place the other ends, and the view that has their health,
  // are read once there is something to show; the page reads them all itself.
  const need = () => any() && ([] as const);
  const systems = useRead(systemsQuery, need);
  const components = useRead(componentsQuery, need);
  const locations = useRead(locationsQuery, need);
  const fleet = useRead(fleetViewQuery, need);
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
  const named = (r: GridRow) => (!r.other ? "" : r.edge || r.proposal ? componentLabel(r.other.id, r.other.name) : entityLabel(r.other));
  const healthOf = (other: { kind: string; id: string }): string | undefined =>
    fleet.data && ((other.kind === "system" ? fleet.data.systems?.find((s) => s.id === other.id)?.health : dotHealth(fleet.data, other.id)) || undefined);

  // Each thing once, for the side panel, which holds every managed relationship with
  // it, and for the paths, which add a name where two things read alike.
  const ends = createMemo(() => groupByEnd(panelRows(relsQ.data?.relationships, props.kind, props.id, (r) => addressOf(r))));
  const endByKey = createMemo(() => new Map(ends().map((e) => [e.key, e])));
  // What tells two of them that read the same apart in a confirm; never an ID.
  const details = createMemo(() => endDetails(ends(), (r) => addressOf(r)));
  // Where each thing a row names is: the other end, and what an item that waits may
  // link to or is linked to now.
  const wheres = createMemo(() => {
    const things = new Map<string, { kind: string; id: string; name: string; label?: string }>();
    for (const r of grid()) {
      for (const t of [r.other && { ...r.other, label: named(r) }, ...(r.approval?.choices ?? []), r.approval && movesFrom(r.approval)]) if (t && !things.has(t.id)) things.set(t.id, t);
    }
    return wherePaths([...things.values()].map((t) => ({ key: t.id, label: entityLabel(t), name: t.name, path: whereChain(t) })));
  });
  const rows = createMemo(() =>
    orderGrid(
      grid().map((r): ShownRow => ({ ...r, label: named(r) || (r.unmatched ? (r.what ?? r.record) : ""), where: (r.other && wheres().get(r.other.id)) ?? "", health: r.other && healthOf(r.other) })),
    ),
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

  const refresh = () =>
    revalidated([subjectRelationshipsQuery.keyFor(props.kind, props.id), unmatchedRecordsQuery.keyFor(props.id), APPROVALS_PREFIX, dependenciesQuery.keyFor(props.id), proposalsQuery.keyFor(props.id)]);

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

  // The side panel a row opens: a linked row's by "side:kind:id", an unmatched one's by
  // its record.
  const unmatchedByKey = createMemo(() => new Map(rows().flatMap((r) => (r.unmatched ? [[r.key, r.unmatched] as const] : []))));
  const panel = createOpenPanel({
    host: props.host,
    known: (k) => unmatchedByKey().has(k) || (!!endByKey().get(k) && !!dataEnd(endByKey().get(k)!)),
    ready: () => !reading() && !relsQ.error && !unmatchedQ.error,
  });
  const openEnd = createMemo(() => {
    const k = panel.key();
    const end = k ? endByKey().get(k) : undefined;
    return end && dataEnd(end);
  });
  const openRecord = createMemo(() => (panel.key() ? unmatchedByKey().get(panel.key()!) : undefined));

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
  const mayRemove = (r: ShownRow) => isComponent() && props.canUpdate && !!r.edge && r.relies;

  const [text, setText] = createSignal("");
  const [limit, setLimit] = createSignal(PAGE);
  const [sort, setSort] = createSignal<SortState>(null);
  // A short grid has no search, so what was typed while it was long is let go.
  const searchable = () => rows().length >= SEARCH_FROM;
  const states = createMemo(() => stateOptions(rows(), props.filter.kind()));
  const kinds = createMemo(() => kindOptions(rows(), props.filter.state()));
  const at = (options: GridOption[], value: string) => (options.some((o) => o.value === value) ? value : "");
  const view = createMemo(() => filterRows(rows(), props.filter.state(), props.filter.kind()).filter((r) => searchHas(r, searchable() ? text() : "")));

  // Picking what waits, among the rows in view, and deciding it. A dependency that
  // discovery proposes is decided one at a time, by calls of its own.
  const decidable = (r: ShownRow) => (r.approval ? r.approval.can_approve && (!r.choice || mayApprove(r.approval, r.choice)) : !!r.proposal && props.canDecide);
  const itemId = (r: ShownRow) => r.approval?.id ?? r.proposal?.id ?? "";
  const d = createDecisions<ShownRow>({
    items: () => view().filter((r) => r.state === "pending"),
    id: itemId,
    mayPick: decidable,
    mayApprove: (r, chosen) => (r.approval ? mayApprove(r.approval, r.choice ?? chosen) : true),
    choiceOf: (r, chosen) => (r.approval ? choiceOf(r.approval, r.choice ?? chosen) : undefined),
    send: async (which, batch) => {
      const proposed = new Set((proposalsQ.data ?? []).map((p) => p.id));
      const matches = batch.filter((x) => !proposed.has(x.id));
      const out: ApprovalResult[] = matches.length > 0 ? await decideApprovals(which, matches) : [];
      for (const x of batch.filter((b) => proposed.has(b.id))) {
        try {
          await (which === "approve" ? acceptProposal(x.id) : dismissProposal(x.id));
          out.push({ id: x.id, outcome: which === "approve" ? "approved" : "rejected" });
        } catch (e) {
          out.push({ id: x.id, outcome: "refused", reason: dependencyRefusal(e) });
        }
      }
      return out;
    },
    decided: refresh,
  });
  // What the reader is missing on this component is said once, and not on each row.
  const missing = createMemo(() => missingOnService(rows().flatMap((r) => (r.approval && r.approval.upstream?.id === props.id ? [r.approval] : []))));

  // What a managed row says about its own panel to a screen reader.
  const endName = (end: PanelEnd) => `${endSentence(end)}: what it reports`;
  const NAME = "min-w-0 truncate rounded-field text-left font-medium focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60";
  // The name of a row: a managed one is a button that opens its panel, with the one
  // mark it wears when something is not fine. A link the driver's match made says so
  // on the name's tip, and one the match now disagrees with says what it finds
  // instead, under the name (#3760). A dependency's is a link to the other component.
  const nameCell = (r: ShownRow): JSX.Element => {
    const end = r.end;
    if (!end) {
      return (
        <span class="flex min-w-0 flex-col">
          <Show
            when={r.unmatched}
            fallback={
              <Show when={r.other}>
                {(o) => <a href={withBase(relationshipsHref(o().kind, o().id))} class="font-medium hover:underline" onClick={(e: MouseEvent) => e.stopPropagation()}>{r.label}</a>}
              </Show>
            }
          >
            {(u) => <button type="button" class={NAME} aria-label={`What is known of ${u().value}`} aria-haspopup="dialog" onClick={(e) => { e.stopPropagation(); panel.open(r.key); }}>{r.label}</button>}
          </Show>
          <Show when={r.approval}>{(a) => <Notes item={a()} row={r} />}</Show>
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
        <Show when={differs}>
          {(x) => <div data-testid="match-differs" class="whitespace-normal text-xs font-normal"><MatchFacts match={x().rel.match!} approvals={x().side === "upstream" ? service() : undefined} /></div>}
        </Show>
      </span>
    );
  };
  // What else approving an item means, under what it links to.
  const Notes = (p: { item: Approval; row: ShownRow }) => (
    <span class="flex flex-col text-xs font-normal">
      <ItemNotes item={p.item} wheres={wheres()} chosen={p.row.choice ?? d.chosen(p.row)} ofOne={p.item.upstream?.id === props.id} />
    </span>
  );
  // An ambiguous match has its choice to make in the Name, and names what fits it to
  // someone who may not decide it.
  const nameAt = (r: () => ShownRow): JSX.Element => (
    <Show when={!r().other && r().approval} fallback={<>{nameCell(r())}</>}>
      {(a) => (
        <span class="flex min-w-0 flex-col gap-0.5">
          <Show when={decidable(r())} fallback={<For each={a().choices ?? []}>{(c) => <span><ThingLink {...c} class="font-medium hover:underline" /></span>}</For>}>
            <ChoicePicker item={a()} wheres={wheres()} chosen={d.chosen(r())} onChoose={(c) => d.choose(r(), c)} />
          </Show>
          <Notes item={a()} row={r()} />
        </span>
      )}
    </Show>
  );
  // What state a row is in, and the facts behind it: what a match compared, and since
  // when it waits. A linked row says nothing.
  const stateFacts = (r: ShownRow): JSX.Element => (
    <span class={`text-xs text-muted ${INLINE}`}>
      <Show when={r.approval}>
        {(a) => (
          <>
            <span>{a().matched_on.field} <span class="whitespace-nowrap font-data">{a().matched_on.value}</span></span>
            <Show when={(a().matched_on.components ?? []).length > 0}>
              <span>on <For each={a().matched_on.components ?? []}>{(c, i) => <>{i() > 0 ? ", " : ""}<ThingLink {...c} /></>}</For></span>
            </Show>
            <Show when={a().kind === "ambiguous_match" && r.choice}><span>{a().more ? "one of many it fits" : `one of ${a().found} it fits`}</span></Show>
          </>
        )}
      </Show>
      <Show when={r.proposal}>{(p) => <PendingEvidence proposal={p()} />}</Show>
      <Show when={r.unmatched?.match}>{(m) => <MatchFacts match={m()} approvals={service()} class={INLINE} />}</Show>
    </span>
  );
  const stateCell = (r: ShownRow): JSX.Element => (
    <Show when={r.state !== "linked"}>
      <span class="flex flex-col items-start gap-0.5">
        <span class="flex items-center gap-1.5 whitespace-nowrap">
          <Show when={r.approval && KIND_HINTS[r.approval.kind]} fallback={<span class={STATE_BADGE[r.state]}>{r.state}</span>}>
            {(hint) => <Tooltip as="span" tabIndex={0} class={STATE_BADGE[r.state]} content={hint()}>{r.state}</Tooltip>}
          </Show>
          <Show when={r.approval?.proposed_at ?? r.proposal?.proposed_at}>{(at) => <Time class="text-xs text-muted" iso={at()} now={now()} />}</Show>
        </span>
        {stateFacts(r)}
      </span>
    </Show>
  );
  const recordCell = (r: ShownRow): JSX.Element => (
    <span class="flex flex-col">
      <span class="font-data text-xs @3xl:whitespace-nowrap @max-3xl:break-all">{r.record}</span>
      <Show when={r.approval && !r.other && r.what}><span class="text-xs text-muted">{r.what}</span></Show>
      <Show when={r.approval?.replaces}>{(old) => <span class="text-xs text-muted">replaces <span class="font-data">{old()}</span></span>}</Show>
    </span>
  );
  // How a row is joined, and what is wrong with it: the upstream that holds this
  // component, and a port its switch reports down or reports no link on.
  const joinedCell = (r: () => ShownRow): JSX.Element => {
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
        <Show when={!!r().edge && r().relies && holds().some((h) => h.id === r().other?.id)}>
          <Tooltip as="span" tabIndex={0} data-testid="dep-holding" class="badge badge-error badge-sm badge-outline whitespace-nowrap" content="It does not answer, so this component's endpoints wait until it does.">holding this</Tooltip>
        </Show>
      </span>
    );
  };
  const has = (f: (r: ShownRow) => unknown) => view().some((r) => !!f(r));
  const picks = () => has(decidable);
  const columns = createMemo((): FlatColumn<ShownRow>[] => {
    const cols: (FlatColumn<ShownRow> | false)[] = [
      picks() && {
        key: "pick",
        label: "Pick",
        headClass: "w-8",
        cellClass: "@max-3xl:[grid-row:1/4]",
        head: () => <input type="checkbox" class="checkbox checkbox-sm" aria-label="Pick every pending row" checked={d.allPicked()} onChange={d.toggleAll} />,
        cell: (r: ShownRow) => (
          <Show when={r.state === "pending"}>
            <input type="checkbox" class="checkbox checkbox-sm" data-testid="approval-pick" aria-label={`Pick ${r.record || r.label}`} checked={d.picked(r)} disabled={!decidable(r)} onClick={(e) => e.stopPropagation()} onChange={() => d.toggle(r)} />
          </Show>
        ),
      },
      { key: "name", label: "Name", headClass: has((r) => !r.other && r.approval) ? "min-w-52" : "", cellClass: `${AT_NAME} @max-3xl:row-start-1`, sortVal: (r) => r.label.toLowerCase(), cellAt: nameAt },
      has((r) => r.where) && {
        key: "location",
        label: "Location",
        sortVal: (r: ShownRow) => r.where.toLowerCase(),
        headClass: "@max-3xl:hidden",
        cellClass: `${AT_NAME} @max-3xl:row-start-2 @3xl:w-1/4 @3xl:min-w-40 @3xl:max-w-0`,
        // The whole path; when it must be cut, the front goes, so the system stays in sight.
        cell: (r: ShownRow) => <Show when={r.where}><Truncate start class="text-muted" text={r.where} /></Show>,
      },
      has((r) => r.verb) && { key: "relationship", label: "Relationship", headClass: "@max-md:hidden", cellClass: `${AT_JOINED} @max-3xl:row-start-1 @max-md:row-start-3`, sortVal: (r: ShownRow) => joinedWords(r), cellAt: joinedCell },
      has((r) => r.record) && { key: "record", label: "Record", headClass: "@max-3xl:hidden", cellClass: `${AT_JOINED} @max-3xl:row-start-2 @max-md:row-start-4`, sortVal: (r: ShownRow) => r.record, cell: recordCell },
      has((r) => r.state !== "linked") && { key: "state", label: "State", headClass: "@max-3xl:hidden", cellClass: `${AT_JOINED} @max-3xl:row-start-3 @max-md:row-start-5`, sortVal: (r: ShownRow) => STATE_ORDER.indexOf(r.state), cell: stateCell },
      has((r) => r.health) && { key: "health", label: "Health", headClass: AT_HEALTH, cellClass: `${AT_HEALTH} @max-3xl:row-start-1`, sortVal: (r: ShownRow) => WORST_FIRST.indexOf(r.health ?? ""), cell: (r: ShownRow) => <Show when={r.health}>{(h) => <HealthBadge health={h()} size="sm" />}</Show> },
    ];
    return cols.filter((c) => c !== false);
  });
  const sorted = (list: ShownRow[]) => {
    const by = sort() && columns().find((c) => c.key === sort()!.key)?.sortVal;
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
  const removeCell = (r: () => ShownRow): JSX.Element => (
    <Show when={mayRemove(r())}>
      <Button square size="xs" icon={X} label={`Remove ${r().label} as ${r().edge!.kind} upstream`} title="Remove" disabled={busy()} onClick={(e) => { e.stopPropagation(); setRemoveRefusal(null); setRemoving(r().edge!); }} />
    </Show>
  );
  const opens = (r: ShownRow) => !!r.unmatched || (!!r.end && endCarriesData(r.end));
  const rowName = (r: ShownRow) =>
    r.end
      ? `relationship-${r.end.rows[0]!.rel.id}`
      : r.edge
        ? `${r.relies ? "dep-up" : "dep-down"}-${edgeKey(r.edge)}`
        : r.approval
          ? `approval-${r.approval.kind}-${r.record}`
          : r.proposal
            ? `dep-proposal-${r.proposal.id}`
            : `unmatched-${r.unmatched!.key}-${r.unmatched!.value}`;
  const table = (): JSX.Element => {
    const list = createMemo(() => sorted(view()));
    return (
      <Show when={list().length > 0} fallback={<p class="mt-2 text-xs text-muted">Nothing matches.</p>}>
        <div class="@3xl:overflow-x-auto" style={placement()}>
          <FlatTable
            label="Relationships"
            class={ROWS}
            columns={columns()}
            rows={list().slice(0, limit())}
            rowKey={(r) => r.key}
            sort={sort()}
            onSort={onSort}
            rowClass={(r) => (opens(r) ? "cursor-pointer hover:bg-base-200/60" : "")}
            rowProps={(r) => ({ "data-testid": rowName(r), "data-state": r.state, "data-panel-key": r.end?.key ?? (r.unmatched && r.key) })}
            onRowClick={(r) => opens(r) && panel.open(r.end?.key ?? r.key)}
            trailingAt={has(mayRemove) ? removeCell : undefined}
            trailingLabel="Remove"
            trailingClass="w-10 min-w-10 px-1 text-right @max-3xl:row-start-1 @max-3xl:[grid-column:-2/-1]"
          />
        </div>
        <ShowMore left={list().length - limit()} onClick={() => setLimit(limit() + PAGE)} />
      </Show>
    );
  };
  // Where the cells go in a narrow row, by the columns there are.
  const placement = () => {
    const at = picks() ? 2 : 1;
    const ends = [...(has((r) => r.health) ? ["5.25rem"] : []), ...(has(mayRemove) ? ["1.75rem"] : [])];
    const cols = (middle: string) => [...(picks() ? ["1.5rem"] : []), middle, ...ends].join(" ");
    return { "--at-name": `${at}`, "--at-joined": `${at + 1}`, "--at-health": has(mayRemove) ? "-3" : "-2", "--phone": cols("minmax(0,1fr)"), "--panel": cols("minmax(0,1fr) minmax(0,1fr)") };
  };
  const segments = (options: GridOption[]) => options.map((o) => ({ value: o.value, label: <>{o.label} <span class="ml-1 font-data tabular-nums text-faint">{waitingCount(o.count)}</span></> }));
  const narrow = (f: { state?: string; kind?: string }) => {
    setLimit(PAGE);
    props.filter.set(f);
  };

  const failures = () => [
    ...(relsQ.error ? [{ what: "relationships", error: relsQ.error, retry: () => void refresh() }] : []),
    ...(approvalsQ.error ? [{ what: "pending links", error: approvalsQ.error, retry: () => void refresh() }] : []),
    ...(proposalsQ.error ? [{ what: "proposed dependencies", error: proposalsQ.error, retry: () => void refresh() }] : []),
    ...(unmatchedQ.error ? [{ what: "unmatched records", error: unmatchedQ.error, retry: () => void refresh() }] : []),
    ...(depsQ.error ? [{ what: "dependencies", error: depsQ.error, retry: () => void revalidated(dependenciesQuery.keyFor(props.id)) }] : []),
  ];
  const quiet = () => (notHeard() ? lastOfAll() || "quiet" : "");
  const shown = () => any() || !!d.said() || hidden() > 0 || failures().length > 0 || (canAdd() && adding());

  return (
    <Show when={!reading()}>
    <Show when={shown()} fallback={<div class="flex flex-col items-start gap-3"><p class="text-sm text-muted">No relationships.</p><Show when={canAdd()}><AddButton /></Show></div>}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          class="flex-wrap gap-y-2"
          label="Relationships"
          hint={HINT[props.kind]}
          right={
            <span class="flex flex-wrap items-center justify-end gap-2">
              <Show when={searchable()}>
                <CardSearch label="Search relationships" placeholder="name, location, relationship, record" value={text()} onInput={(v) => { setText(v); setLimit(PAGE); }} />
              </Show>
              <Show when={d.selected().length > 0 || d.busy()} fallback={<Show when={canAdd() && !adding()}><AddButton /></Show>}>
                <span data-testid="approvals-count" class="font-data text-xs tabular-nums text-muted">{d.selected().length} picked</span>
                <DecisionButtons of={d} />
              </Show>
            </span>
          }
        />
        <Show when={states().length > 0 || kinds().length > 0}>
          <div data-testid="grid-filters" class="mt-3 flex flex-wrap gap-2">
            <Show when={states().length > 0}>
              <SegmentedControl label="State" options={segments(states())} value={at(states(), props.filter.state())} onChange={(v) => narrow({ state: v })} class={SEGMENTS} data-testid="grid-state" />
            </Show>
            <Show when={kinds().length > 0}>
              <SegmentedControl label="Kind" options={segments(kinds())} value={at(kinds(), props.filter.kind())} onChange={(v) => narrow({ kind: v })} class={SEGMENTS} data-testid="grid-kind" />
            </Show>
          </div>
        </Show>
        <DecisionSaid of={d} class="mt-3" />
        <Show when={missing()}>{(m) => <p class="mt-3 text-xs" data-testid="approvals-missing"><Missing line={m()} /></p>}</Show>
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
        <Show when={rows().some((r) => r.unmatched?.match?.outcome === "no_location")}>
          <p class="mt-3 text-xs text-warning">This component has no location, so none of its records can match. Give it one, or give one to the component it is inside.</p>
        </Show>
        <Show when={any()}><div class="mt-2">{table()}</div></Show>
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
        <Show when={openRecord()}>
          {(u) => <UnmatchedRecordPanel component={props.id} record={u()} now={now()} closing={panel.closing()} onClose={panel.close} onLinked={refresh} />}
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
    </Show>
  );
}

// In a side panel or on a phone each row of the table is a small grid of its own, so
// what a row links to, how, and what it waits for are all in sight with no scrolling:
// two stacks beside the box and the health in a panel, one stack on a phone.
const ROWS =
  "@3xl:[&_:is(td,th)]:px-2 @max-3xl:block @max-3xl:[&>*]:block @max-3xl:[&_tr]:grid @max-3xl:[&_tr]:gap-x-3 @max-3xl:[&_tr]:gap-y-0.5 @max-3xl:[&_tr]:px-1 @max-3xl:[&_tr]:py-2.5 @max-3xl:[&_:is(td,th)]:w-auto @max-3xl:[&_:is(td,th)]:min-w-0 @max-3xl:[&_tr]:items-start @max-3xl:[&_tr]:border-b @max-3xl:[&_tr]:border-base-300 @max-3xl:[&_:is(td,th)]:border-0 @max-3xl:[&_:is(td,th)]:p-0 @max-3xl:[&_tr]:grid-cols-[var(--panel)] @max-md:[&_tr]:grid-cols-[var(--phone)]";
const AT_NAME = "@max-3xl:[grid-column:var(--at-name)]";
const AT_JOINED = "@max-3xl:[grid-column:var(--at-joined)] @max-md:[grid-column:var(--at-name)]";
const AT_HEALTH = "@max-3xl:[grid-column:var(--at-health)]";
const SEGMENTS = "inline-flex max-w-full @max-md:[&_.tab]:px-1.5 @max-md:[&_.tab]:text-xs";
// Facts on one line, a dot between them, that wrap where there is no room.
const INLINE = "flex flex-row flex-wrap gap-x-1.5 [&>*+*]:before:mr-1.5 [&>*+*]:before:content-['·']";
const STATE_ORDER = ["pending", "linked", "unmatched"];
const STATE_BADGE = { linked: "", pending: "badge badge-sm badge-soft badge-warning", unmatched: "badge badge-sm badge-ghost" };
// How Health sorts: what needs a person first.
const WORST_FIRST = ["outage", "degraded", "impacted", "unknown", "healthy", ""];
