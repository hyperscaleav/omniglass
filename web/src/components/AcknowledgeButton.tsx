import { Show, createSignal } from "solid-js";
import Button from "./Button";
import ActionFailure from "./ActionFailure";
import { Eye } from "./icons";
import { ALARM_TIMELINE_PREFIX, FLEET_ALARMS_PREFIX, SYSTEM_ALARMS_PREFIX, acknowledgeAlarm, componentAlarmsKeys, type AlarmOwner } from "../lib/alarms";
import { fleetViewQuery } from "../lib/fleet";
import { SYSTEM_HEALTH_PREFIX, componentHealthsQuery } from "../lib/health";
import { can, useMe } from "../lib/auth";
import { describeError } from "../lib/format";
import { mayHaveLanded } from "../api/client";
import { revalidated } from "../lib/read";

// AcknowledgeButton (#872): "I have seen this", wherever an alarm is read as
// the reason. Acknowledging is gated on its own permission, never on the
// component's update (ADR-0109): it records that the reader looked, writes
// none of the component's data, and recomputes no health. It renders nothing
// for an alarm already acknowledged or a caller who may not. A system's alarm
// (#3200) passes its owner, and the write goes to the system's route. `compact`
// draws the eye alone, named for the alarm it acts on.
export default function AcknowledgeButton(props: { componentId: string; owner?: AlarmOwner; alarm: { id: string; message?: string; acknowledged?: boolean }; allowed?: boolean; compact?: boolean }) {
  const me = useMe();
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<{ detail: string; lost: boolean } | null>(null);
  const ack = async () => {
    setBusy(true);
    setErr(null);
    try {
      await acknowledgeAlarm(props.owner ?? props.componentId, props.alarm.id);
      await revalidated([
        ...componentAlarmsKeys(props.componentId),
        fleetViewQuery.key,
        componentHealthsQuery.key,
        // The alarm queue (#2333) reads the same fact fleet-wide.
        FLEET_ALARMS_PREFIX,
        ALARM_TIMELINE_PREFIX,
        // The system page's Alarms box reads the acknowledgement from the health
        // report (#990); keyed by system, so the prefix refreshes whichever is open.
        SYSTEM_HEALTH_PREFIX,
        // The side panel of a system's own alarm reads the system's list.
        SYSTEM_ALARMS_PREFIX,
      ]);
    } catch (e) {
      setErr({ detail: describeError(e), lost: mayHaveLanded(e) });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Show when={!props.alarm.acknowledged && (props.allowed ?? can(me.data, "alarm", "acknowledge"))}>
      <Button size="xs" intent="quiet" icon={Eye} loading={busy()} square={props.compact}
        label={props.compact && props.alarm.message ? `Acknowledge ${props.alarm.message}` : undefined}
        title={props.compact ? "Acknowledge: you have seen this" : "Record that you have seen this alarm"} tipThrough={props.compact}
        onClick={() => void ack()}>Acknowledge</Button>
      <Show when={err()}>{(e) => <ActionFailure what="acknowledge" detail={e().detail} lost={e().lost} onRetry={() => void ack()} />}</Show>
    </Show>
  );
}
