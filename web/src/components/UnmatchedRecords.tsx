import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { UnmatchedPanel } from "./RelatedPanel";
import MatchFacts from "./MatchFacts";
import FlatTable, { type FlatColumn } from "./FlatTable";
import Truncate from "./ui/Truncate";
import Tooltip from "./ui/Tooltip";
import { CardSearch, PAGE, SEARCH_FROM, ShowMore } from "./CardList";
import { Check, Plus, RefreshCw, X } from "./icons";
import { withBase } from "../lib/base";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, rel } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { APPROVALS_PREFIX, type Approval } from "../lib/approvals";
import { createLooseRecords } from "../lib/loose_records";
import { useMe } from "../lib/auth";
import { componentRef, componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentWithAddress, distinctTexts, systemWithAddress } from "../lib/system_name";
import { endHref, subjectRelationshipsQuery } from "../lib/relationships";
import { UNMATCHED_KEY, createOpenPanel } from "../lib/open_panel";
import type { DetailHost } from "../lib/tabstate";
import {
  downstreamChoices,
  mayLink,
  recordRowKey,
  relate as relateRecord,
  refusalWords,
  unmatchedHas,
  unmatchedRecordsQuery,
  whatItIs,
  type DownstreamKind,
  type UnmatchedRecord,
} from "../lib/service_records";

// UnmatchedRecords is what a component reports on others that is linked to
// nothing yet (#1389, #3633), the last part of its Relationships tab (#4036):
// one row per record, with what the component says it is and what its driver's
// match found. A row opens the record's side panel, which holds Manage (or
// Schedule for a booking service's calendar). Only someone who may update the
// component sees them, since linking one is the only thing to do with them, and
// nothing is drawn when there are none. One that waits for approval is in that
// list and not in this one.

// A record can carry a dozen keys; the row names the first few and the tip the rest.
const KEYS_SHOWN = 4;

const unmatchedKey = (u: UnmatchedRecord) => `${UNMATCHED_KEY}${recordRowKey(u.key, u.value)}`;

const HINT =
  "The records this component reports that are linked to no system or component yet. A service matches at its own location and below. Open one to link it. A record is kept for seven days after it was last heard.";

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);
// The action that matches an unmatched record, in its type's own word: Manage,
// Schedule.
const matchVerb = (type: string) => capital(type.replace(/s$/, ""));

export default function UnmatchedRecords(props: {
  id: string;
  canUpdate: boolean;
  // What the reader can see waiting for approval, undefined until it is known. A
  // record in it is not listed here too.
  waiting: Approval[] | undefined;
  // A page keeps the open side panel in its address, a blade to itself.
  host: DetailHost;
  // Whether to poll while there is nothing here yet.
  live?: boolean;
}): JSX.Element {
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  // A component with none does not poll. The host may know better: one that
  // manages something can report a new thing at any time.
  const [content, setContent] = createSignal(false);
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => props.canUpdate && ([props.id] as const), { refetchInterval: () => (props.live || content() ? LEAF_POLL_MS : false) });
  createEffect(() => (unmatchedQ.data?.records ?? []).length > 0, (v) => { setContent(v); });
  const loose = createLooseRecords(() => unmatchedQ.data && (unmatchedQ.data.records ?? []), () => props.waiting);
  const unmatched = createMemo(() => (props.canUpdate ? (loose() ?? []) : []));
  const any = () => unmatched().length > 0;
  const byKey = createMemo(() => new Map(unmatched().map((u) => [unmatchedKey(u), u])));

  // The lists that fill the picker are read once there is something to link.
  const need = () => any() && ([] as const);
  const systems = useRead(systemsQuery, need);
  const components = useRead(componentsQuery, need);
  const locations = useRead(locationsQuery, need);
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const systemById = createMemo(() => byId(systems.data));
  const componentById = createMemo(() => byId(components.data));
  const locationById = createMemo(() => byId(locations.data));
  const placeOf = (s: System) => (s.location_id ? locationById().get(s.location_id) : undefined);
  // This component, as its Approvals are addressed.
  const service = createMemo(() => componentRef(components.data, props.id));

  // Whether the caller may link a record to a candidate, by its own row's
  // actions; one whose row is not found cannot be chosen.
  const mayChoose = (c: { kind: string; id: string }) => {
    const hit = (c.kind === "system" ? systemById() : componentById()).get(c.id);
    return !!hit && mayLink(me.data, componentById().get(props.id), c.kind as DownstreamKind, hit.actions);
  };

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
  const [busy, setBusy] = createSignal(false);

  const refresh = () => revalidated([subjectRelationshipsQuery.keyFor("component", props.id), unmatchedRecordsQuery.keyFor(props.id), APPROVALS_PREFIX]);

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

  const panel = createOpenPanel({
    host: props.host,
    mine: (k) => k.startsWith(UNMATCHED_KEY),
    known: (k) => byKey().has(k),
    ready: () => !props.canUpdate || (!!loose() && !unmatchedQ.error),
    onClosed: () => setPicking(false),
  });
  const opened = createMemo(() => {
    const k = panel.key();
    return k ? byKey().get(k) : undefined;
  });
  const open = (u: UnmatchedRecord) => {
    setPicking(false);
    setRefusal(null);
    panel.open(unmatchedKey(u));
  };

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

  const [filter, setFilter] = createSignal("");
  const [limit, setLimit] = createSignal(PAGE);
  // A short list has no search, so what was typed while it was long is let go.
  const long = () => unmatched().length >= SEARCH_FROM;
  const kept = createMemo(() => unmatched().filter((u) => unmatchedHas(u, long() ? filter() : "")));
  // What the component says a thing is, and why its driver did not link it
  // (#3760): one whose driver matches nothing has neither, and then no column.
  const described = () => unmatched().some((u) => whatItIs(u).length > 0);
  const explained = () => unmatched().some((u) => u.match?.matched_on.field);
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
          onClick={(e) => { e.stopPropagation(); open(u); }}
        >
          <span class="block whitespace-nowrap">{u.value}</span>
          <span class="block text-faint">{u.key}</span>
        </button>
      ),
    },
    ...(described()
      ? [{
          key: "what",
          label: "Description",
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
          cell: (u: UnmatchedRecord) => <Show when={u.match}>{(m) => <MatchFacts match={m()} approvals={service()} />}</Show>,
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
            <span class="block text-faint">last {rel(u.last_heard_at, now())}</span>
            <Show when={(u.keys_carried ?? []).length > 0}>
              <Tooltip as="span" tabIndex={0} content={(u.keys_carried ?? []).join(", ")} class="text-faint underline decoration-dotted">
                {(u.keys_carried ?? []).length} {(u.keys_carried ?? []).length === 1 ? "value" : "values"}
              </Tooltip>
            </Show>
          </>
        ) : (
          <>
            <span class="tabular-nums">{u.count} {u.count === 1 ? "time" : "times"}</span>
            <span class="text-faint"> · last {rel(u.last_heard_at, now())}</span>
          </>
        ),
    },
    ...(explained() ? [] : [{ key: "values", label: "Values", cell: valuesCell }]),
  ]);
  const unmatchedTable = (): JSX.Element => (
    <Show when={kept().length > 0} fallback={<p class="mt-2 text-xs text-muted">Nothing matches.</p>}>
      <Show when={unmatched().some((u) => u.match?.outcome === "no_location")}>
        <p class="mt-2 text-xs text-warning">This service has no location, so none of its records can match. Give it one, or give one to the component it is inside.</p>
      </Show>
      <div data-testid="unmatched-records" class="overflow-x-auto">
        <FlatTable
          label="Unmatched"
          columns={unmatchedColumns()}
          rows={kept().slice(0, limit())}
          rowKey={(u) => unmatchedKey(u)}
          rowClass={() => "cursor-pointer hover:bg-base-200/60"}
          rowProps={(u) => ({ "data-testid": `unmatched-${u.key}-${u.value}`, "data-panel-key": unmatchedKey(u) })}
          onRowClick={(u) => open(u)}
        />
      </div>
      <ShowMore left={kept().length - limit()} onClick={() => setLimit(limit() + PAGE)} />
    </Show>
  );
  return (
    <Show when={!!unmatchedQ.error || any()}>
      <section data-testid="unmatched-card" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          label={any() ? `Unmatched (${unmatched().length})` : "Unmatched"}
          hint={HINT}
          right={
            <Show when={long()}>
              <CardSearch label="Search Unmatched" placeholder="record, model, serial" value={filter()} onInput={(v) => { setFilter(v); setLimit(PAGE); }} />
            </Show>
          }
        />
        <Show when={unmatchedQ.error}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its unmatched records: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => void refresh()}>Retry</Button>
            </div>
          )}
        </Show>
        <Show when={any()}><div class="mt-3">{unmatchedTable()}</div></Show>
    <Show when={opened()}>
      {(u) => (
        <UnmatchedPanel
          record={u()}
          now={now()}
          closing={panel.closing()}
          onClose={panel.close}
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
      </section>
    </Show>
  );
}
