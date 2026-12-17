import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import HealthBadge from "./HealthBadge";
import Freshness, { LastReported, type FreshnessState } from "./Freshness";
import SystemName from "./SystemName";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { Check, Plus, RefreshCw, X } from "./icons";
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
import { componentAddress, componentWithAddress, distinctTexts, systemAddress, systemWithAddress } from "../lib/system_name";
import { confirmAction } from "../lib/confirm";
import {
  CARRIES,
  catalogOf,
  endHref,
  formTypes,
  instanceInput,
  makeRelationship,
  matches,
  otherLabel,
  panelRows,
  instanceTip,
  relationshipTypesQuery,
  relies,
  rowDetails,
  rowGroup,
  rowMark,
  ROW_GROUPS,
  sentence,
  subjectRelationshipsQuery,
  upstreamChoices,
  wantsCarries,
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

// RelationshipsPanel is the one place a component or a system says what it is
// joined to (#3633, #3634, Epic #3624): what powers it, connects it, hosts it
// and sends it a signal, and what observes and manages it. Each live
// relationship is one row that reads as a sentence from this page's side, in
// the type's own words, naming the other end and the row it is on:
//
//   on a display:  Powered by pdu-1 on outlet 3
//   on a camera:   Connected through switch-1 on port ge2
//   on a PDU:      Powers display-1 on outlet 3
//   on a codec:    Observed by UCC Platform
//                  Managed by UCC Platform
//   on a platform: Observes Codec
//
// Two facts about one record (observed and managed) are two rows, side by side,
// each with its own time and its own End. A sentence that joins them ("Observed
// and managed by") would have to give up either the exact words a reader looks
// for or the one control that ends one fact and not the other.
//
// What this page relies on comes first, with no heading: that end is always a
// component. What it observes, manages, powers, connects, hosts or feeds is a
// system or a component, and a name alone does not say which, so each has its
// own heading and count.
//
// A row says what its upstream last reported for the row it is on, when that is
// off ("port ge2 down", "outlet 3 off"), which is what explains the component
// being dark; "not reported yet" when the upstream has never listed the row; and
// "holding this" when the upstream's gate holds this component's endpoints. A
// row of a type the page relies on carries the other end's health when it is not healthy; a healthy end takes no space.
//
// Below them are the PROPOSED relationships discovery found evidence for (a
// switch's LLDP neighbor and forwarding tables naming what is plugged into a
// port), each with the table entries behind it, to approve or reject. A service
// also lists here its records with no relationship, under Unmatched, and can
// relate one in place. A service can hold hundreds of records and a switch
// dozens of ports, so each list shows the first rows and a button of its own
// for more (many systems never push the components out of sight), and one
// filter for them all appears once there are enough rows to need it.
//
// A relationship whose other end the caller cannot read is counted, never
// named (the server already leaves it out). Making or ending one writes onto
// both ends, so its controls show only when the caller may update this page and,
// where the type's catalog row asks for it, the other end. The server has the
// last word, and its refusal is shown in plain words on the panel. A writer of a
// component's page can add an upstream (a relationship this component is the
// downstream of) with the form under the heading.
//
// A quiet page renders nothing, except a component its caller may update, which
// keeps the heading and the form. Rows iterate their relationship's id, so an
// open picker and its focus survive the next poll.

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

export default function RelationshipsPanel(props: { kind: SubjectKind; id: string; canUpdate: boolean; canDecide?: boolean }): JSX.Element {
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
  const healthOf = (id: string) => (view.data ? (dotHealth(view.data, id) ?? undefined) : undefined);
  const holds = createMemo(() => upstreamHolds(reach.data));
  const further = createMemo(() =>
    distantHolders(
      holds(),
      rows().filter((r) => r.side === "downstream").map((r) => ({ upstream_id: r.other.id })),
    ),
  );

  // The filter and how many rows of each list show.
  const [filter, setFilter] = createSignal("");
  const [unmatchedLimit, setUnmatchedLimit] = createSignal(PAGE);
  const filterShown = () => rows().length + unmatched().length > FILTER_FROM;
  const text = () => filter().trim().toLowerCase();
  const details = createMemo(() => rowDetails(rows(), addressOf));
  // The rows again, in the order of the addresses the lists above gave.
  const ordered = createMemo(() => panelRows(rawRows(), props.kind, props.id, catalog(), addressOf));
  const keptRows = createMemo(() => ordered().filter((r) => matches(r, filter(), addressOf(r))));
  const keptUnmatched = createMemo(() => unmatched().filter((u) => !text() || u.value.toLowerCase().includes(text()) || u.key.toLowerCase().includes(text())));
  const groups = ROW_GROUPS.map((g) => {
    const [limit, setLimit] = createSignal(GROUP_PAGE);
    const kept = createMemo(() => keptRows().filter((r) => rowGroup(r) === g.key));
    return {
      key: g.key,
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

  // The counts beside the heading: a service counts its records, any other
  // page what it is the downstream and the upstream of.
  const observed = () => rows().filter((r) => r.side === "upstream" && r.rel.type === "observation").length;
  const managed = () => rows().filter((r) => r.side === "upstream" && r.rel.type === "management").length;
  const isService = () => observed() + managed() + unmatched().length > 0;
  const counts = () =>
    isService()
      ? [`${observed()} observed`, managed() > 0 ? `${managed()} managed` : "", `${unmatched().length} unmatched`].filter(Boolean).join(" · ")
      : "";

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

  async function end(row: PanelRow) {
    if (!(await confirmAction({ title: `End "${sentence(row, details().get(row.rel.id))}"?`, body: endBody(row), confirmLabel: "End", tone: "danger" }))) return;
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
  // A page its caller may add to shows once it has read, so the empty box never
  // flashes before the rows arrive.
  const shown = () => !!failure() || content() || (addable() && relsQ.data !== undefined);

  const RowLine = (p: { id: string }) => (
    <Show when={rowById().get(p.id)}>
      {(row) => (
        <li data-testid={`relationship-${p.id}`} class="flex min-h-6 items-start gap-x-2">
          <span class="min-w-0 flex-1">
            {capital(row().verb)}{" "}
            <Tooltip as="a" content={nameTip(row())} href={withBase(endHref(row().other.kind, row().other.id))} class="font-medium hover:underline">
              <Show when={row().other.kind === "system" || addressOf(row())} fallback={otherLabel(row())}>
                <SystemName label={otherLabel(row())} address={addressOf(row())} />
              </Show>
            </Tooltip>
            <Show when={row().onRow}>
              {(r) => (
                <>
                  {" "}on <Show when={row().noun}>{(n) => <>{n()} </>}</Show><span class="font-data text-xs">{r()}</span>
                </>
              )}
            </Show>
            <Show when={row().intoRow}>
              {(r) => (
                <>
                  , <Show when={row().intoNoun}>{(n) => <>{n()} </>}</Show><span class="font-data text-xs">{r()}</span>
                </>
              )}
            </Show>
            <Show when={details().get(p.id)}>{(d) => <span class="ml-1.5 font-data text-xs text-muted break-all">{d()}</span>}</Show>
            <Freshness
              class="ml-2"
              state={freshness(row())}
              at={row().rel.last_reported_at}
              since={row().rel.missing_since}
              why={freshness(row()) === "late" ? `${otherLabel(row())} has gone quiet, so this may be out of date.` : undefined}
              now={now()}
            />
            <Show when={rowMark(row())}>
              {(m) => (
                <Tooltip as="span" tabIndex={0} data-testid="relationship-mark" class="badge badge-error badge-sm badge-outline ml-2 whitespace-nowrap" content={m().tip}>
                  {m().text}
                </Tooltip>
              )}
            </Show>
            <Show when={row().side === "downstream" && holds().has(row().other.id)}>
              <Tooltip
                as="span"
                tabIndex={0}
                data-testid="relationship-holding"
                class="badge badge-error badge-sm badge-outline ml-2"
                content="This upstream's gate is closed on this component's endpoints, so they are held until it opens."
              >
                holding this
              </Tooltip>
            </Show>
          </span>
          <span class="flex shrink-0 items-center gap-1">
            <Show when={row().other.kind === "component" && relies(catalog().get(row().rel.type)) && healthOf(row().other.id) !== "healthy"}>
              <HealthBadge health={healthOf(row().other.id)} size="sm" />
            </Show>
            <Show when={canManage(row())}>
              <Button size="xs" icon={Plus} label={`Manage ${otherLabel(row())}${details().get(p.id) ? ` (${details().get(p.id)})` : ""}`} disabled={busy()} onClick={() => void makeManaged(row())}>
                Manage
              </Button>
            </Show>
            <Show when={mayWrite(row())}>
              <Button square size="xs" icon={X} label={`End: ${sentence(row(), details().get(p.id))}`} title="End relationship" disabled={busy()} onClick={() => void end(row())} />
            </Show>
          </span>
        </li>
      )}
    </Show>
  );

  return (
    <Show when={shown()}>
      <section data-testid="relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          class="flex-wrap gap-y-2"
          label="Relationships"
          hint="What this is joined to. What it relies on comes first: what powers it, what it is connected through, what hosts it, what sends it a signal and the services that report on it. Below are the systems and components that rely on it, or that it reports on or manages. When an upstream stops answering, it holds what relies on it and is named as the cause when those stop answering too. A service, such as a meeting platform, reports on things: the values land on that component or system. A row says nothing about time while it is fresh. Point at a name for when it was last reported and the ID the service uses. Making or ending one needs update on both ends, except where a type asks only for read on its upstream."
          right={
            <span class="flex items-center gap-3">
              <Show when={rows().length > 0 || unmatched().length > 0}>
                <Show when={counts()}><span class="text-xs tabular-nums text-muted">{counts()}</span></Show>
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

        <Show when={!content() && !failure()}>
          <p class="mt-2 text-muted">Nothing is related to it yet.</p>
        </Show>

        <Show when={rows().length + hidden() > 0}>
          <div class="mt-3 flex flex-col gap-4">
            {groups.map((g) => (
              <Show when={g.kept().length > 0}>
                <div class="flex flex-col gap-1.5">
                  <Show when={g.label}>{(label) => <Eyebrow label={`${label()} (${g.ends()})`} />}</Show>
                  <ul class="flex flex-col gap-1.5" aria-label={g.label ? g.label : "Relies on"} data-testid={`relationships-${g.key}`}>
                    <For each={g.shown()}>{(id) => <RowLine id={id} />}</For>
                  </ul>
                  <Show when={!g.label && further().length > 0}>
                    <p data-testid="relationship-held-through" class="text-xs text-base-content/70">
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
