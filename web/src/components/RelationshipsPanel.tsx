import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import HealthBadge from "./HealthBadge";
import Freshness, { type FreshnessState } from "./Freshness";
import { EndPanel, UnmatchedPanel } from "./RelatedPanel";
import { DEFAULT_RANGE, type TimeRange } from "../lib/time_range";
import FlatTable, { type FlatColumn, type SortState } from "./FlatTable";
import Tabs from "./ui/Tabs";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { Check, Plus, RefreshCw, Search, X } from "./icons";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, rel } from "../lib/format";
import { LEAF_POLL_MS, dotHealth } from "../lib/component_leaf";
import { useMe } from "../lib/auth";
import { withBase } from "../lib/base";
import { componentsQuery } from "../lib/components";
import { fleetViewQuery } from "../lib/fleet";
import { reachabilityQuery, upstreamHolds, distantHolders } from "../lib/reachability";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentWithAddress, distinctTexts, systemWithAddress, wherePath } from "../lib/system_name";
import { confirmAction } from "../lib/confirm";
import {
  CARRIES,
  catalogOf,
  endCarriesData,
  endDetails,
  endKey,
  endSentence,
  formTypes,
  groupByEnd,
  instanceInput,
  makeRelationship,
  matches,
  otherLabel,
  panelRows,
  upstreamRowColumn,
  relationshipTypesQuery,
  relies,
  rowMark,
  sentence,
  subjectRelationshipsQuery,
  upstreamChoices,
  wantsCarries,
  wherePaths,
  worstFreshness,
  type PanelEnd,
  type PanelRow,
  type SubjectKind,
} from "../lib/relationships";
import {
  acceptProposal,
  disagreeing,
  dismissProposal,
  evidenceWords,
  proposalSentence,
  proposalsQuery,
  type Proposal,
} from "../lib/relationship_proposals";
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

// RelationshipsPanel is the one card where a component or a system says what it
// is joined to (#3633, #3634, #3739, Epic #3624): what powers it, connects it,
// hosts it and sends it a signal, what observes and manages it, and what it
// does those things for.
//
// The card is a table for each kind of thing at the other end, in tabs:
// Systems, Components and, on a service, Unmatched, each with its count. A tab
// with no rows does not show, and a page with one kind shows its table with no
// tab bar. Each row is one thing, never one relationship: a codec a service
// observes and manages is one row, and so is a camera a switch connects and
// powers on one port. A row says the thing's name, its whole location path
// (Where), the outlet or port it is on when any row has one, and on the right a
// badge for each relationship in the API's words from this page's side
// ("powered by", "observes"). A row never starts with a verb.
//
// What this page relies on comes first in its table. A row says what its
// upstream last reported for the outlet or port it is on when that is off
// ("outlet 3 off", "port ge2 down"), which is what explains the component being
// dark; "not reported yet" when the upstream has never listed it; and "holding
// this" when the upstream's gate holds this component's endpoints. A row of a
// type the page relies on carries the other end's health when it is not
// healthy; a healthy end and a fresh row take no space.
//
// A click on a row, or Enter on its name, opens a side panel: the thing, how
// it is joined in words ("Powered by pdu-1 on outlet 3"), what a service
// reports on it, and End and Manage at its foot. They are never on a row.
//
// Below the tables are the PROPOSED relationships discovery found evidence for,
// each with the table entries behind it, to approve or reject. A writer of a
// component's page adds an upstream from the button in the heading.
//
// A relationship whose other end the caller cannot read is counted, never
// named. Making or ending one writes onto both ends, so its controls show only
// when the caller may update this page and, where the type's catalog row asks
// for it, the other end. The server has the last word, and its refusal is shown
// in plain words.
//
// A quiet page renders nothing, except a component its caller may update, which
// keeps the heading and Add upstream.

const PAGE = 25;
const FILTER_FROM = 12;
// A record can carry a dozen keys; the row names the first few and the tip the rest.
const KEYS_SHOWN = 4;

const stableKeys = { equals: (a: string[], b: string[]) => a.length === b.length && a.every((x, i) => x === b[i]) };

// What a button for more says: how many it shows, and of how many when that is
// not all of them.
const moreWords = (left: number) => (left > PAGE ? `Show ${PAGE} more of ${left}` : `Show ${left} more`);

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

export default function RelationshipsPanel(props: { kind: SubjectKind; id: string; canUpdate: boolean; canDecide?: boolean; range?: TimeRange }): JSX.Element {
  const [search, setSearch] = useSearchParams();
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  // Whether to poll is one reactive fact over every read, read by their
  // queries' options, so the read that answered first re-applies its interval
  // when the other lands. A page with nothing to show that its caller cannot add
  // to does not poll.
  const [live, setLive] = createSignal(false);
  const poll = { refetchInterval: () => (live() ? LEAF_POLL_MS : false) as number | false };
  const isComponent = () => props.kind === "component";
  const relsQ = useRead(subjectRelationshipsQuery, () => [props.kind, props.id] as const, poll);
  // Only a component can be a service with records of its own, be held by an
  // upstream, or have a relationship proposed.
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => isComponent() && ([props.id] as const), poll);
  const proposalsQ = useRead(proposalsQuery, () => isComponent() && ([props.id] as const), poll);
  const canDecide = () => props.canDecide ?? props.canUpdate;

  const rawRows = () => relsQ.data?.relationships;
  const unmatched = createMemo(() => unmatchedQ.data?.records ?? []);
  const proposals = createMemo(() => proposalsQ.data ?? []);
  const hidden = () => relsQ.data?.hidden ?? 0;
  const content = () => (rawRows()?.length ?? 0) + hidden() + unmatched().length + proposals().length > 0;
  const addable = () => isComponent() && props.canUpdate;
  createEffect(
    () => content() || addable(),
    (v) => {
      setLive(v);
    },
  );

  const [adding, setAdding] = createSignal(false);

  // The lists that name the other ends, fill the pickers and say how healthy
  // each is are read once there is something to show; the type catalog also
  // when the form opens.
  const need = () => (content() || adding()) && ([] as const);
  const systems = useRead(systemsQuery, need);
  const components = useRead(componentsQuery, need);
  const locations = useRead(locationsQuery, need);
  const view = useRead(fleetViewQuery, () => isComponent() && content() && ([] as const));
  const types = useRead(relationshipTypesQuery, need);
  // The same read the page's collection section polls: an endpoint's gate names
  // the upstream that holds it.
  const reach = useRead(reachabilityQuery, () => isComponent() && content() && ([props.id] as const));
  const catalog = createMemo(() => catalogOf(types.data));

  const rows = createMemo(() => panelRows(rawRows(), props.kind, props.id, catalog()));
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
  const healthOf = (id: string) => (view.data ? (dotHealth(view.data, id) ?? undefined) : undefined);
  const holds = createMemo(() => upstreamHolds(reach.data));
  const further = createMemo(() =>
    distantHolders(
      holds(),
      rows().filter((r) => r.side === "downstream").map((r) => ({ upstream_id: r.other.id })),
    ),
  );

  // The search and how many rows of each tab show.
  const [filter, setFilter] = createSignal("");
  const [limits, setLimits] = createSignal<Record<string, number>>({});
  const [sort, setSort] = createSignal<SortState>(null);
  const [tab, setTab] = createSignal("");
  const filterShown = () => rows().length + unmatched().length > FILTER_FROM;
  const text = () => filter().trim().toLowerCase();
  // The rows again, in the order of the locations the lists above gave.
  const ordered = createMemo(() => panelRows(rawRows(), props.kind, props.id, catalog(), (r) => addressOf(r)));
  // One row of a table is one thing, holding every relationship with it; the
  // search keeps a thing when any of them matches.
  const allEnds = createMemo(() => groupByEnd(ordered()));
  // What tells two rows that read the same apart, for each thing; never an ID.
  const details = createMemo(() => endDetails(allEnds(), (r) => addressOf(r)));
  const endByKey = createMemo(() => new Map(allEnds().map((e) => [e.key, e])));
  const wheres = createMemo(() =>
    wherePaths(allEnds().map((e) => ({ key: e.key, label: otherLabel(e.rows[0]!), name: e.other.name, path: whereChain(e.rows[0]!) }))),
  );
  type Thing = { end: PanelEnd; label: string; where: string };
  const things = createMemo<Thing[]>(() => allEnds().map((end) => ({ end, label: otherLabel(end.rows[0]!), where: wheres().get(end.key) ?? "" })));
  const kept = (kind: "system" | "component") =>
    things().filter((t) => t.end.other.kind === kind && t.end.rows.some((r) => matches(r, filter(), addressOf(r))));
  const keptUnmatched = createMemo(() => unmatched().filter((u) => !text() || u.value.toLowerCase().includes(text()) || u.key.toLowerCase().includes(text())));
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

  // What the caller may write: this page, and the row's other end. The type's
  // catalog row says what the upstream asks for (read or update); the
  // downstream always asks for update. A type the console has not read yet asks
  // for update, which is never too little.
  const mayWrite = (row: PanelRow) => {
    if (!props.canUpdate) return false;
    const upstreamNeedsRead = row.side === "downstream" && catalog().get(row.rel.type)?.upstream_permission === "read";
    if (upstreamNeedsRead) return true;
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

  const refresh = () =>
    revalidated([subjectRelationshipsQuery.keyFor(props.kind, props.id), unmatchedRecordsQuery.keyFor(props.id), proposalsQuery.keyFor(props.id)]);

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

  // What ending a relationship does, said before it does it.
  const endBody = (row: PanelRow) => {
    const t = row.rel.type;
    if (t === "observation") {
      return `Values already there stay. New ones land nowhere until you relate it again, from Unmatched on ${entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream })}'s page.`;
    }
    if (t === "management") return "Commands can no longer be sent through it. What was already sent stays in the history.";
    const up = entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream });
    const down = entityLabel({ label: row.rel.downstream_label, name: row.rel.downstream });
    return relies(catalog().get(t))
      ? `After this, ${up} stopping no longer explains or holds ${down}. The relationship stays in the history.`
      : "The relationship stays in the history.";
  };

  async function endRow(row: PanelRow) {
    if (!(await confirmAction({ title: `End "${sentence(row, details().get(endKey(row)))}"?`, body: endBody(row), confirmLabel: "End", tone: "danger" }))) return;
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

  // The form that adds an upstream: a relationship this component is the
  // downstream of. The types, their words and their fields are the catalog's.
  const formId = createUniqueId();
  const kinds = createMemo(() => formTypes(catalog()));
  const [kindName, setKindName] = createSignal("power");
  const kind = () => kinds().find((t) => t.name === kindName()) ?? kinds()[0];
  const input = () => (kind() ? instanceInput(kind()!) : undefined);
  const [pickQuery, setPickQuery] = createSignal("");
  const [upstream, setUpstream] = createSignal("");
  const [instance, setInstance] = createSignal("");
  const [carries, setCarries] = createSignal<string>(CARRIES[0]!);
  const [addRefusal, setAddRefusal] = createSignal<string | null>(null);
  const upstreamOptions = createMemo(() => upstreamChoices(components.data ?? [], props.id, pickQuery()));
  const canAdd = () => !!kind() && !!upstream() && (!input()?.required || !!instance().trim());

  const openForm = () => {
    setAdding(!adding());
    setPickQuery("");
    setUpstream("");
    setInstance("");
    setAddRefusal(null);
  };

  async function add() {
    const t = kind();
    if (!t || !canAdd()) return;
    setBusy(true);
    setAddRefusal(null);
    try {
      await makeRelationship({ type: t.name, upstream: upstream(), downstream: props.id, instance: instance().trim(), carries: wantsCarries(t) ? carries() : undefined });
      setAdding(false);
      setUpstream("");
      setPickQuery("");
      setInstance("");
      await refresh();
    } catch (e) {
      setAddRefusal(refusalWords(e));
      if ((e as { status?: number } | null)?.status === 404) void revalidated([componentsQuery.key]);
    } finally {
      setBusy(false);
    }
  }

  // The proposal a decision is in flight for, and a refusal keyed by the
  // proposal it answers, shown beside that proposal's buttons.
  const [deciding, setDeciding] = createSignal<string | null>(null);
  const [decisionRefusal, setDecisionRefusal] = createSignal<{ id: string; words: string } | null>(null);

  async function decide(p: Proposal, accept: boolean) {
    setDeciding(p.id);
    setDecisionRefusal(null);
    try {
      if (accept) await acceptProposal(p.id);
      else await dismissProposal(p.id);
      await refresh();
    } catch (e) {
      setDecisionRefusal({ id: p.id, words: refusalWords(e) });
      const status = (e as { status?: number } | null)?.status;
      if (status === 404 || status === 409) void revalidated([proposalsQuery.keyFor(props.id)]);
    } finally {
      setDeciding(null);
    }
  }

  // How fresh a row is. A row that is fresh says nothing. A managed row has no
  // reports of its own to be late with. A service that has gone quiet can tell
  // nothing about any of its rows, so its own page says that once, and only the
  // other end's page marks the row.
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
  // Whether the other end's gate holds this component right now.
  const holding = (row: PanelRow) => row.side === "downstream" && holds().has(row.other.id);

  // The side panel is in the address (?related=), so Back closes it and a link
  // to it opens it: a thing by "side:kind:id", an unmatched record by
  // "unmatched:key:value".
  const relatedParam = () => {
    const v = search.related;
    return Array.isArray(v) ? v[0] : v;
  };
  const openEnd = createMemo(() => {
    const v = relatedParam();
    return v ? endByKey().get(v) : undefined;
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
  // What a row says about its own panel to a screen reader: what a service
  // reports on it, or, for a row that carries no data, the details of how the
  // two are joined.
  const endName = (end: PanelEnd) => `${endSentence(end)}: ${endCarriesData(end) ? "what it reports" : "details"}`;
  // The marks a row wears beside its name when something is not fine: an outlet
  // or a port its upstream reports off, the upstream holding it, and the health
  // of what it relies on. A fine row wears nothing, so a quiet state takes no
  // space.
  const marks = (end: PanelEnd): JSX.Element => (
    <>
      <For each={end.rows.map(rowMark).filter((m): m is NonNullable<ReturnType<typeof rowMark>> => !!m)}>
        {(m) => (
          <Tooltip as="span" tabIndex={0} data-testid="relationship-mark" class="badge badge-error badge-sm badge-outline whitespace-nowrap" content={m.tip}>
            {m.text}
          </Tooltip>
        )}
      </For>
      <Show when={end.rows.some(holding)}>
        <Tooltip
          as="span"
          tabIndex={0}
          data-testid="relationship-holding"
          class="badge badge-error badge-sm badge-outline whitespace-nowrap"
          content="This upstream's gate is closed on this component's endpoints, so they are held until it opens."
        >
          holding this
        </Tooltip>
      </Show>
      <Show when={end.other.kind === "component" && end.rows.some((r) => relies(catalog().get(r.rel.type))) && healthOf(end.other.id) !== "healthy"}>
        <HealthBadge health={healthOf(end.other.id)} size="sm" />
      </Show>
    </>
  );
  // The name of a row: a button that opens its panel, with the marks beside it.
  const nameCell = (t: Thing): JSX.Element => (
    <span class="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-1">
      <button
        type="button"
        class="min-w-0 truncate rounded-field text-left font-medium focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
        aria-label={endName(t.end)}
        aria-haspopup="dialog"
        onClick={(e) => { e.stopPropagation(); showPanel(t.end.key); }}
      >
        {t.label}
      </button>
      <Freshness
        state={endFreshness(t.end)}
        at={worstRow(t.end).rel.last_reported_at}
        since={worstRow(t.end).rel.missing_since}
        why={endFreshness(t.end) === "late" ? `${t.label} has gone quiet, so this may be out of date.` : undefined}
        now={now()}
      />
      {marks(t.end)}
    </span>
  );
  // One badge for each kind of relationship the row has, in the API's words for
  // this page's side. Two IDs of one kind are one badge: the IDs are in the panel.
  const badgeCell = (t: Thing): JSX.Element => (
    <span class="inline-flex flex-wrap justify-end gap-1">
      <For each={[...new Set(t.end.rows.map((r) => r.verb))]}>
        {(verb) => <span data-testid="relationship-badge" class="badge badge-ghost badge-sm whitespace-nowrap">{verb}</span>}
      </For>
    </span>
  );
  // One column for the outlet or the port a relationship is on, headed for the
  // rows the table holds: one kind of row reads cleanest under its own word, and
  // two columns would each stand half empty on a page with both.
  const tableColumns = (kind: "system" | "component"): FlatColumn<Thing>[] => {
    const on = upstreamRowColumn(
      things().filter((t) => t.end.other.kind === kind).map((t) => t.end),
      catalog(),
    );
    return [
      { key: "name", label: "Name", sortVal: (t) => t.label.toLowerCase(), cell: nameCell },
      {
        key: "where",
        label: "Where",
        sortVal: (t) => t.where.toLowerCase(),
        cellClass: "max-w-0 w-1/2",
        // The whole path; when it must be cut, the front goes, so the room stays in sight.
        cell: (t) => <Truncate start class="text-muted" text={t.where} />,
      },
      ...(on
        ? [{ key: "on", label: on.label, sortVal: (t: Thing) => on.text(t.end), width: "130px", cell: (t: Thing) => <span class="font-data text-xs">{on.text(t.end)}</span> }]
        : []),
      { key: "relationships", label: "Relationship", headClass: "text-right", cellClass: "text-right", cell: badgeCell },
    ];
  };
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
            rowClass={() => "cursor-pointer hover:bg-base-200/60"}
            rowProps={(t) => ({ "data-testid": `relationship-${t.end.rows[0]!.rel.id}`, "data-end": t.end.key })}
            onRowClick={(t) => showPanel(t.end.key)}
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

      {moreButton("unmatched", keptUnmatched().length - limitOf("unmatched"))}
    </Show>
  );
  const tabBody = (v: string): JSX.Element =>
    v === "systems" ? thingsTable("system", "Systems") : v === "components" ? thingsTable("component", "Components") : v === "unmatched" ? unmatchedTable() : null;

  const failure = () => relsQ.error ?? unmatchedQ.error;
  // A page its caller may add to shows once it has read, so the empty box never
  // flashes before the rows arrive.
  const shown = () => !!failure() || content() || (addable() && relsQ.data !== undefined);

  return (
    <Show when={shown()}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          class="flex-wrap gap-y-2"
          label="Relationships"
          hint="What this is joined to. What powers it, what it is connected through, what hosts it, what sends it a signal and the services that report on it come first; then what relies on it, or that it reports on or manages. Each row is one thing, with a badge for each way it is joined, and the outlet or port it is on. When an upstream stops answering, it holds what relies on it and is named as the cause when those stop answering too. A service, such as a meeting platform, reports on things: the values land on that component or system. Open a row to see how they are joined, what a service reports on it and the IDs it uses, and to end a relationship, which needs update on both ends, except where a type asks only for read on its upstream. Unmatched lists what a service reported that is not joined to anything yet, kept for seven days after last heard."
          right={
            <span class="flex flex-wrap items-center gap-2">
              <Show when={filterShown()}>
                <label class="flex h-8 w-56 items-center gap-1.5 rounded-field border border-[color-mix(in_oklch,var(--color-base-content)_14%,transparent)] bg-base-200 px-2.5 focus-within:border-primary/60">
                  <span class="inline-flex text-faint" aria-hidden="true"><Search size={14} /></span>
                  <input
                    type="search"
                    class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint"
                    aria-label="Search relationships"
                    placeholder="name, location or ID"
                    value={filter()}
                    onInput={(e) => typing(e.currentTarget.value)}
                  />
                </label>
              </Show>
              <Show when={addable()}>
                <Button size="xs" icon={Plus} expanded={adding()} controls={`relationship-form-${formId}`} onClick={openForm}>Add upstream</Button>
              </Show>
            </span>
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

        <Show when={addable() && adding()}>
          <div id={`relationship-form-${formId}`} data-testid="relationship-form" class="mt-3 flex flex-col gap-1.5 rounded-field border border-base-300 bg-base-200/60 p-2.5">
            <div class="flex flex-wrap items-center gap-1.5">
              <select class="select select-bordered select-sm" aria-label="Relationship type" value={kind()?.name ?? ""} onChange={(e) => { setKindName(e.currentTarget.value); setInstance(""); }}>
                <For each={kinds()}>{(t) => <option value={t.name}>{capital(t.downstream_verb)}</option>}</For>
              </select>
              <input
                type="search"
                class="input input-bordered input-sm w-44 font-data"
                placeholder="filter components"
                aria-label="Filter components"
                value={pickQuery()}
                onInput={(e) => {
                  setPickQuery(e.currentTarget.value);
                  setUpstream("");
                }}
              />
              <select
                class="select select-bordered select-sm min-w-0 max-w-xs flex-1"
                aria-label="Upstream component"
                value={upstream()}
                onChange={(e) => setUpstream(e.currentTarget.value)}
              >
                <option value="">{upstreamOptions().length === 0 ? "No component matches" : `Pick a component (${upstreamOptions().length})…`}</option>
                <For each={upstreamOptions()}>{(c) => <option value={c.id}>{entityLabel(c)}</option>}</For>
              </select>
              <Show when={input()}>
                {(i) => (
                  <input
                    class="input input-bordered input-sm w-44 font-data"
                    placeholder={i().required ? i().label : `${i().label} (optional)`}
                    aria-label={i().label}
                    value={instance()}
                    onInput={(e) => setInstance(e.currentTarget.value)}
                  />
                )}
              </Show>
              <Show when={kind() && wantsCarries(kind()!)}>
                <select class="select select-bordered select-sm" aria-label="What it carries" value={carries()} onChange={(e) => setCarries(e.currentTarget.value)}>
                  <For each={CARRIES}>{(c) => <option value={c}>{capital(c)}</option>}</For>
                </select>
              </Show>
              <Button size="sm" intent="action" icon={Check} label="Add relationship" loading={busy()} disabled={!canAdd()} onClick={() => void add()}>Add</Button>
              <Button square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={() => setAdding(false)} />
            </div>
            <Show when={addRefusal()}>
              {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
            </Show>
          </div>
        </Show>

        <Show when={notHeard()}>
          <p data-testid="service-quiet" class="mt-3 text-xs text-muted">
            This service has gone quiet, so what is below may be out of date.
            <Show when={lastOfAll()}>{(at) => <Freshness class="ml-2" state="late" at={at()} now={now()} />}</Show>
          </p>
        </Show>

        <Show when={!content() && !failure()}>
          <p class="mt-2 text-muted">Nothing is related to it yet.</p>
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
        <Show when={further().length > 0}>
          <p data-testid="relationship-held-through" class="mt-2 text-xs text-base-content/70">
            Held through{" "}
            <For each={further()}>
              {(h, i) => (
                <>
                  {i() > 0 ? ", " : ""}
                  <Show when={h.id} fallback={<>a component you cannot open</>}>
                    <a href={withBase(`/components/${h.id}`)} class="underline">{entityLabel(componentById().get(h.id) ?? { name: h.name })}</a>
                  </Show>
                </>
              )}
            </For>
            , further up the chain.
          </p>
        </Show>
        <Show when={hidden() > 0}>
          <p class="mt-2 text-xs text-muted">and {hidden()} more you cannot see</p>
        </Show>
        <Show when={actionRefusal()}>
          {(r) => <div role="alert" class="mt-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
        </Show>

        <Show when={proposals().length > 0}>
          <div class="mt-4 flex flex-col gap-1.5">
            <Eyebrow
              label="Proposed"
              hint="Relationships discovery found evidence for and nobody has decided yet: a component plugged into a network switch's port, read from the switch's LLDP neighbor table (the neighbor's own name and MAC address) and its forwarding table (the MAC addresses it learned on each port). Nothing is recorded until an operator approves one; a rejected one is not proposed again. Every waiting item, of every kind, is also on the Approvals page."
              right={<span class="text-xs tabular-nums text-muted">{proposals().length} to review</span>}
            />
            <ul data-testid="relationship-proposals" class="divide-y divide-base-300 rounded-field border border-dashed border-base-300">
              <For each={proposals()} keyed={(p) => p.id}>
                {(p) => {
                  const verb = () => catalog().get(p().type)?.downstream_verb ?? "relates to";
                  const said = () => proposalSentence(p(), verb());
                  return (
                    <li data-testid={`relationship-proposal-${p().id}`} class="flex flex-col gap-1 px-3 py-2">
                      <div class="flex flex-wrap items-center gap-2">
                        <span class="min-w-0 flex-1 truncate">
                          <a href={withBase(`/components/${p().downstream_id}`)} class="hover:underline">{entityLabel({ label: p().downstream_label, name: p().downstream })}</a>
                          <span class="text-muted"> {verb()} </span>
                          <a href={withBase(`/components/${p().upstream_id}`)} class="hover:underline">{entityLabel({ label: p().upstream_label, name: p().upstream })}</a>
                          <Show when={p().upstream_instance}>{(i) => <> on {p().upstream_row ? `${p().upstream_row} ` : ""}<span class="font-data text-xs">{i()}</span></>}</Show>
                        </span>
                        <Show when={canDecide()}>
                          <Button size="xs" intent="action" icon={Check} label={`Approve ${said()}`} loading={deciding() === p().id} disabled={!!deciding()} onClick={() => void decide(p(), true)}>Approve</Button>
                          <Button size="xs" icon={X} label={`Reject ${said()}`} disabled={!!deciding()} onClick={() => void decide(p(), false)}>Reject</Button>
                        </Show>
                      </div>
                      <ul class="flex flex-col gap-0.5 pl-1 text-xs text-base-content/70">
                        <For each={p().evidence ?? []} keyed={(e) => `${e.table}:${e.row}:${e.field}`}>
                          {(e) => {
                            const w = evidenceWords(e());
                            return (
                              <li class="flex items-baseline gap-1.5">
                                <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-xs font-data" content={`${e().table} row ${e().row}, ${e().field}`}>{w.source}</Tooltip>
                                <span>{w.words}</span>
                              </li>
                            );
                          }}
                        </For>
                      </ul>
                      <Show when={disagreeing(p()).length > 0}>
                        <p data-testid="relationship-proposal-disagrees" class="text-xs text-warning">
                          The tables disagree: an entry puts it on {disagreeing(p()).map((e) => e.port).join(", ")}. LLDP, the neighbor's own word, names {p().upstream_row ?? "row"} {p().upstream_instance}.
                        </p>
                      </Show>
                      <Show when={decisionRefusal()?.id === p().id}>
                        <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-1.5 text-xs text-error">{decisionRefusal()!.words}</div>
                      </Show>
                    </li>
                  );
                }}
              </For>
            </ul>
          </div>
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
                holding,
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
