import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import { Dynamic, type JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import AddRelationship from "./AddRelationship";
import { DecisionSaid, Missing, movesFrom } from "./ApprovalPieces";
import Button from "./Button";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel } from "./RelatedPanel";
import UnmatchedRecordPanel from "./UnmatchedRecordPanel";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import PendingPanel from "./PendingPanel";
import RelationshipTree from "./RelationshipTree";
import ConnectionPanel from "./ConnectionPanel";
import SubjectIcon from "./SubjectIcon";
import { buildPredicate, type Chip } from "../lib/predicate";
import { productsQuery } from "../lib/products";
import { componentTypesQuery, resolveComponentTypeIcon } from "../lib/component_types";
import ConfirmDialog from "./ui/ConfirmDialog";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { Plus, RefreshCw, Trash, resolveIcon } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, listOf } from "../lib/format";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { APPROVALS_PREFIX, approvalsOnQuery, choiceOf, decideApprovals, mayApprove, missingOnService, type ApprovalResult } from "../lib/approvals";
import { createDecisions } from "../lib/decisions";
import { endingWords, joinedSentence } from "../lib/joined";
import type { RelationshipFilter } from "../lib/relationship_filter";
import { FILTER_KEYS, gridRows, orderShown, type GridRow, type ShownRow, type TreeSystem } from "../lib/relationship_tree";
import { createLooseRecords } from "../lib/loose_records";
import { nearestFinder } from "../lib/relationship_location";
import { can, canFleet, useMe } from "../lib/auth";
import { componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { fleetViewQuery } from "../lib/fleet";
import { withoutPlatform } from "../lib/outline";
import { componentHealthsQuery } from "../lib/health";
import { reachabilityQuery } from "../lib/reachability";
import { wherePath } from "../lib/system_name";
import { createOpenPanel } from "../lib/open_panel";
import type { DetailHost } from "../lib/tabstate";
import { confirmAction } from "../lib/confirm";
import { dependenciesQuery, acceptProposal, dismissProposal, distantHolders, isHeldBy, portDown, proposalsQuery, refusalWords as dependencyRefusal, removeDependency, upstreamHolds, type Dependency } from "../lib/dependencies";
import {
  carriesData,
  dataEnd,
  endCarriesData,
  endDetails,
  endKey,
  groupByEnd,
  otherLabel,
  panelRow,
  panelRows,
  relationshipsHref,
  relationshipsPollMs,
  sentence,
  subjectRelationshipsQuery,
  wherePaths,
  worstFreshness,
  type PanelEnd,
  type PanelRow,
  type SubjectKind,
} from "../lib/relationships";
import { endRelationship, mayUpdateEnd, refusalWords, unmatchedRecordsQuery, type DownstreamKind } from "../lib/service_records";

// RelationshipsPanel is what a component's or a system's Relationships tab shows (#3633,
// #3739, #4036, Epic #3624): one tree of everything it is joined to, or could be. Every
// row is one thing:
//
//   - linked: what manages or schedules it, what it manages or schedules, what it is
//     connected to, and what hosts it.
//   - pending: a link a driver's match or discovery proposes, until someone approves it.
//     It is on the page of either end.
//   - unmatched: a record this component reports that is linked to nothing and is not
//     pending. Only someone who may update the component sees those.
//
// lib/relationship_tree makes the rows from the reads the API has them in, and
// RelationshipTree draws them. This component reads, writes, and holds the side panel a
// row opens: what a managing component reported, and End; a connection, and End; what
// is pending, and the decision; an unmatched record, and Manage.
//
// A relationship whose other end the caller cannot read is not here at all, and
// nothing says it was left out. What feeds this component is the exception: it is named,
// with its port, and has no page to open. The server has the last word on
// every write, and its refusal is shown in plain words.

const HINT: Record<SubjectKind, string> = {
  component:
    "What this component is linked to, and what it could be. A system holds the components of it that are linked here, and counts only those. Pending waits for someone to approve it. Unmatched is a record linked to nothing. Connection is how the two are joined: an arrow points right when this one feeds the other and left when the other feeds this one, and a bolt is a port that gives power. A location under a name means it is somewhere else. Record is the ID a managing component knows a thing by.",
  system:
    "What manages or schedules this system, and what could. Pending waits for someone to approve it. Record is the ID the component knows this system by.",
};

export default function RelationshipsPanel(props: {
  kind: SubjectKind;
  id: string;
  canUpdate: boolean;
  // Whether the caller may update some component, which reading what is pending takes.
  canDecide: boolean;
  // A page keeps the open side panel in its address, a blade to itself.
  host: DetailHost;
  range?: TimeRange;
  filter: RelationshipFilter;
}): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  const isComponent = () => props.kind === "component";
  const seesUnmatched = () => isComponent() && props.canUpdate;
  // A system that nothing manages does not poll for it, and a component that reports no
  // records does not poll for those. A component's own list is always polled: a port on it
  // can go down, and a cable can be recorded from the other end.
  const [live, setLive] = createSignal(false);
  const poll = { refetchInterval: () => (live() ? LEAF_POLL_MS : false) as number | false };
  const relsQ = useRead(subjectRelationshipsQuery, () => [props.kind, props.id] as const, {
    refetchInterval: (data) => (isComponent() || live() ? relationshipsPollMs((data?.relationships ?? []).length) : false),
  });
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => seesUnmatched() && ([props.id] as const), poll);
  const depsQ = useRead(dependenciesQuery, () => isComponent() && ([props.id] as const), { refetchInterval: LEAF_POLL_MS });
  // What is pending, which the page reads too, for the count on the tab. While this tab is
  // open it is this one that polls.
  const approvalsQ = useRead(approvalsOnQuery, () => props.canDecide && ([props.kind, props.id] as const), { refetchInterval: LEAF_POLL_MS });
  const proposalsQ = useRead(proposalsQuery, () => isComponent() && ([props.id] as const), { refetchInterval: LEAF_POLL_MS });
  const undecided = () => (props.canDecide && approvalsQ.isPending ? undefined : (approvalsQ.data ?? []));
  const loose = createLooseRecords(() => (seesUnmatched() ? unmatchedQ.data && (unmatchedQ.data.records ?? []) : []), undecided);
  createEffect(() => (relsQ.data?.relationships ?? []).length + (unmatchedQ.data?.records ?? []).length > 0, (v) => { setLive(v); });
  // Nothing is drawn until every read has answered, so no row moves another.
  const reading = () =>
    relsQ.isPending || (isComponent() && (depsQ.isPending || proposalsQ.isPending)) || (props.canDecide && approvalsQ.isPending) || (seesUnmatched() && unmatchedQ.isPending);
  const rels = createMemo(() => (relsQ.data?.relationships ?? []).map((r) => panelRow(r, props.kind, props.id)));

  // The rows by what they are read from, so a poll of one works out only its own. The
  // small reads mostly answer the same again, which is no change at all: on a platform
  // with thousands of links the linked rows are the work.
  const same = { equals: (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b) };
  const of = () => ({ kind: props.kind, id: props.id });
  const dependencies = createMemo(() => depsQ.data, same);
  const approvals = createMemo(() => approvalsQ.data, same);
  const proposals = createMemo(() => proposalsQ.data, same);
  const linked = createMemo(() => gridRows({ ...of(), relationships: relsQ.data?.relationships, dependencies: dependencies() }));
  const pending = createMemo(() => gridRows({ ...of(), approvals: approvals(), proposals: proposals() }));
  const unmatched = createMemo(() => gridRows({ ...of(), unmatched: loose() }));
  const any = () => linked().length + pending().length + unmatched().length > 0;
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

  // A relationship names the other end by its label; a host link or a proposal only by its name.
  const componentLabel = (id: string, name: string) => entityLabel(componentById().get(id) ?? { name });
  const named = (r: GridRow) => (!r.other ? "" : r.edge || r.proposal ? componentLabel(r.other.id, r.other.name) : entityLabel(r.other));
  // The health of each thing, from the one read of the fleet: a system's own, or a dot's.
  // A component in no system there, such as a platform, has none in it, so those shown
  // here are asked for by name, all at once. One the reader may not read is in neither.
  const drawn = createMemo(() => new Map((fleet.data?.systems ?? []).flatMap((x) => [...(x.dots ?? []).map((dot) => [dot.component, dot.health] as const), [x.id, x.health] as const])));
  const undrawn = createMemo(() => {
    if (!fleet.data || !can(me.data, "component", "read")) return "";
    const ids = [...linked(), ...pending()].flatMap((r) => (r.other?.kind === "component" && r.other.id && !drawn().has(r.other.id) ? [r.other.id] : []));
    return [...new Set(ids)].sort().join(" ");
  });
  const loners = useRead(componentHealthsQuery, () => !!undrawn() && ([undrawn()] as const), { keepPrevious: true });
  const health = (id: string) => drawn().get(id) ?? loners.data?.get(id);

  // Each thing once, for the side panel, which holds every managed relationship with
  // it, and for the paths, which add a name where two things read alike.
  const ends = createMemo(() => groupByEnd(panelRows((relsQ.data?.relationships ?? []).filter(carriesData), props.kind, props.id, (r) => addressOf(r))));
  const endByKey = createMemo(() => new Map(ends().map((e) => [e.key, e])));
  // What tells two of them that read the same apart in a confirm; never an ID.
  const details = createMemo(() => endDetails(ends(), (r) => addressOf(r)));
  // Where each thing a row names is: the other end, and what a pending item may link to
  // or is linked to now.
  const wheres = createMemo(() => {
    const things = new Map<string, { kind: string; id: string; name: string; label?: string }>();
    for (const r of [...linked(), ...pending()]) {
      for (const t of [r.other && { ...r.other, label: named(r) }, ...(r.approval?.choices ?? []), r.approval && movesFrom(r.approval)]) if (t?.id && !things.has(t.id)) things.set(t.id, t);
    }
    return wherePaths([...things.values()].map((t) => ({ key: t.id, label: entityLabel(t), name: t.name, path: whereChain(t) })));
  });
  // Each location, said only where it is not where this page's subject is (#4412).
  // What is listed here, with the systems that head it: two with one label say more of their path.
  const listed = createMemo(() => {
    const things = [...linked(), ...pending()].flatMap((r) => (r.other?.id ? [{ kind: r.other.kind, id: r.other.id, label: named(r) || r.what || r.record }] : []));
    const ids = new Set(things.map((t) => t.id));
    const holding = (fleet.data?.systems ?? []).filter((x) => (x.dots ?? []).some((d) => ids.has(d.component)));
    return [...things, ...holding.map((x) => ({ kind: "system", id: x.id, label: entityLabel(x) }))];
  });
  const nearestAt = createMemo(() => nearestFinder(fleet.data, components.data && componentById(), of(), listed()));
  // The systems each component is in, from the one read of the fleet: every membership
  // of every system the reader may open, not only the primary one. Made once, so a row
  // looks its component up. A platform is no system here, as it is not in Explore.
  const systemsByComponent = createMemo(() => {
    const found = new Map<string, TreeSystem[]>();
    for (const x of withoutPlatform(fleet.data?.systems ?? [], systems.data ?? [])) {
      const own = systemById().get(x.id);
      const at: TreeSystem = { id: x.id, label: entityLabel(x), where: own ? wherePath(own, "system", systemById(), locationById()).join(" / ") : "", nearest: nearestAt()({ kind: "system", id: x.id }, entityLabel(x)) };
      for (const d of x.dots ?? []) found.set(d.component, [...(found.get(d.component) ?? []), at]);
    }
    for (const list of found.values()) list.sort((a, b) => a.label.localeCompare(b.label) || a.id.localeCompare(b.id));
    return found;
  });
  // What is connected here and is in other systems too says so, as under a system.
  const alsoIn = (r: GridRow): string[] => {
    const id = r.conn || r.edge ? (r.other?.id ?? "") : "";
    const primary = componentById().get(id)?.system_id;
    const all = id ? (systemsByComponent().get(id) ?? []) : [];
    return all.length > 1 ? all.filter((x) => x.id !== primary).map((x) => x.label) : [];
  };
  // Two that wherePaths had to tell apart by name add it under the name too.
  const asShown = (r: GridRow): ShownRow => {
    const label = named(r) || r.what || r.record;
    const where = (r.other && wheres().get(r.other.id)) ?? "";
    const alike = r.other && (where === r.other.name || where.endsWith(` (${r.other.name})`)) ? r.other.name : "";
    return { ...r, label, where, nearest: r.other && nearestAt()(r.other, label, alike), inSystem: (system) => r.other && nearestAt()(r.other, label, alike, { kind: "system", id: system }), health: r.other && health(r.other.id), also: alsoIn(r) };
  };
  const shownLinked = createMemo(() => orderShown(linked().map(asShown)));
  const shownPending = createMemo(() => pending().map(asShown));
  const shownUnmatched = createMemo(() => unmatched().map(asShown));
  const rows = createMemo(() => [...shownPending(), ...shownUnmatched(), ...shownLinked()]);
  // A component the fleet view does not draw, or before it has answered, is in the
  // primary system the component list names.
  const systemsOf = (id: string): TreeSystem[] => {
    const drawnIn = systemsByComponent().get(id);
    if (drawnIn) return drawnIn;
    const x = systemById().get(componentById().get(id)?.system_id ?? "");
    return x ? [{ id: x.id, label: entityLabel(x), where: wherePath(x, "system", systemById(), locationById()).join(" / "), nearest: nearestAt()({ kind: "system", id: x.id }, entityLabel(x)) }] : [];
  };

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

  // The side panel a row opens, by the thing for a managed or scheduled row
  // ("side:kind:id") and by the row for any other.
  const byRow = createMemo(() => new Map(rows().filter((r) => !r.end || !endCarriesData(r.end)).map((r) => [r.key, r] as const)));
  const panel = createOpenPanel({
    host: props.host,
    known: (k) => byRow().has(k) || (!!endByKey().get(k) && !!dataEnd(endByKey().get(k)!)),
    ready: () => !reading() && failures().length === 0,
  });
  const openEnd = createMemo(() => {
    const k = panel.key();
    const end = k ? endByKey().get(k) : undefined;
    return end && dataEnd(end);
  });
  const openRow = createMemo(() => (panel.key() ? byRow().get(panel.key()!) : undefined));

  // What holds this component right now, and the holders further up a chain, which
  // are no row of its own.
  const holds = createMemo(() => upstreamHolds(reach.data));
  const further = createMemo(() => distantHolders(holds(), linked().flatMap((r) => (r.relies && (r.conn || r.edge) && r.other ? [r.other] : []))));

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

  // Ending a connection, which update on either end allows (#4165).
  async function endConnection(r: ShownRow) {
    const c = r.conn!;
    const from = entityLabel({ label: c.upstream_label, name: c.upstream });
    const to = entityLabel({ label: c.downstream_label, name: c.downstream });
    const another = linked().some((o) => o.key !== r.key && o.relies === r.relies && o.hint && o.other?.id === r.other?.id && o.other?.name === r.other?.name);
    if (!(await confirmAction({ title: `End "${joinedSentence(r, r.label)}"?`, body: endingWords(c.kind, c.upstream_port, from, to, another), confirmLabel: "End", tone: "danger" }))) return;
    setBusy(true);
    setActionRefusal(null);
    try {
      await endRelationship(c.id);
      await refresh();
    } catch (e) {
      setActionRefusal(refusalWords(e));
      if ((e as { status?: number } | null)?.status === 404) void refresh();
    } finally {
      setBusy(false);
    }
  }

  // The host link a remove is asked of: the dialog is open while it is set, and a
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
  // What a row's panel may do to it: end a connection, or remove the host link that is this
  // component's own.
  const endOf = (r: ShownRow): (() => void) | undefined => {
    if (r.conn) return mayEnd(panelRow(r.conn, props.kind, props.id)) ? () => void endConnection(r) : undefined;
    return mayRemove(r) ? () => { setRemoveRefusal(null); setRemoving(r.edge!); } : undefined;
  };
  const mayRemove = (r: ShownRow) => isComponent() && props.canUpdate && !!r.edge && r.relies;

  const [draft, setDraft] = createSignal<Chip | null>(null);
  const chips = createMemo(() => [...props.filter.chips(), ...(draft() ? [draft()!] : [])]);
  const view = createMemo(() => rows().filter(buildPredicate(FILTER_KEYS, chips())));

  // Picking what is pending, among the rows the chips leave, and deciding it. A connection that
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

  // What is wrong with a link, beside its name: its record is missing or late, the match
  // now finds something else for it (which is pending as a move, on a row of its own),
  // its switch reports the port down, or it holds this component. A link the driver's
  // match made says so in the side panel.
  const MARK = "badge badge-sm badge-outline flex-none whitespace-nowrap";
  const marksOf = (r: ShownRow): JSX.Element => (
    <>
      <Show when={r.end && endFreshness(r.end) !== "fresh" && r.end}>
        {(end) => <Freshness state={endFreshness(end())} at={worstRow(end()).rel.last_reported_at} since={worstRow(end()).rel.missing_since} why={endFreshness(end()) === "late" ? `${r.label} has gone quiet, so this may be out of date.` : undefined} now={now()} />}
      </Show>
      <Show when={r.end?.rows.find((x) => x.rel.match?.differs_from_link)}>
        {(x) => (
          <Tooltip through as="span" data-testid="match-differs" class={`${MARK} badge-warning`} content={`The driver's match now finds ${listOf((x().rel.match!.candidates ?? []).map(entityLabel)) || "something else"} for this record.`}>
            match differs
          </Tooltip>
        )}
      </Show>
      <Show when={r.conn && portDown(r.conn)}><span data-testid="port-down" class={`${MARK} badge-error`}>port down</span></Show>
      <Show when={!!r.conn?.upstream_port && r.conn.port_state === "unknown"}><span data-testid="port-unknown" class="badge badge-sm badge-ghost flex-none whitespace-nowrap text-muted">no link reported</span></Show>
      <Show when={isHolding(r)}><span data-testid="holding" class={`${MARK} badge-error`}>holding this</span></Show>
    </>
  );
  const isHolding = (r: ShownRow) => (!!r.conn || !!r.edge) && r.relies && !!r.other && holds().some((h) => isHeldBy(h, r.other!));

  // A system is the three boxes, a component the icon of its type.
  const products = useRead(productsQuery, need);
  const types = useRead(componentTypesQuery, need);
  const productByName = createMemo(() => new Map((products.data ?? []).map((p) => [p.name, p] as const)));
  const typeByName = createMemo(() => new Map((types.data ?? []).map((t) => [t.name, t] as const)));
  const iconOf = (thing: { kind?: string; id?: string }): JSX.Element => (
    <Show when={thing.kind === "system"} fallback={<span class="flex-none text-faint"><Dynamic component={resolveIcon(resolveComponentTypeIcon(productByName().get(componentById().get(thing.id ?? "")?.product ?? "")?.component_type, typeByName()))} size={16} /></span>}>
      <SubjectIcon kind="system" size={16} />
    </Show>
  );

  const failures = () => [
    ...(relsQ.error ? [{ what: "relationships", error: relsQ.error, retry: () => void refresh() }] : []),
    ...(approvalsQ.error ? [{ what: "pending links", error: approvalsQ.error, retry: () => void refresh() }] : []),
    ...(proposalsQ.error ? [{ what: "proposed connections", error: proposalsQ.error, retry: () => void refresh() }] : []),
    ...(unmatchedQ.error ? [{ what: "unmatched records", error: unmatchedQ.error, retry: () => void refresh() }] : []),
    ...(depsQ.error ? [{ what: "host", error: depsQ.error, retry: () => void revalidated(dependenciesQuery.keyFor(props.id)) }] : []),
  ];
  const quiet = () => (notHeard() ? lastOfAll() || "quiet" : "");
  // A relationship with an end the reader may not read is left out and not counted, so
  // only a reader of every component and system is told there are none (#4086).
  const none = () => (canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read") ? "No relationships." : "No relationships you can see.");
  const shown = () => any() || !!d.said() || failures().length > 0 || (canAdd() && adding());

  const NOTE = "px-4 pt-2 text-xs";
  return (
    <Show when={!reading()}>
      <Show when={shown()} fallback={<div class="flex flex-col items-start gap-3 p-4"><p class="text-sm text-muted">{none()}</p><Show when={canAdd()}><AddButton /></Show></div>}>
        <section data-testid="relationships" class="text-sm">
          <Show when={any()} fallback={<Show when={canAdd() && !adding()}><div class="px-4 pt-3"><AddButton /></div></Show>}>
            <RelationshipTree
              rows={rows()}
              view={view()}
              filter={chips().length > 0 ? JSON.stringify(chips()) : ""}
              chips={props.filter.chips()}
              onChips={props.filter.setChips}
              onDraft={(c) => { setDraft(c); }}
              d={d}
              decidable={decidable}
              onOpen={(r) => { setActionRefusal(null); panel.open(r.end && endCarriesData(r.end) ? r.end.key : r.key); }}
              iconOf={iconOf}
              marks={marksOf}
              systemsOf={systemsOf}
              wheres={wheres()}
              hint={HINT[props.kind]}
              add={<Show when={canAdd() && !adding()}><AddButton /></Show>}
              now={now()}
            />
          </Show>
          <DecisionSaid of={d} class="mx-4 my-2 py-2" />
          <Show when={missing()}>{(m) => <p class={NOTE} data-testid="approvals-missing"><Missing line={m()} /></p>}</Show>
          <For each={failures()} keyed={(f) => f.what}>
            {(f) => (
              <div role="alert" class="mx-4 mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
                <span class="flex-1">Could not read its {f().what}: {describeError(f().error)}</span>
                <Button reads size="xs" icon={RefreshCw} onClick={() => f().retry()}>Retry</Button>
              </div>
            )}
          </For>
          <Show when={canAdd() && adding()}><div class="px-4 pb-3"><AddRelationship component={props.id} onClose={closeForm} /></div></Show>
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
          <Show when={further().length > 0}>
            <p data-testid="held-through" class={`${NOTE} pb-3 text-base-content/70`}>
              Held through <For each={further()}>{(h, i) => <>{i() > 0 ? ", " : ""}<Show when={h.id} fallback={<>{h.name || "a deleted component"}</>}><a href={withBase(relationshipsHref("component", h.id))} class="underline">{componentLabel(h.id, h.name)}</a></Show></>}</For>, further up the chain.
            </p>
          </Show>
          <Show when={openEnd()}>
            {(end) => (
              <EndPanel
                end={end()}
                subject={{ kind: props.kind, id: props.id }}
                iconOf={iconOf}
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
          <Show when={openRow()?.state === "pending" && openRow()}>
            {(r) => <PendingPanel row={r()} ofOne={r().approval?.upstream?.id === props.id} d={d} decidable={decidable(r())} wheres={wheres()} iconOf={iconOf} now={now()} closing={panel.closing()} onClose={panel.close} />}
          </Show>
          <Show when={(openRow()?.conn || openRow()?.edge) && openRow()}>
            {(r) => (
              <ConnectionPanel
                row={r()}
                icon={iconOf({ kind: "component", id: r().other?.id })}
                holding={isHolding(r())}
                endWord={r().conn ? "End" : "Remove"}
                onEnd={endOf(r())}
                refusal={r().conn ? actionRefusal() : null}
                busy={busy()}
                now={now()}
                closing={panel.closing()}
                onClose={panel.close}
              />
            )}
          </Show>
          <Show when={openRow()?.unmatched && openRow()}>
            {(r) => <UnmatchedRecordPanel component={props.id} record={r().unmatched!} title={r().label} icon={iconOf({ kind: r().kind })} now={now()} closing={panel.closing()} onClose={panel.close} onLinked={refresh} />}
          </Show>
          <ConfirmDialog
            open={!!removing()}
            onClose={() => setRemoving(null)}
            title="Remove this host?"
            confirmLabel="Remove"
            confirmIcon={Trash}
            busy={busy()}
            error={removeRefusal()}
            onConfirm={() => { const gone = removing(); if (gone) void remove(gone); }}
          >
            <Show when={removing()}>
              {(gone) => (
                <p class="text-sm">
                  <span class="font-semibold">{componentLabel(gone().upstream_id, gone().upstream)}</span> is no longer shown as what this component runs on, so a restart there no longer holds this one.
                </p>
              )}
            </Show>
          </ConfirmDialog>
        </section>
      </Show>
    </Show>
  );
}
