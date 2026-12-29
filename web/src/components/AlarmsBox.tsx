import { Show, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";
import { alarmOfRow, type RowAlarm } from "../lib/alarm_row";
import type { Alarm } from "../lib/alarms";
import { groupByCause } from "../lib/caused";
import { describeError } from "../lib/format";
import AlarmDetail, { alarmTitle } from "./AlarmDetail";
import AlarmRows, { createFolds } from "./AlarmRows";
import Button from "./Button";
import Drawer from "./Drawer";

// How many rows show in full. Past this the list scrolls, at about the height
// of four: one line each where there is room, two where there is not.
const SHOWN_IN_FULL = 4;
const CAP = "max-h-60 overflow-y-auto @2xl:max-h-32";

const TONE: Record<string, string> = { outage: "border-error/40 bg-error/5", degraded: "border-warning/40 bg-warning/5" };

// AlarmsBox is the active alarms at the top of an Overview, on a system's page
// and a component's alike (#3203). It fits what it holds (ADR-3203): nothing at
// all while nothing is alarming, every row in full up to four, a scroll past
// that. So the sections below it move when an alarm opens or clears; that is
// accepted, because a box held open for alarms that are not there reads as a
// fault of its own.
//
// Its rows are the Alarms page's (AlarmRows, #3671): one line each, what an
// alarm caused folded under it, and a click opens the same side panel.
//
// Drawing nothing means "no active alarms", so a read that has not answered, or
// failed, says so in its place: pass no alarms (undefined) until it answers, and
// its error.
export default function AlarmsBox<T extends RowAlarm>(props: {
  alarms: T[] | undefined;
  error?: unknown;
  onRetry?: () => void;
  // The health the owner reads, which the box takes its color from: each alarm
  // wears its own severity.
  health?: string | null;
  now: number;
  // What an alarm is on, for a page that holds more than one thing. A
  // component's own page leaves it out: every alarm there is on it.
  on?: (alarm: T) => JSX.Element;
  // Where the alarm's member sits, for the side panel.
  where?: (alarm: T) => string | undefined;
  // What the page knows of an alarm beyond its row, for the side panel.
  record?: (alarm: T) => Alarm | undefined;
  // False where the reader may not see every alarm the page's owner has, so the
  // heading carries no number (#4100).
  counted?: boolean;
}): JSX.Element {
  const surface = createUniqueId();
  const folds = createFolds();
  const shown = () => props.alarms ?? [];
  const groups = createMemo(() => groupByCause(shown()));
  // An open group lifts the cap: it is the reader's own action, and a cause and
  // what it caused do not read through a slot four rows high.
  const capped = () => groups().length > SHOWN_IN_FULL && !groups().some((g) => g.caused.length > 0 && folds.isOpen(g.alarm.id));
  // The alarm in the side panel, kept as it was opened: one that clears leaves
  // the box, and its panel says so.
  const [opened, setOpened] = createSignal<T | null>(null);

  return (
    <>
      <Show when={props.error || !props.alarms}>
        <section data-testid="alarms-box-unread" class="flex flex-col gap-1.5">
          <Show when={shown().length === 0}><h2 class="eyebrow">Alarms</h2></Show>
          <Show when={props.error} fallback={<p class="text-sm text-faint">Loading…</p>}>
            <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs">
              <span>The alarms could not be read: {describeError(props.error)}</span>
              <Show when={props.onRetry}>
                <Button reads size="xs" intent="quiet" onClick={() => props.onRetry!()}>Retry</Button>
              </Show>
            </div>
          </Show>
        </section>
      </Show>
      <Show when={shown().length > 0}>
        <section data-testid="alarms-box" class={`@container flex flex-col rounded-box border pb-2 ${TONE[props.health ?? ""] ?? "border-base-300"}`}>
          {/* The count holds the folded alarms too, so none is hidden without a
              trace. */}
          <h2 class="eyebrow px-3 pb-1.5 pt-3">{(props.counted ?? true) ? `Alarms (${shown().length})` : "Alarms"}</h2>
          <div data-testid="alarms-box-list" class={capped() ? CAP : ""}>
            <AlarmRows groups={groups()} folds={folds} now={props.now} on={props.on} onOpen={(a) => setOpened(() => a)} surface={surface} causeName />
          </div>
        </section>
      </Show>
      <Show when={opened()} keyed>
        {(a) => {
          const record = props.record?.(a) ?? alarmOfRow(a);
          return (
            <Drawer open onClose={() => setOpened(null)} title={alarmTitle(record)} wide>
              <AlarmDetail alarm={record} where={props.where?.(a)} surface={`${surface}:panel`} />
            </Drawer>
          );
        }}
      </Show>
    </>
  );
}
