import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Drawer from "./Drawer";
import InfoTip from "./InfoTip";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import SystemName from "./SystemName";
import MatchFacts from "./MatchFacts";
import ReportedValues from "./ReportedValues";
import { useOwnerAddress, useOwnerPath } from "../lib/owner_address";
import ReportedEvents from "./ReportedEvents";
import { ArrowUpRight, RefreshCw, X } from "./icons";
import { useFormActions } from "../lib/formactions";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { rel } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import { describeError } from "../lib/format";
import { reportedEventsQuery, reportedLogsQuery, reportedValuesQuery } from "../lib/reported";
import { carried, matchTip, relationshipsHref, instanceTip, joinVerbs, otherLabel, sentence, worstFreshness, type PanelEnd, type PanelRow, type SubjectKind } from "../lib/relationships";
import type { TimeRange } from "../lib/time_range";
import type { RecordValue, UnmatchedRecord } from "../lib/service_records";
import FlatTable, { type FlatColumn } from "./FlatTable";
import Time from "./Time";
import Tooltip from "./ui/Tooltip";
import { displayUnit } from "../lib/value_format";

// The side panel a managed or scheduled row of the Relationships table opens
// (#3739, #4036). It says what one managing component reports on one thing: its
// values, its events and log lines, then the records it knows the thing by and
// the relationships that join them, with End. It opens the same from both ends, the thing's page and
// the managing component's, since it is always "what this component reports on
// this thing". A part with nothing in it takes no space; with nothing at all,
// it says so in one plain line.

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

// The panel's own words for how the managing component is joined to the thing,
// always from the thing's side: "Managed by".
const relatedVerbs = (end: PanelEnd) => capital(joinVerbs(end.rows.map((r) => r.rel.downstream_verb)));

// The thing and the managing component of an end, from whichever page the
// panel opened on.
export function relatedParties(end: PanelEnd, subject: { kind: SubjectKind; id: string }) {
  const mine = end.side === "upstream"; // this page is the managing component
  const first = end.rows[0]!.rel;
  return {
    manager: { id: mine ? subject.id : end.other.id, label: entityLabel({ label: first.upstream_label, name: first.upstream }) },
    thing: mine
      ? { kind: end.other.kind as SubjectKind, id: end.other.id, label: otherLabel(end.rows[0]!) }
      : { kind: first.downstream_kind as SubjectKind, id: first.downstream_id ?? "", label: entityLabel({ label: first.downstream_label, name: first.downstream }) },
  };
}

export type RelatedActions = {
  busy: boolean;
  mayEnd: (row: PanelRow) => boolean;
  detail: (row: PanelRow) => string | undefined;
  freshness: (row: PanelRow) => FreshnessState;
  onEnd: (row: PanelRow) => void;
  // The server's refusal of the last End, in plain words.
  refusal?: string | null;
};

export function EndPanel(props: {
  end: PanelEnd;
  subject: { kind: SubjectKind; id: string };
  // The icon of a thing, as its row has it.
  iconOf?: (thing: { kind: SubjectKind; id: string }) => JSX.Element;
  range: TimeRange;
  actions: RelatedActions;
  now: number;
  // True while the panel is on its way out, so the drawer plays its exit.
  closing?: boolean;
  onClose: () => void;
}): JSX.Element {
  const who = () => relatedParties(props.end, props.subject);
  const owner = () => ({ kind: who().thing.kind, id: who().thing.id });
  // The thing's place, its system or location, beside its name: read for the
  // thing itself, so the title is the same opened from either end.
  const address = useOwnerAddress(() => true);
  const path = useOwnerPath(() => true);
  // The same reads the sections below make: one answer each, so the panel can
  // say "nothing yet" only when all three came back empty.
  // What is reported is read through both, so an end the reader cannot open
  // (no id) leaves the panel its records and relationships alone.
  const opens = () => !!who().manager.id && !!who().thing.id;
  const values = useRead(reportedValuesQuery, () => opens() && ([who().manager.id, owner()] as const), { retry: false });
  const events = useRead(reportedEventsQuery, () => opens() && ([who().manager.id, props.range, owner()] as const), { retry: false });
  const logs = useRead(reportedLogsQuery, () => opens() && ([who().manager.id, props.range, owner()] as const), { retry: false });
  const settled = () => opens() && !values.isPending && !events.isPending && !logs.isPending;
  const have = () => (values.data?.rows.length ?? 0) + (events.data?.rows.length ?? 0) + (logs.data?.rows.length ?? 0);
  const errors = () => [values.error, events.error, logs.error].filter((e) => e !== undefined && e !== null);
  // Only a refusal (403, or 404 for a thing the reader may not view) is a
  // permission matter. Any other error is a failed read, which the panel shows
  // as the console's usual alert with Retry, never as "nothing yet".
  const refused = (e: unknown) => [403, 404].includes((e as { status?: number } | null)?.status ?? 0);
  const failure = () => errors().find((e) => !refused(e));
  const nothing = () => settled() && errors().length === 0 && have() === 0;
  const unreadable = () => settled() && errors().length > 0 && !failure() && have() === 0;
  const retry = () => {
    const manager = who().manager.id;
    void revalidated([reportedValuesQuery.keyFor(manager, owner()), reportedEventsQuery.keyFor(manager, props.range, owner()), reportedLogsQuery.keyFor(manager, props.range, owner())]);
  };
  return (
    <Drawer
      open={!props.closing}
      wide
      onClose={props.onClose}
      title={<span class="flex min-w-0 items-center gap-2">{props.iconOf?.(owner())}<SystemName label={who().thing.label} address={address(who().thing.kind, who().thing.id)} /></span>}
      headerExtra={
        <Show when={who().thing.id}>
          <a
            class="link link-hover inline-flex items-center gap-1 text-sm"
            href={withBase(relationshipsHref(who().thing.kind, who().thing.id))}
            aria-label={`Open ${who().thing.label}`}
            data-testid="related-open-page"
          >
            Open page
            <ArrowUpRight size={14} />
          </a>
        </Show>
      }
    >
      <div data-testid="related-panel" class="flex flex-col gap-4 text-sm">
        <Rail end={props.end} actions={props.actions} />
        {/* The header names the nearest place and may cut a long one; the whole path is here. */}
        <Show when={path(who().thing.kind, who().thing.id)}>
          {(p) => <p data-testid="related-where" class="-mt-2 text-xs text-muted">{p()}</p>}
        </Show>
        <p data-testid="related-line" class="text-base-content/80">
          {relatedVerbs(props.end)}{" "}
          <Show when={who().manager.id} fallback={<span data-testid="related-manager" class="font-medium">{who().manager.label}</span>}>
            <a data-testid="related-manager" class="font-medium underline decoration-base-content/40 underline-offset-2 hover:decoration-current" href={withBase(relationshipsHref("component", who().manager.id))}>{who().manager.label}</a>
          </Show>
          <Show when={carried(props.end.rows.map((r) => r.rel))}>{(w) => <span class="text-muted">. {w()} come through.</span>}</Show>
        </p>
        <Show when={failure()}>
          {(err) => (
            <div role="alert" data-testid="related-failed" class="flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read what this component reports: {describeError(err())}</span>
              <Button reads size="xs" icon={RefreshCw} onClick={retry}>Retry</Button>
            </div>
          )}
        </Show>
        <Show when={unreadable()}>
          <p class="text-xs text-muted">You may not view what this component reports.</p>
        </Show>
        <Show when={opens() && !unreadable()}>
          <ReportedValues component={who().manager.id} owner={owner()} />
          <ReportedEvents component={who().manager.id} range={props.range} owner={owner()} />
          <Show when={nothing()}>
            <p data-testid="related-nothing" class="text-xs text-muted">Nothing reported yet.</p>
          </Show>
        </Show>
        <section class="flex flex-col gap-1.5" data-testid="related-relationships">
          <Eyebrow label="Records and relationships" hint="The record the managing component knows this by, and each relationship that joins them. Ending one stops values landing here; what already landed stays." />
          <ul class="flex flex-col gap-2">
            <For each={idLines(props.end.rows)}>
              {(line) => {
                const first = () => line.rows[0]!;
                const state = () => worstFreshness(line.rows.map(props.actions.freshness));
                const worst = () => line.rows.find((r) => props.actions.freshness(r) === state()) ?? first();
                return (
                  <li data-testid={`related-rel-${first().rel.id}`} class="flex items-start gap-x-2">
                    <span class="min-w-0 flex-1">
                      <Show
                        when={instanceTip(first())}
                        fallback={sentence(first(), props.actions.detail(first()))}
                      >
                        {(tip) => (
                          <>
                            {/* The top line says how they are joined. A line says it only to tell lines apart. */}
                            <Show when={idLines(props.end.rows).length > 1}>
                              <span class="mr-2">{capital(joinVerbs(line.rows.map((r) => r.verb)))}</span>
                            </Show>
                            <span class="text-xs text-muted">{tip().label} <span class="break-all font-data">{tip().id}</span></span>
                          </>
                        )}
                      </Show>
                      <Freshness
                        class="ml-2"
                        state={state()}
                        at={worst().rel.last_reported_at}
                        since={worst().rel.missing_since}
                        why={state() === "late" ? `${otherLabel(first())} has gone quiet, so this may be out of date.` : undefined}
                        now={props.now}
                      />
                      {/* What the driver's match says of a link: that it made it, or that it
                          now finds something else, which is pending as a move. */}
                      <Show when={line.rows.find((r) => r.rel.match?.differs_from_link)} fallback={<Show when={line.rows.find((r) => r.rel.by === "match")}>{(r) => <span class="block text-xs text-muted">{matchTip(r().rel)}</span>}</Show>}>
                        {(r) => <span data-testid="match-facts" class="block text-xs"><MatchFacts match={r().rel.match!} approvals={r().side === "upstream" ? r().rel.upstream_id : undefined} /></span>}
                      </Show>
                    </span>
                  </li>
                );
              }}
            </For>
          </ul>
          <Show when={props.actions.refusal}>
            {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
          </Show>
        </section>
      </div>
    </Drawer>
  );
}

// The relationships of one thing, one line for each record the managing
// component knows it by: relationships on one record share a line.
function idLines(rows: PanelRow[]): { rows: PanelRow[] }[] {
  const out = new Map<string, { rows: PanelRow[] }>();
  for (const r of rows) {
    const key = `id\u0000${r.instance}`;
    const at = out.get(key);
    if (at) at.rows.push(r);
    else out.set(key, { rows: [r] });
  }
  return [...out.values()];
}

// The panel's rail, at its foot where the house keeps its actions: End for each
// relationship the reader may end (the destructive side, at the left). A reader
// who may end none gets no rail. It draws nothing here: it tells the Drawer
// what its buttons do.
function Rail(props: { end: PanelEnd; actions: RelatedActions }): JSX.Element {
  const a = () => props.actions;
  const many = () => props.end.rows.filter(a().mayEnd).length > 1;
  useFormActions().bind({
    busy: () => a().busy,
    destructives: () =>
      props.end.rows.filter(a().mayEnd).map((row) => {
        const detail = a().detail(row);
        const twin = props.end.rows.filter((r) => r.rel.type === row.rel.type).length > 1;
        return {
          label: many() ? `End ${row.rel.type}${twin && row.instance ? ` (${row.instance})` : ""}` : "End",
          ariaLabel: `End: ${sentence(row, detail)}${twin && row.instance ? `, record ${row.instance}` : ""}`,
          icon: X,
          onClick: () => a().onEnd(row),
        };
      }),
  });
  return null;
}

// The panel of a record the managing component heard of that is not matched to
// anything: its ID, how often and when it was heard, what it last said, and
// Manage (or Schedule). What it said is the same table the matched panel draws:
// each value's name, its latest value and when it was last observed (#3760). A
// name that is not a value (an event) is listed below it, since no value is
// kept for it.
export function UnmatchedPanel(props: { record: UnmatchedRecord; title: string; icon?: JSX.Element; now: number; relate: JSX.Element; closing?: boolean; onClose: () => void }): JSX.Element {
  const u = () => props.record;
  const values = () => u().values ?? [];
  const others = () => {
    const seen = new Set(values().map((v) => v.key));
    return (u().keys_carried ?? []).filter((k) => !seen.has(k));
  };
  const columns: FlatColumn<RecordValue>[] = [
    {
      key: "name",
      label: "Name",
      headClass: "min-w-40 whitespace-nowrap",
      cellClass: "whitespace-nowrap",
      cell: (v) => (
        <span class="inline-flex items-baseline gap-2">
          <Show when={v.key !== v.label} fallback={<span>{v.label}</span>}>
            <Tooltip as="span" content={v.key}>{v.label}</Tooltip>
          </Show>
          <Show when={displayUnit(v.unit)}>{(unit) => <span class="text-xs text-faint">{unit()}</span>}</Show>
        </span>
      ),
    },
    {
      key: "value",
      label: "Value",
      headClass: "w-44 whitespace-nowrap",
      cell: (v) => <span data-testid="value" class="block w-44 truncate font-data text-xs tabular-nums">{v.value}</span>,
    },
    {
      key: "observed",
      label: "Last observed",
      headClass: "whitespace-nowrap",
      cellClass: "whitespace-nowrap text-xs text-muted",
      cell: (v) => <Time iso={v.last_observed_at} now={props.now} />,
    },
  ];
  return (
    <Drawer open={!props.closing} wide onClose={props.onClose} title={<span class="flex min-w-0 items-center gap-2">{props.icon}<span class="truncate">{props.title}</span></span>}>
      <div data-testid="related-panel" class="flex flex-col gap-4 text-sm">
        <span class="flex items-center gap-1.5 text-faint">
          <span class="badge badge-sm badge-ghost">unmatched</span>
          <InfoTip text="Not matched to a system or component yet. Its values are kept, and show there once it is matched." label="unmatched" />
        </span>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-xs">
          <dt class="text-faint">ID</dt>
          <dd class="font-data break-all">{u().value}</dd>
          <dt class="text-faint">Kind of ID</dt>
          <dd class="font-data">{u().key}</dd>
          <Show when={u().match?.matched_on.field}>
            <dt class="text-faint">Compared</dt>
            <dd><MatchFacts match={u().match!} /></dd>
          </Show>
          <dt class="text-faint">Heard</dt>
          <dd class="tabular-nums">{u().count} {u().count === 1 ? "time" : "times"}</dd>
          <dt class="text-faint">First heard</dt>
          <dd>{rel(u().first_heard_at, props.now)}</dd>
          <dt class="text-faint">Last heard</dt>
          <dd>{rel(u().last_heard_at, props.now)}</dd>
        </dl>
        <Show when={values().length > 0}>
          <section data-testid="unmatched-values" class="flex min-w-0 flex-col gap-1">
            <Eyebrow label="Values it carried" hint="The latest value of each thing it sent." />
            <div class="overflow-x-auto">
              <FlatTable label="Values it carried" class="w-full" columns={columns} rows={values()} rowKey={(v) => `${v.kind}/${v.key}`} rowProps={(v) => ({ "data-testid": `unmatched-value-${v.key}` })} />
            </div>
          </section>
        </Show>
        <Show when={others().length > 0}>
          <section class="flex flex-col gap-1.5">
            <Eyebrow label={values().length > 0 ? "Also sent" : "Values it carried"} />
            <span class="flex flex-wrap gap-1">
              <For each={others()}>{(k) => <span class="badge badge-ghost badge-sm font-data">{k}</span>}</For>
            </span>
          </section>
        </Show>
        {props.relate}
      </div>
    </Drawer>
  );
}
