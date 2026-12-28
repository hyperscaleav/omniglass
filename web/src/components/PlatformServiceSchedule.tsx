import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { canFleet, can, useMe } from "../lib/auth";
import { entityLabel } from "../lib/entities";
import { effectiveServiceScheduleQuery, hoursSummary, platformServiceScheduleQuery, serviceSchedulesQuery, setPlatformServiceSchedule } from "../lib/service_schedule";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";

// PlatformServiceSchedule (#4172): the service schedule the whole install is on
// when no location or system names one. It sits with the platform's other
// install-wide choices, on Settings. It can be replaced and never removed. Whoever
// may read the platform sees it; setting it needs platform:update held over the
// whole install, the same pair the server asks.
export default function PlatformServiceSchedule(): JSX.Element {
  const me = useMe();
  const mayRead = () => can(me.data, "platform", "read");
  const mayEdit = () => can(me.data, "platform", "update") && canFleet(me.data, "platform", "update");
  const assignment = useRead(platformServiceScheduleQuery, () => mayRead() && ([] as const));
  const schedules = useRead(serviceSchedulesQuery, () => mayRead() && ([] as const));
  const current = () => (schedules.data ?? []).find((s) => s.name === assignment.data?.service_schedule.name);

  const [choice, setChoice] = createSignal("");
  const seeded = () => assignment.data?.service_schedule.name ?? "";
  const picked = () => choice() || seeded();
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  async function set() {
    setBusy(true);
    setErr(null);
    try {
      await setPlatformServiceSchedule(picked());
      setChoice("");
      await revalidated([platformServiceScheduleQuery.key, effectiveServiceScheduleQuery.key]);
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Show when={mayRead()}>
      <section data-testid="platform-service-schedule" class="card border border-base-300 bg-base-200">
        <div class="card-body gap-2">
          <Eyebrow label="Service schedule" hint="The hours every location and system is in service when nothing nearer names a schedule. A schedule on a location or a system beats it. It can be replaced and never removed." />
          <Show
            when={assignment.data}
            fallback={
              <Show when={assignment.error} fallback={<span class="text-sm text-faint">Reading…</span>}>
                <span data-testid="platform-service-schedule-unread" class="text-sm text-faint">Could not be read</span>
              </Show>
            }
          >
            {(a) => (
              <span class="flex flex-wrap items-baseline gap-x-3 text-sm">
                <span data-testid="platform-service-schedule-name">{entityLabel(a().service_schedule)}</span>
                <Show when={current()}>
                  {(s) => (
                    <>
                      <span data-testid="platform-service-schedule-hours" class="text-base-content/70">{hoursSummary(s().weekly)}</span>
                      <span data-testid="platform-service-schedule-zone" class="text-faint">{s().time_zone}</span>
                    </>
                  )}
                </Show>
              </span>
            )}
          </Show>
          <Show when={err()}>
            <div role="alert" data-testid="platform-service-schedule-error" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <Show when={mayEdit() && assignment.data}>
            <div class="flex flex-wrap items-center gap-2">
              <select
                aria-label="Service schedule"
                class="select select-bordered select-sm min-w-0 flex-1"
                ref={bindSelectValue(picked, () => schedules.data)}
                disabled={busy()}
                onChange={(e) => setChoice(e.currentTarget.value)}
              >
                <For each={schedules.data ?? []}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
              </select>
              <Button intent="action" size="sm" disabled={busy() || !picked() || picked() === seeded()} onClick={() => void set()}>Set schedule</Button>
            </div>
          </Show>
        </div>
      </section>
    </Show>
  );
}
