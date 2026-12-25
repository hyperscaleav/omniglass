import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, useReads, revalidated } from "../lib/read";
import AddRelationship from "./AddRelationship";
import { DecisionSaid, Missing, movesFrom } from "./ApprovalPieces";
import Button from "./Button";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel } from "./RelatedPanel";
import UnmatchedRecordPanel from "./UnmatchedRecordPanel";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import PendingPanel from "./PendingPanel";
import { FILTER_KEYS, FlatLayout, GroupedLayout, TreeLayout, type ListCtx } from "./RelationshipRows";
import { buildPredicate, type Chip } from "../lib/predicate";
import { productsQuery } from "../lib/products";
import { componentTypesQuery, resolveComponentTypeIcon } from "../lib/component_types";
import { componentHealthQuery } from "../lib/health";
import ConfirmDialog from "./ui/ConfirmDialog";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { Plus, RefreshCw, Trash } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError } from "../lib/format";
import { dotHealth, LEAF_POLL_MS } from "../lib/component_leaf";
import { APPROVALS_PREFIX, approvalsOnQuery, choiceOf, decideApprovals, mayApprove, missingOnService, type ApprovalResult } from "../lib/approvals";
import { createDecisions } from "../lib/decisions";
import type { GridFilter } from "../lib/grid_filter";
import { gridRows, orderGrid, searchHas, type GridRow, type ShownRow } from "../lib/relationship_grid";
import { createLooseRecords } from "../lib/loose_records";
import { useMe } from "../lib/auth";
import { componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { fleetViewQuery } from "../lib/fleet";
import { reachabilityQuery } from "../lib/reachability";
import { wherePath } from "../lib/system_name";
import { createOpenPanel } from "../lib/open_panel";
import type { DetailHost } from "../lib/tabstate";
import { confirmAction } from "../lib/confirm";
import { dependenciesQuery, acceptProposal, dismissProposal, distantHolders, portDown, proposalsQuery, refusalWords as dependencyRefusal, removeDependency, upstreamHolds, type Dependency } from "../lib/dependencies";
import {
  dataEnd,
  endCarriesData,
  endDetails,
  endKey,
  groupByEnd,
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
    fleet.data && ((other.kind === "system" ? fleet.data.systems?.find((s) => s.id === other.id)?.health : (dotHealth(fleet.data, other.id) ?? ownHealth().get(other.id))) || undefined);
  // The fleet view has no health for a component in no system, such as a platform, so
  // the prototype reads each one's own.
  const systemless = createMemo(
    () => (fleet.data ? [...new Set(grid().filter((r) => r.other && r.other.kind !== "system" && dotHealth(fleet.data!, r.other.id) === null).map((r) => r.other!.id))].slice(0, 10) : []),
    { equals: (a, b) => a.join() === b.join() },
  );
  const healthReads = useReads(componentHealthQuery, () => systemless().map((x) => [x] as const), { retry: false });
  const ownHealth = createMemo(() => new Map(systemless().map((x, i) => [x, healthReads()[i]?.data?.health] as const)));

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
  const pendingByKey = createMemo(() => new Map(rows().flatMap((r) => (r.state === "pending" ? [[r.key, r] as const] : []))));
  const unmatchedByKey = createMemo(() => new Map(rows().flatMap((r) => (r.unmatched ? [[r.key, r.unmatched] as const] : []))));
  const panel = createOpenPanel({
    host: props.host,
    known: (k) => pendingByKey().has(k) || unmatchedByKey().has(k) || (!!endByKey().get(k) && !!dataEnd(endByKey().get(k)!)),
    ready: () => !reading() && !relsQ.error && !unmatchedQ.error,
  });
  const openEnd = createMemo(() => {
    const k = panel.key();
    const end = k ? endByKey().get(k) : undefined;
    return end && dataEnd(end);
  });
  const openRecord = createMemo(() => (panel.key() ? unmatchedByKey().get(panel.key()!) : undefined));

  const openPending = createMemo(() => (panel.key() ? pendingByKey().get(panel.key()!) : undefined));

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

  // What narrows the list: the chips and what is being typed (A and C), or a search and
  // a kind (B). A count on the Overview opens it already narrowed.
  const [chips, setChips] = createSignal<Chip[]>([
    ...(props.filter.state() ? [{ key: "status", op: "eq" as const, values: [props.filter.state()] }] : []),
    ...(props.filter.kind() ? [{ key: "kind", op: "eq" as const, values: [props.filter.kind()] }] : []),
  ]);
  const [draft, setDraft] = createSignal<Chip | null>(null);
  const [text, setText] = createSignal("");
  const [kind, setKind] = createSignal("");
  const filtering = () => chips().length > 0 || !!draft() || !!text() || !!kind();
  const view = createMemo(() => {
    const keep = buildPredicate(FILTER_KEYS, draft() ? [...chips(), draft()!] : chips());
    return rows().filter((r) => keep(r) && searchHas(r, text()) && (!kind() || r.kind === kind()));
  });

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

  // The one mark a linked row wears when something is not fine, beside its name.
  const markOf = (r: ShownRow): JSX.Element => (
    <Show when={r.end && endFreshness(r.end) !== "fresh" && r.end}>
      {(end) => <Freshness state={endFreshness(end())} at={worstRow(end()).rel.last_reported_at} since={worstRow(end()).rel.missing_since} why={endFreshness(end()) === "late" ? `${r.label} has gone quiet, so this may be out of date.` : undefined} now={now()} />}
    </Show>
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
      <span class="flex min-w-0 items-center gap-x-2">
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
  const products = useRead(productsQuery, need);
  const types = useRead(componentTypesQuery, need);
  const productByName = createMemo(() => new Map((products.data ?? []).map((p) => [p.name, p] as const)));
  const typeByName = createMemo(() => new Map((types.data ?? []).map((t) => [t.name, t] as const)));
  const iconOf = (r: ShownRow) => (r.other ? resolveComponentTypeIcon(productByName().get(componentById().get(r.other.id)?.product ?? "")?.component_type, typeByName()) : "box");
  const opens = (r: ShownRow) => r.state !== "linked" || (!!r.end && endCarriesData(r.end));
  const ctx: ListCtx = {
    rows,
    view,
    chips,
    setChips: (c) => { setChips(c); },
    setDraft: (c) => { setDraft(c); },
    filtering,
    text,
    setText: (t) => { setText(t); },
    kind,
    setKind: (k) => { setKind(k); },
    d,
    decidable,
    icon: iconOf,
    opens,
    open: (r) => panel.open(r.end?.key ?? r.key),
    joined: joinedCell,
    mark: markOf,
    add: () => <Show when={canAdd() && !adding()}><AddButton /></Show>,
    mayRemove,
    onRemove: (r) => { setRemoveRefusal(null); setRemoving(r.edge!); },
    wheres,
    systemOf: (r) => {
      const s = r.other && systemById().get(componentById().get(r.other.id)?.system_id ?? "");
      return s ? { id: s.id, label: entityLabel(s), where: wherePath(s, "system", systemById(), locationById()).join(" / ") } : undefined;
    },
    now,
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

  const NOTE = "px-4 pt-2 text-xs";
  return (
    <Show when={!reading()}>
    <Show when={shown()} fallback={<div class="flex flex-col items-start gap-3 p-4"><p class="text-sm text-muted">No relationships.</p><Show when={canAdd()}><AddButton /></Show></div>}>
      <section data-testid="relationships" class="text-sm">
        <Show when={any()} fallback={<div class="px-4 pt-3">{ctx.add()}</div>}>
          <Show when={layout() === "a"}><FlatLayout ctx={ctx} /></Show>
          <Show when={layout() === "b"}><GroupedLayout ctx={ctx} /></Show>
          <Show when={layout() === "c"}><TreeLayout ctx={ctx} /></Show>
        </Show>
        <DecisionSaid of={d} class="mx-4 my-2 py-2" />
        <Show when={missing()}>{(m) => <p class={NOTE} data-testid="approvals-missing"><Missing line={m()} /></p>}</Show>
        <For each={failures()} keyed={(f) => f.what}>
          {(f) => (
            <div role="alert" class="mx-4 mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its {f().what}: {describeError(f().error)}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => f().retry()}>Retry</Button>
            </div>
          )}
        </For>
        <Show when={canAdd() && adding()}><div class="px-4"><AddRelationship component={props.id} onClose={closeForm} /></div></Show>
        <Show when={quiet()}>
          {(at) => (
            <p data-testid="service-quiet" class={`${NOTE} text-muted`}>
              This component has gone quiet, so what it manages may be out of date.
              <Show when={at() !== "quiet"}><Freshness class="ml-2" state="late" at={at()} now={now()} /></Show>
            </p>
          )}
        </Show>
        <Show when={rows().some((r) => r.unmatched?.match?.outcome === "no_location")}>
          <p class={`${NOTE} text-warning`}>This component has no location, so none of its records can match. Give it one, or give one to the component it is inside.</p>
        </Show>
        <Show when={hidden() > 0}><p data-testid="dep-hidden" class={`${NOTE} pb-3 text-muted`}>{any() ? "and " : ""}{hidden()} more you cannot see</p></Show>
        <Show when={further().length > 0}>
          <p data-testid="dep-held-through" class={`${NOTE} text-base-content/70`}>
            Held through <For each={further()}>{(h, i) => <>{i() > 0 ? ", " : ""}<Show when={h.id} fallback={<>{h.name || "a deleted component"}</>}><a href={withBase(relationshipsHref("component", h.id))} class="underline">{componentLabel(h.id, h.name)}</a></Show></>}</For>, further up the chain.
          </p>
        </Show>
        <Show when={openPending()}>
          {(r) => <PendingPanel row={r()} ofOne={r().approval?.upstream?.id === props.id} d={d} decidable={decidable(r())} wheres={wheres()} now={now()} closing={panel.closing()} onClose={panel.close} />}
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

// Which prototype is drawn. Each has a branch of its own; ?layout= shows another while
// they are compared.
const layout = () => new URLSearchParams(window.location.search).get("layout") ?? localStorage.getItem("og-relationships-layout") ?? "c";
