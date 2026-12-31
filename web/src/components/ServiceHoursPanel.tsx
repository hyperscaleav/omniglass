import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import ListProblems from "./ListProblems";
import ServiceHoursLine, { useEffectiveServiceHours } from "./ServiceHoursLine";
import { entityLabel } from "../lib/entities";
import { effectiveServiceHoursQuery, removeServiceHours, schedulesQuery, setServiceHours, assignedToLabel, type OwnerKind } from "../lib/schedule";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";

// ServiceHoursPanel (#4172): the Configure tab's service hours picker for
// a location or a system. It says which schedule applies and where it was
// assigned, and lets an editor set, change or remove the service hours on this
// owner. The assignments that reach it are listed with the winner first.
export default function ServiceHoursPanel(props: { kind: OwnerKind; id: string; canEdit: boolean }): JSX.Element {
  const schedules = useRead(schedulesQuery, () => props.canEdit && ([] as const));
  const { read, effective } = useEffectiveServiceHours(() => props.kind, () => props.id);
  const own = () => (effective()?.candidates ?? []).find((c) => c.owner_kind === props.kind && c.owner_id === props.id);

  const [choice, setChoice] = createSignal("");
  const seeded = () => own()?.schedule.name ?? "";
  const picked = () => choice() || seeded();
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  async function run(act: () => Promise<unknown>) {
    setBusy(true);
    setErr(null);
    try {
      await act();
      setChoice("");
      await revalidated([effectiveServiceHoursQuery.key]);
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const noun = () => (props.kind === "location" ? "this location and beneath it" : "this system");

  return (
    <section data-testid="service-hours-panel" class="flex flex-col gap-2 pb-3">
      <Eyebrow label="Service hours" hint={`The schedule ${noun()} is in service by. A system's own beats its location's, and a nearer location beats a farther one. Nothing set means the platform's.`} />
      <ServiceHoursLine kind={props.kind} id={props.id} />
      <Show when={err()}>
        <div role="alert" data-testid="service-hours-error" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <Show when={props.canEdit}>
        <div class="flex flex-wrap items-center gap-2">
          <select
            // While a read is on its way, what it shows changes on its own, so
            // a touch then is no baseline to compare with (#4377).
            data-draft={schedules.isLoading || read.isLoading ? "kept" : undefined}
            aria-label="Service hours"
            class="select select-bordered select-sm min-w-0 flex-1"
            ref={bindSelectValue(picked, () => schedules.data)}
            disabled={busy()}
            onChange={(e) => setChoice(e.currentTarget.value)}
          >
            <option value="" disabled>Choose a schedule</option>
            <For each={schedules.data ?? []}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
          </select>
          <Button intent="action" size="sm" disabled={busy() || !picked() || picked() === seeded()} onClick={() => void run(() => setServiceHours(props.kind, props.id, picked()))}>Set schedule</Button>
          <Show when={own()}>
            <Button intent="quiet" size="sm" disabled={busy()} onClick={() => void run(() => removeServiceHours(props.kind, props.id))}>Remove</Button>
          </Show>
        </div>
        <ListProblems reads={[["schedules", schedules]]} />
      </Show>
      <Show when={(effective()?.candidates ?? []).length > 1}>
        <ul data-testid="service-hours-candidates" class="flex flex-col gap-0.5 text-sm text-base-content/70">
          <For each={effective()?.candidates ?? []}>
            {(c) => (
              <li class={c.winner ? "font-medium text-base-content" : ""}>
                {assignedToLabel(c)}: {entityLabel(c.schedule)}
              </li>
            )}
          </For>
        </ul>
      </Show>
    </section>
  );
}
