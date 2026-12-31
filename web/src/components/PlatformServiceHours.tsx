import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import ListProblems from "./ListProblems";
import { canChangePlatform, canFleet, useMe } from "../lib/auth";
import { entityLabel } from "../lib/entities";
import { effectiveServiceHoursQuery, hoursSummary, platformServiceHoursQuery, schedulesQuery, setPlatformServiceHours } from "../lib/schedule";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";

// PlatformServiceHours (#4172): the service hours the whole install is on
// when no location or system names one. It sits with the platform's other
// install-wide choices, on Settings. It can be replaced and never removed. Seeing it
// needs platform:read, and setting it platform:update, both from a grant over the
// whole install, as the server asks. The picker shows only while the page is
// being edited, like every other setting there.
export default function PlatformServiceHours(props: { editing: boolean }): JSX.Element {
  const me = useMe();
  const mayRead = () => canFleet(me.data, "platform", "read");
  const mayEdit = () => props.editing && canChangePlatform(me.data, "update");
  const assignment = useRead(platformServiceHoursQuery, () => mayRead() && ([] as const));
  const schedules = useRead(schedulesQuery, () => mayRead() && ([] as const));
  const current = () => (schedules.data ?? []).find((s) => s.name === assignment.data?.schedule.name);

  const [choice, setChoice] = createSignal("");
  const seeded = () => assignment.data?.schedule.name ?? "";
  const picked = () => choice() || seeded();
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  async function set() {
    setBusy(true);
    setErr(null);
    try {
      await setPlatformServiceHours(picked());
      setChoice("");
      await revalidated([platformServiceHoursQuery.key, effectiveServiceHoursQuery.key]);
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Show when={mayRead()}>
      <section data-testid="platform-service-hours" class="card border border-base-300 bg-base-200">
        <div class="card-body gap-2">
          <Eyebrow label="Service hours" hint="The schedule every location and system is in service by when nothing nearer names one. A location's or a system's own beats it. It can be replaced and never removed." />
          <Show
            when={assignment.data}
            fallback={
              <Show when={assignment.error} fallback={<span class="text-sm text-faint">Reading…</span>}>
                <div data-testid="platform-service-hours-unread"><ListProblems reads={[["service hours", assignment]]} /></div>
              </Show>
            }
          >
            {(a) => (
              <span class="flex flex-wrap items-baseline gap-x-3 text-sm">
                <span data-testid="platform-service-hours-name">{entityLabel(a().schedule)}</span>
                <Show when={current()}>
                  {(s) => (
                    <>
                      <span data-testid="platform-service-hours-hours" class="text-base-content/70">{hoursSummary(s().weekly)}</span>
                      <span data-testid="platform-service-hours-zone" class="text-faint">{s().time_zone}</span>
                    </>
                  )}
                </Show>
              </span>
            )}
          </Show>
          <Show when={err()}>
            <div role="alert" data-testid="platform-service-hours-error" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <Show when={mayEdit() && assignment.data}>
            <ListProblems reads={[["schedules", schedules]]} />
            <div class="flex flex-wrap items-center gap-2">
              <select
                aria-label="Service hours"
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
