import { For, Show, createMemo, createSignal, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useSearchParams } from "@solidjs/router";
import AlarmDetail, { alarmTitle } from "../components/AlarmDetail";
import AlarmRows, { ALARM_GRID, alarmGrid, createFolds, type RowAlarm } from "../components/AlarmRows";
import Button from "../components/Button";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Page from "../components/Page";
import LocationPath from "../components/LocationPath";
import SubjectIcon from "../components/SubjectIcon";
import { evenWidth } from "../components/SeverityBadge";
import { ChevronDown } from "../components/icons";
import SegmentedControl from "../components/ui/SegmentedControl";
import Tooltip from "../components/ui/Tooltip";
import { rowOfAlarm } from "../lib/alarm_row";
import { alarmFilterKeys, chipsFromParams, paramsFromChips, queryFromChips, stateFromParams, type AlarmState } from "../lib/alarmqueue";
import { FLEET_ALARMS_PAGE, alarmDuration, fleetAlarmsQuery, isSystemAlarm, type Alarm } from "../lib/alarms";
import { withBase } from "../lib/base";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { groupByCause } from "../lib/caused";
import { pathOf } from "../lib/location_path";
import type { Chip } from "../lib/predicate";
import { useRead } from "../lib/read";
import { useSeverity } from "../lib/severity";

// Alarms (#2333): the fleet's alarm queue, the page an operator triages from.
// Every active alarm the caller may read, worst severity first and newest first
// within a level. Its rows are the Alarms box's (AlarmRows, #3671), one line
// each with where the thing is, inside the shared list stack (FlatList over
// ListShell and FilterBar, as the audit trail does).
//
// The filter is the address. Severity, location (a subtree), ack and snoozed
// are chips, and the chips are `?severity=&location=&ack=&snoozed=`, so the
// page handed to a colleague or to omnibot (pageSubject) reads as it was left.
// The chips narrow the queue on the server, where it is read, so a filter holds
// over a queue longer than the pages loaded; a page is FLEET_ALARMS_PAGE rows
// and "Load more" asks for the next.
//
// The state (#2426) is held in the address too, `state=active|cleared|all`: the
// queue an operator works, the history of what cleared (each row with when it
// cleared and how long it lasted), or both.
//
// A storm reads as one outage (#3102, ADR-2895): what an alarm caused is folded
// under it, counted, and out of the operator's way. An alarm whose cause is not
// on the page (another page, cleared, or on a component the reader cannot open)
// is listed after every alarm that stands on its own.
//
// A system's own alarm (#3200, #3253), a system event rule's evaluation over
// its slots together, has no component: its row names the system, and its
// actions are written to the system's routes. The slots, the rule, the full
// location and the rest are in the side panel (AlarmDetail).
//
// Live means a poll: no alarm stream exists and the ingest tail does not carry
// rule-derived transitions, so the queue refetches at the leaf cadence, and an
// acknowledge or snooze refreshes it at once (FLEET_ALARMS_PREFIX).

const SURFACE = "alarm-queue";

const STATE_OPTIONS: { value: AlarmState; label: string }[] = [
  { value: "active", label: "Open" },
  { value: "cleared", label: "Cleared" },
  { value: "all", label: "All" },
];
const STATE_WORD: Record<AlarmState, string> = { active: "active", cleared: "cleared", all: "in all" };
const EMPTY: Record<AlarmState, string> = {
  active: "No active alarms in your scope.",
  cleared: "No cleared alarms in your scope.",
  all: "No alarms in your scope.",
};

const ms = (iso: string) => new Date(iso).getTime();

// A row and the record it came from.
type QueueRow = RowAlarm & { of: Alarm };
const queueRow = (a: Alarm): QueueRow => ({ ...rowOfAlarm(a), of: a });

// A name on a row that opens its page. On a narrow row it is too small to aim
// at, and the panel the row opens has it.
const ROW_LINK = "pointer-events-none @lg:pointer-events-auto";
const NameLink = (p: { href?: string; tip?: string; children: JSX.Element }) => (
  <Show when={p.href} fallback={<>{p.children}</>}>
    {(href) => (
      <Tooltip as="a" href={withBase(href())} class={`hover:underline ${ROW_LINK}`} content={p.tip} onClick={(e: MouseEvent) => e.stopPropagation()}>{p.children}</Tooltip>
    )}
  </Show>
);

const on = (r: QueueRow) => (
  <span class="inline-flex min-w-0 items-center gap-1.5 align-bottom">
    <SubjectIcon kind={isSystemAlarm(r.of) ? "system" : "component"} />
    <NameLink href={isSystemAlarm(r.of) ? r.of.system_id && `/systems/${r.of.system_id}` : `/components/${r.of.component_id}`}>{r.component}</NameLink>
  </span>
);

// Where the thing is: the system it is in, else the locations above it. A system's own
// alarm is on the system already, so this says that it is one.
const place = (r: QueueRow) => {
  const a = r.of;
  if (isSystemAlarm(a)) return <span data-testid="alarm-system-owner">system</span>;
  const names = a.systems ?? [];
  if (names.length === 0) return <LocationPath steps={pathOf(undefined, a)} oneLine linkClass={ROW_LINK} />;
  return <For each={names}>{(name, i) => <>{i() > 0 ? ", " : ""}<NameLink href={a.system_ids?.[i()] ? `/systems/${a.system_ids[i()]}` : undefined}>{name}</NameLink></>}</For>;
};

// The columns that sort; the rows draw themselves.
const COLUMNS: FlatColumn<Alarm>[] = [
  { key: "raised", label: "Raised", sortVal: (a) => ms(a.raised_at) },
  { key: "cleared", label: "Cleared", sortVal: (a) => (a.cleared_at ? ms(a.cleared_at) : Number.MAX_SAFE_INTEGER) },
  { key: "lasted", label: "Lasted", sortVal: (a) => alarmDuration(a) },
];

export default function Alarms() {
  const scale = useSeverity();
  const [params, setParams] = useSearchParams();
  const chips = createMemo(() => chipsFromParams(params));
  const state = createMemo(() => stateFromParams(params));
  const setChips = (next: Chip[]) => {
    setPages(1);
    setParams(paramsFromChips(next, state()), { replace: true });
  };
  const setState = (next: string) => {
    setPages(1);
    setParams(paramsFromChips(chips(), next as AlarmState), { replace: true });
  };
  const [pages, setPages] = createSignal(1);

  // A new filter or page keeps the rows in view until the new ones land.
  const queue = useRead(fleetAlarmsQuery, () => [queryFromChips(chips(), state()), pages()], { refetchInterval: LEAF_POLL_MS, keepPrevious: true });
  const folds = createFolds();
  // The filter the rows on screen answer. A new filter keeps the old rows until
  // its own land; if they never do, the old ones are not its rows (#4398).
  const filter = () => JSON.stringify(queryFromChips(chips(), state()));
  const answered = createMemo<string | undefined>((prev) => (queue.data && !queue.error && !queue.isFetching ? untrack(filter) : prev));
  const alarms = () => (queue.error && answered() !== filter() ? [] : (queue.data?.alarms ?? []));
  // Reading the data ties the ages to each poll; the value is the current time.
  const now = () => {
    void queue.data;
    return Date.now();
  };
  // How many of the listed alarms are not rows of their own right now: what is
  // folded under a cause that is closed (#3896).
  const folded = (alarms: Alarm[]) =>
    groupByCause(alarms.map(queueRow)).reduce((n, g) => (folds.isOpen(g.alarm.id) ? n : n + g.caused.length), 0);
  const times = () => (state() === "active" ? "raised" : state() === "cleared" ? "cleared" : "all");

  return (
    <Page route="/alarms" fill>
    <div class="min-h-0 flex-1" data-testid="alarm-queue">
      <FlatList<Alarm>
        config={{
          entity: { name: "alarm", plural: "alarms" },
          rows: alarms,
          loading: () => queue.isLoading,
          loadingRows: 8,
          fill: true,
          error: () => queue.error,
          filterKeys: () => alarmFilterKeys(chips, () => scale().levels.map((l) => l.name)),
          filterPlaceholder: "filter by severity, location, ack, snoozed, or a component",
          chips,
          onChips: setChips,
          columns: COLUMNS,
          body: ({ rows, open, sort, onSort }) => {
            const groups = createMemo(() => groupByCause(rows().map(queueRow), "last"));
            const Sort = (p: { by: string; label: string }) => (
              <button type="button" class="inline-flex cursor-pointer items-center justify-end gap-0.5" aria-pressed={sort()?.key === p.by ? "true" : "false"} onClick={() => onSort(p.by)}>
                {p.label}
                <Show when={sort()?.key === p.by}><span class="inline-flex text-primary" style={{ transform: sort()!.dir === -1 ? "rotate(180deg)" : undefined }}><ChevronDown size={12} /></span></Show>
              </button>
            );
            return (
              <div class="@container">
                <div data-testid="alarm-head" style={alarmGrid({ on: true, place: true, times: times() })} class={["sticky top-0 z-10 hidden items-center border-b border-base-300 bg-base-200 py-2 text-xs font-semibold text-muted", ALARM_GRID]}>
                  <span class="flex gap-3"><span class="shrink-0" style={{ width: evenWidth(scale()) }}>Severity</span>Alarm</span>
                  <span>On</span>
                  <span class="hidden @4xl:block">System or location</span>
                  <Show when={times() !== "cleared"}><Sort by="raised" label="Raised" /></Show>
                  <Show when={times() !== "raised"}><Sort by="cleared" label="Cleared" /><Sort by="lasted" label="Lasted" /></Show>
                  <span />
                </div>
                <AlarmRows groups={groups()} folds={folds} now={now()} on={on} place={place} times={times()} roomy onOpen={(r) => open(r.of)} surface={SURFACE} />
              </div>
            );
          },
          get empty() { return EMPTY[state()]; },
          railExtra: () => (
            <SegmentedControl
              label="Alarm state"
              options={STATE_OPTIONS}
              value={state()}
              onChange={setState}
              size="xs"
              data-testid="alarm-state"
            />
          ),
          rowId: (a) => a.id,
          detail: (a) => ({ title: alarmTitle(a), wide: true, body: <AlarmDetail alarm={a} surface={`${SURFACE}:drawer`} /> }),
          footer: ({ shown, total, filtering, rows }) => (
            <>
              {/* No count of rows still on their way: it would read zero. */}
              <Show when={!queue.isLoading || total > 0}>
                <span data-testid="alarm-count">
                  {shown}
                  <Show when={filtering}> of {total} loaded</Show> {STATE_WORD[state()]}
                  <Show when={folded(rows)}>{(n) => <>, {n()} folded under a cause</>}</Show>
                  <Show when={queue.data?.more}>, more below</Show>
                </span>
              </Show>
              <Show when={queue.data?.more}>
                <Button reads class="min-w-28 text-xs" disabled={queue.isFetching} onClick={() => setPages(pages() + 1)}>
                  {queue.isFetching ? "Loading…" : `Load ${FLEET_ALARMS_PAGE} more`}
                </Button>
              </Show>
            </>
          ),
        }}
      />
    </div>
    </Page>
  );
}
