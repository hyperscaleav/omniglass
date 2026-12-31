import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import { addMemberSystem, memberSystemsKeys, memberSystemsQuery, removeMemberSystem } from "../lib/member_systems";
import { systemsQuery } from "../lib/systems";
import { systemHealthKeys } from "../lib/health";
import { childChangeable } from "../lib/child_slots";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { withBase } from "../lib/base";
import Button from "./Button";
import LoadFailed from "./LoadFailed";
import { Check, X } from "./icons";

// NoSlotSystems (#4569): the systems in this one that fill no slot, added and
// taken out here. canUpdate is the panel's edit mode and system:update; a
// system the person cannot change is offered disabled, and has no remove.
export default function NoSlotSystems(props: { system: string; canUpdate: boolean }): JSX.Element {
  const q = useRead(memberSystemsQuery, () => [props.system] as const, { refetchOnFocus: false });
  const systems = useRead(systemsQuery);
  const [picked, setPicked] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal("");

  const loose = () => (q.data ?? []).filter((m) => !m.slot);
  const changeable = (id: string | undefined) => childChangeable((systems.data ?? []).find((s) => s.id === id));
  const options = () => {
    const here = new Set([props.system, ...(q.data ?? []).map((m) => m.id)]);
    return (systems.data ?? [])
      .filter((s) => !here.has(s.id) && s.name !== props.system)
      .map((s) => ({ id: s.id, label: childChangeable(s) ? entityLabel(s) : `${entityLabel(s)} (you cannot change it)`, disabled: !childChangeable(s) }))
      .sort((a, b) => Number(a.disabled) - Number(b.disabled) || a.label.localeCompare(b.label));
  };

  async function run(write: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await write();
      setPicked("");
    } catch (e) {
      setError(describeError(e));
    } finally {
      await revalidated([...memberSystemsKeys(props.system), ...systemHealthKeys(props.system)]);
      setBusy(false);
    }
  }

  return (
    <div class="flex flex-col gap-2" data-testid="no-slot-systems">
      <span class="eyebrow">Systems with no slot</span>
      <Show when={q.error}>
        <LoadFailed what="systems" error={q.error} retrying={q.isFetching} onRetry={() => q.refetch()} />
      </Show>
      <Show when={!q.isLoading && !q.error && !loose().length}>
        <p class="text-sm text-faint">None.</p>
      </Show>
      <Show when={loose().length}>
        <ul class="overflow-hidden rounded-box border border-base-300">
          <For each={loose()} keyed={(m) => m.id || m.name}>
            {(m) => (
              <li class="flex items-center gap-2 border-t border-base-300 px-3 py-2 text-sm first:border-t-0">
                <Show when={m().id} fallback={<span class="min-w-0 flex-1 truncate">{entityLabel(m())}</span>}>
                  <a href={withBase(`/systems/${m().id}`)} class="min-w-0 flex-1 truncate underline-offset-2 hover:underline">{entityLabel(m())}</a>
                </Show>
                <Show when={props.canUpdate && m().id && changeable(m().id)}>
                  <Button intent="bare" class="inline-flex shrink-0 opacity-60 hover:opacity-100" label={`Take ${entityLabel(m())} out`} disabled={busy()} onClick={() => void run(() => removeMemberSystem(props.system, m().id!))}>
                    <X size={13} />
                  </Button>
                </Show>
              </li>
            )}
          </For>
        </ul>
      </Show>
      <Show when={props.canUpdate && systems.data}>
        <div class="flex items-center gap-1.5">
          <select class="select select-bordered select-sm min-w-0 flex-1" aria-label="System to add" value={picked()} onChange={(e) => setPicked(e.currentTarget.value)}>
            <option value="">Add a system…</option>
            <For each={options()} keyed={(o) => o.id}>
              {(o) => <option value={o().id} disabled={o().disabled}>{o().label}</option>}
            </For>
          </select>
          <Button square size="sm" intent="action" icon={Check} label="Add system" title="Add" disabled={busy() || !picked()} onClick={() => void run(() => addMemberSystem(props.system, picked()))} />
        </div>
      </Show>
      <Show when={error()}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{error()}</span></div>
      </Show>
    </div>
  );
}
