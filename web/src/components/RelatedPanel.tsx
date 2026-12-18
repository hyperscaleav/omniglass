import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Drawer from "./Drawer";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import Freshness, { type FreshnessState } from "./Freshness";
import Tooltip from "./ui/Tooltip";
import SystemName from "./SystemName";
import ReportedValues from "./ReportedValues";
import { useOwnerAddress, useOwnerPath } from "../lib/owner_address";
import ReportedEvents from "./ReportedEvents";
import { ArrowUpRight, Plus, RefreshCw, X } from "./icons";
import { useFormActions } from "../lib/formactions";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { rel } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import { describeError } from "../lib/format";
import { reportedEventsQuery, reportedLogsQuery, reportedValuesQuery } from "../lib/reported";
import { dataEnd, endHref, instanceTip, joinVerbs, otherLabel, rowMark, sentence, worstFreshness, type PanelEnd, type PanelRow, type SubjectKind } from "../lib/relationships";
import type { TimeRange } from "../lib/time_range";
import type { UnmatchedRecord } from "../lib/service_records";

// The side panel a row of the Relationships card opens (#3739, #3634). For a
// service and a thing it reports on, it says what the service reports on that
// one thing: its values, its events and log lines, then the IDs the service
// knows the thing by and the relationships that join them. It opens the same
// from both ends, the thing's page and the service's, since it is always "what
// this service reports on this thing". For a row joined only in ways that carry
// no data (power, connection, host, signal), it is the other end, and each
// relationship in words: "Powered by pdu-1 on outlet 3", with the mark of an
// outlet or a port that is off. End and Manage are at its foot. A part with
// nothing in it takes no space; with nothing at all, it says so in one plain
// line.

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

// The panel's own words for how the service is joined to the thing, always from
// the thing's side: "Observed and managed by UCC Platform".
export function relatedLine(end: PanelEnd): string {
  const first = end.rows[0]!.rel;
  const service = entityLabel({ label: first.upstream_label, name: first.upstream });
  return `${relatedVerbs(end)} ${service}`;
}
const relatedVerbs = (end: PanelEnd) => capital(joinVerbs(end.rows.map((r) => r.rel.downstream_verb)));

// The thing and the service of an end, from whichever page the panel opened on.
export function relatedParties(end: PanelEnd, subject: { kind: SubjectKind; id: string }) {
  const mine = end.side === "upstream"; // this page is the service
  const first = end.rows[0]!.rel;
  return {
    service: { id: mine ? subject.id : end.other.id, label: entityLabel({ label: first.upstream_label, name: first.upstream }) },
    thing: mine
      ? { kind: end.other.kind as SubjectKind, id: end.other.id, label: otherLabel(end.rows[0]!) }
      : { kind: first.downstream_kind as SubjectKind, id: first.downstream_id, label: entityLabel({ label: first.downstream_label, name: first.downstream }) },
  };
}

export type RelatedActions = {
  busy: boolean;
  mayWrite: (row: PanelRow) => boolean;
  canManage: (row: PanelRow) => boolean;
  detail: (row: PanelRow) => string | undefined;
  freshness: (row: PanelRow) => FreshnessState;
  // Whether the other end's gate holds this component right now.
  holding?: (row: PanelRow) => boolean;
  onEnd: (row: PanelRow) => void;
  onManage: (row: PanelRow) => void;
  // The server's refusal of the last End or Manage, in plain words.
  refusal?: string | null;
};

export function EndPanel(props: {
  end: PanelEnd;
  subject: { kind: SubjectKind; id: string };
  range: TimeRange;
  actions: RelatedActions;
  now: number;
  // True while the panel is on its way out, so the drawer plays its exit.
  closing?: boolean;
  onClose: () => void;
}): JSX.Element {
  // The relationships that carry data frame the panel as what a service
  // reports; a row with none is about the other end alone.
  const data = () => dataEnd(props.end);
  const who = () => {
    const d = data();
    if (d) return relatedParties(d, props.subject);
    const other = props.end.rows[0]!;
    return { service: undefined, thing: { kind: other.other.kind as SubjectKind, id: other.other.id, label: otherLabel(other) } };
  };
  const owner = () => ({ kind: who().thing.kind, id: who().thing.id });
  const service = () => who().service?.id;
  // The thing's place, its system or location, beside its name: read for the
  // thing itself, so the title is the same opened from either end.
  const address = useOwnerAddress(() => true);
  const path = useOwnerPath(() => true);
  // The same reads the sections below make: one answer each, so the panel can
  // say "nothing yet" only when all three came back empty.
  const values = useRead(reportedValuesQuery, () => !!service() && ([service()!, owner()] as const), { retry: false });
  const events = useRead(reportedEventsQuery, () => !!service() && ([service()!, props.range, owner()] as const), { retry: false });
  const logs = useRead(reportedLogsQuery, () => !!service() && ([service()!, props.range, owner()] as const), { retry: false });
  const settled = () => !!service() && !values.isPending && !events.isPending && !logs.isPending;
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
    const id = service();
    if (!id) return;
    void revalidated([reportedValuesQuery.keyFor(id, owner()), reportedEventsQuery.keyFor(id, props.range, owner()), reportedLogsQuery.keyFor(id, props.range, owner())]);
  };
  return (
    <Drawer
      open={!props.closing}
      wide
      onClose={props.onClose}
      title={<SystemName label={who().thing.label} address={address(who().thing.kind, who().thing.id)} />}
      headerExtra={
        <a
          class="link link-hover inline-flex items-center gap-1 text-sm"
          href={withBase(endHref(who().thing.kind, who().thing.id))}
          aria-label={`Open ${who().thing.label}`}
          data-testid="related-open-page"
        >
          Open page
          <ArrowUpRight size={14} />
        </a>
      }
    >
      <div data-testid="related-panel" class="flex flex-col gap-4 text-sm">
        <Rail end={props.end} actions={props.actions} />
        {/* The header names the nearest place and may cut a long one; the whole path is here. */}
        <Show when={path(who().thing.kind, who().thing.id)}>
          {(p) => <p data-testid="related-where" class="-mt-2 text-xs text-muted">{p()}</p>}
        </Show>
        <Show when={data() && who().service}>
          {(svc) => (
            <p data-testid="related-line" class="text-base-content/80">
              {relatedVerbs(data()!)}{" "}
              <a data-testid="related-service" class="font-medium underline decoration-base-content/40 underline-offset-2 hover:decoration-current" href={withBase(endHref("component", svc().id))}>{svc().label}</a>
            </p>
          )}
        </Show>
        <Show when={failure()}>
          {(err) => (
            <div role="alert" data-testid="related-failed" class="flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read what this service reports: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={retry}>Retry</Button>
            </div>
          )}
        </Show>
        <Show when={unreadable()}>
          <p class="text-xs text-muted">You may not view what this service reports.</p>
        </Show>
        <Show when={!unreadable() && service()}>
          {(id) => (
            <>
              <ReportedValues component={id()} owner={owner()} />
              <ReportedEvents component={id()} range={props.range} owner={owner()} />
              <Show when={nothing()}>
                <p data-testid="related-nothing" class="text-xs text-muted">Nothing reported yet.</p>
              </Show>
            </>
          )}
        </Show>
        <section class="flex flex-col gap-1.5" data-testid="related-relationships">
          <Show
            when={data()}
            fallback={<Eyebrow label="Relationships" hint="Each relationship that joins the two, from this page's side, and the outlet or port it is on. Ending one keeps it in the history." />}
          >
            <Eyebrow label="IDs and relationships" hint="The ID the service knows this by, and each relationship that joins them. Ending one stops values landing here; what already landed stays." />
          </Show>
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
                            {/* The top line says how the service is joined. A line says it only to tell lines apart. */}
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
                      <For each={line.rows.map(rowMark).filter((m): m is NonNullable<ReturnType<typeof rowMark>> => !!m)}>
                        {(m) => (
                          <Tooltip as="span" tabIndex={0} data-testid="relationship-mark" class="badge badge-error badge-sm badge-outline ml-2 whitespace-nowrap" content={m.tip}>
                            {m.text}
                          </Tooltip>
                        )}
                      </For>
                      <Show when={line.rows.some((r) => props.actions.holding?.(r))}>
                        <span data-testid="relationship-holding" class="badge badge-error badge-sm badge-outline ml-2 whitespace-nowrap">holding this</span>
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

// The relationships of one thing, one line for each ID the service knows it by:
// relationships that share an ID (observed and managed under one) share a line.
// A relationship with no ID (on a port, on an outlet, or on nothing) keeps a
// line of its own.
function idLines(rows: PanelRow[]): { rows: PanelRow[] }[] {
  const out = new Map<string, { rows: PanelRow[] }>();
  for (const r of rows) {
    const key = instanceTip(r) ? `id\u0000${r.instance}` : `rel\u0000${r.rel.id}`;
    const at = out.get(key);
    if (at) at.rows.push(r);
    else out.set(key, { rows: [r] });
  }
  return [...out.values()];
}

// The panel's rail, at its foot where the house keeps its actions: End for each
// relationship the reader may end (the destructive side, at the left) and Manage
// where the service can also manage the thing. A reader who may do neither gets
// no rail. It draws nothing here: it tells the Drawer what its buttons do.
function Rail(props: { end: PanelEnd; actions: RelatedActions }): JSX.Element {
  const a = () => props.actions;
  const many = () => props.end.rows.filter(a().mayWrite).length > 1;
  useFormActions().bind({
    busy: () => a().busy,
    destructives: () =>
      props.end.rows.filter(a().mayWrite).map((row) => {
        const detail = a().detail(row);
        const twin = props.end.rows.filter((r) => r.rel.type === row.rel.type).length > 1;
        return {
          label: many() ? `End ${row.rel.type}${twin && row.instance ? ` (${row.instance})` : ""}` : "End",
          ariaLabel: `End: ${sentence(row, detail)}`,
          icon: X,
          onClick: () => a().onEnd(row),
        };
      }),
    secondaries: () =>
      props.end.rows.filter(a().canManage).map((row) => ({
        label: "Manage",
        ariaLabel: `Manage ${otherLabel(row)}${a().detail(row) ? ` (${a().detail(row)})` : ""}`,
        icon: Plus,
        onClick: () => a().onManage(row),
      })),
  });
  return null;
}

// The panel of a record the service heard of that is not joined to anything: its
// ID, how often and when it was heard, the value names it carried, and Relate.
// The seam for what it carried is the section below the facts: a later change
// (#3760) puts the values there.
export function UnmatchedPanel(props: { record: UnmatchedRecord; now: number; relate: JSX.Element; closing?: boolean; onClose: () => void; values?: JSX.Element }): JSX.Element {
  const u = () => props.record;
  return (
    <Drawer open={!props.closing} onClose={props.onClose} title={<span class="font-data text-sm">{u().value}</span>}>
      <div data-testid="related-panel" class="flex flex-col gap-4 text-sm">
        <p class="text-base-content/80">Not joined to a system or component yet. Its values land nowhere until you relate it.</p>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-xs">
          <dt class="text-faint">ID</dt>
          <dd class="font-data break-all">{u().value}</dd>
          <dt class="text-faint">Kind of ID</dt>
          <dd class="font-data">{u().key}</dd>
          <dt class="text-faint">Heard</dt>
          <dd class="tabular-nums">{u().count} {u().count === 1 ? "time" : "times"}</dd>
          <dt class="text-faint">First heard</dt>
          <dd>{rel(u().first_heard_at, props.now)}</dd>
          <dt class="text-faint">Last heard</dt>
          <dd>{rel(u().last_heard_at, props.now)}</dd>
        </dl>
        <Show when={(u().keys_carried ?? []).length > 0}>
          <section class="flex flex-col gap-1.5">
            <Eyebrow label="Values it carried" />
            <span class="flex flex-wrap gap-1">
              <For each={u().keys_carried ?? []}>{(k) => <span class="badge badge-ghost badge-sm font-data">{k}</span>}</For>
            </span>
          </section>
        </Show>
        {props.values}
        {props.relate}
      </div>
    </Drawer>
  );
}
