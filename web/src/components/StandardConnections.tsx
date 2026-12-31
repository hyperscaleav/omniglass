import { For, Show, createEffect, createMemo, createSignal, untrack, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";

import Button from "./Button";
import ConnectionIcon, { pointsSomewhere } from "./ConnectionIcon";
import LoadFailed from "./LoadFailed";
import Tooltip from "./ui/Tooltip";
import { Check, Pencil, Plus, Trash, X } from "./icons";
import { useMe, can } from "../lib/auth";
import { BladeEditContext } from "../lib/blades";
import { confirmAction } from "../lib/confirm";
import { CONNECTION_KINDS } from "../lib/connections.gen";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { useRead } from "../lib/read";
import {
  changeConnectionPorts,
  declareConnection,
  kindLabel,
  kindOf,
  portText,
  standardConnectionsQuery,
  withdrawConnection,
  type DeclaredConnection,
} from "../lib/standard_connections";
import { standardSlotsQuery, type DeclaredSlot } from "../lib/system_slots";

// StandardConnections is the standard blade's panel for the connections every
// system built to the standard should have (#3809): from a position in one slot
// to a position in another. Writes are immediate and gated on edit mode, the
// same rule as the slots above it.

type End = DeclaredConnection["from"];

// A slot with more than one position names which one.
const positions = (slot: DeclaredSlot | undefined): number =>
  slot ? slot.capacity ?? Math.max(slot.quorum, slot.position_labels?.length ?? 0, 2) : 1;

const slotName = (e: End): string => entityLabel({ name: e.slot, label: e.slot_label });

const positionName = (slot: DeclaredSlot | undefined, n: number): string => slot?.position_labels?.[n - 1] ?? String(n);

export default function StandardConnections(props: { namespace: string; id: string; official: boolean }): JSX.Element {
  const me = useMe();
  const ref = () => ({ namespace: props.namespace, id: props.id });
  const q = useRead(standardConnectionsQuery, () => [props.id, props.namespace] as const, { refetchOnFocus: false });
  const slotsQ = useRead(standardSlotsQuery, () => [props.id, props.namespace] as const, { refetchOnFocus: false });
  const rows = createMemo<DeclaredConnection[]>(() => [...(q.data ?? [])]);
  // Only a slot that holds components has anything to connect.
  const slots = createMemo(() => (slotsQ.data ?? []).filter((s) => s.holds === "components"));
  const slotNamed = (name: string) => slots().find((s) => s.name === name);

  const blade = useContext(BladeEditContext) ?? undefined;
  const editing = () => !!blade?.editing() && !props.official;
  const canDeclare = () => editing() && can(me.data, "standard", "update");
  const canWithdraw = () => editing() && can(me.data, "standard", "delete");

  const [err, setErr] = createSignal<string | null>(null);
  const [open, setOpen] = createSignal<string | null>(null);
  createEffect(editing, (now, was) => {
    if (was && !now) {
      setOpen(null);
      setErr(null);
    }
  });
  const refresh = () => revalidate(standardConnectionsQuery.keyFor(props.id, props.namespace));

  async function run(act: () => Promise<void>): Promise<boolean> {
    setErr(null);
    try {
      await act();
      await refresh();
      return true;
    } catch (e) {
      setErr(describeError(e));
      return false;
    }
  }

  async function withdraw(c: DeclaredConnection) {
    const title = `Withdraw the ${kindLabel(c.kind)} into ${slotName(c.to)}?`;
    if (!(await confirmAction({ title, body: "Each built system shows the removal, to apply.", confirmLabel: "Withdraw connection", tone: "danger" }))) return;
    await run(() => withdrawConnection(ref(), c.id));
  }

  const endText = (kind: string, e: End): string => {
    const slot = slotNamed(e.slot);
    const which = positions(slot) > 1 ? ` ${positionName(slot, e.position)}` : "";
    return [`${slotName(e)}${which}`, portText(kind, e.port)].filter(Boolean).join(", ");
  };

  return (
    <div class="flex flex-col gap-2" data-testid="standard-connections">
      <span class="eyebrow">Connections</span>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{err()}</span></div>
      </Show>
      <Show when={q.error}>
        <LoadFailed what="connections" error={q.error} retrying={q.isFetching} onRetry={() => q.refetch()} />
      </Show>
      <Show when={!q.isLoading && !q.error && !rows().length}>
        <p class="text-sm text-faint">This standard declares no connections.</p>
      </Show>
      <Show when={rows().length}>
        <div class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={rows()} keyed={(x) => x.id}>
            {(c) => (
              <div class="flex flex-col gap-2 px-3 py-2">
                <div class="flex items-center gap-2 text-sm">
                  <Tooltip as="span" class="text-muted" content={kindLabel(c().kind)}>
                    <ConnectionIcon way={c().kind} />
                    <span class="sr-only">{kindLabel(c().kind)}</span>
                  </Tooltip>
                  <span class="min-w-0 flex-1">
                    {endText(c().kind, c().from)}
                    <span class="px-1.5 text-faint">{pointsSomewhere(c().kind) ? "→" : "–"}</span>
                    {endText(c().kind, c().to)}
                  </span>
                  <Show when={canDeclare()}>
                    <Button square size="xs" icon={Pencil} label={`Change ports into ${c().to.slot}`} title="Change ports" onClick={() => setOpen(c().id)} />
                  </Show>
                  <Show when={canWithdraw()}>
                    <Button square size="xs" icon={Trash} label={`Withdraw connection into ${c().to.slot}`} title="Withdraw" onClick={() => void withdraw(c())} />
                  </Show>
                </div>
                <Show when={open() === c().id && canDeclare()}>
                  <PortsForm
                    connection={c()}
                    onSave={async (body) => {
                      if (await run(() => changeConnectionPorts(ref(), c().id, body))) setOpen(null);
                    }}
                    onClose={() => setOpen(null)}
                  />
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>
      <Show when={canDeclare() && slots().length > 1}>
        <DeclareRow slots={slots()} onDeclare={(body) => run(() => declareConnection(ref(), body))} />
      </Show>
    </div>
  );
}

function PortsForm(p: {
  connection: DeclaredConnection;
  onSave: (body: { from_port?: string; to_port?: string }) => void;
  onClose: () => void;
}): JSX.Element {
  // What the form opened with: a later read does not rewrite what is typed.
  const opened = untrack(() => ({ from: p.connection.from.port ?? "", to: p.connection.to.port ?? "" }));
  const [from, setFrom] = createSignal(opened.from);
  const [to, setTo] = createSignal(opened.to);
  const save = () => {
    const body: { from_port?: string; to_port?: string } = {};
    if (from().trim() !== opened.from) body.from_port = from().trim();
    if (to().trim() !== opened.to) body.to_port = to().trim();
    if (Object.keys(body).length) p.onSave(body);
    else p.onClose();
  };
  return (
    <div class="flex items-center gap-1.5">
      <input class="input input-bordered input-sm min-w-0 flex-1 font-data" aria-label="From port" placeholder="From port" value={from()} onInput={(e) => setFrom(e.currentTarget.value)} />
      <input class="input input-bordered input-sm min-w-0 flex-1 font-data" aria-label="To port" placeholder="To port" value={to()} onInput={(e) => setTo(e.currentTarget.value)} />
      <Button square size="xs" intent="action" icon={Check} label="Save ports" title="Save" onClick={save} />
      <Button reads square size="xs" icon={X} label="Cancel port edit" title="Cancel" onClick={p.onClose} />
    </div>
  );
}

type Declared = Parameters<typeof declareConnection>[1];

// DeclareRow is the dashed add row: the kind, then each end.
function DeclareRow(p: { slots: DeclaredSlot[]; onDeclare: (body: Declared) => Promise<boolean> }): JSX.Element {
  const blank = { kind: "", from_slot: "", from_position: 1, from_port: "", to_slot: "", to_position: 1, to_port: "" };
  const [draft, setDraft] = createSignal(blank);
  const set = (patch: Partial<typeof blank>) => setDraft((d) => ({ ...d, ...patch }));
  const ready = () => draft().kind && draft().from_slot && draft().to_slot;
  async function declare() {
    const d = draft();
    const body: Declared = { ...d, from_port: d.from_port.trim() || undefined, to_port: d.to_port.trim() || undefined };
    if (await p.onDeclare(body)) setDraft(blank);
  }

  const endFields = (side: "from" | "to", title: string) => {
    const slot = () => p.slots.find((s) => s.name === draft()[`${side}_slot`]);
    return (
      <div class="flex items-center gap-1.5">
        <span class="w-9 shrink-0 text-xs text-muted">{title}</span>
        <select
          class="select select-bordered select-sm min-w-0 flex-1"
          aria-label={`${title} slot`}
          value={draft()[`${side}_slot`]}
          onChange={(e) => set({ [`${side}_slot`]: e.currentTarget.value, [`${side}_position`]: 1 })}
        >
          <option value="">Slot…</option>
          <For each={p.slots}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
        </select>
        <Show when={positions(slot()) > 1}>
          <select
            class="select select-bordered select-sm w-24"
            aria-label={`${title} position`}
            value={String(draft()[`${side}_position`])}
            onChange={(e) => set({ [`${side}_position`]: Number(e.currentTarget.value) })}
          >
            <For each={Array.from({ length: positions(slot()) }, (_, i) => i + 1)}>
              {(n) => <option value={String(n)}>{positionName(slot(), n)}</option>}
            </For>
          </select>
        </Show>
        <input
          class="input input-bordered input-sm w-28 font-data"
          aria-label={`${title} port`}
          placeholder={kindOf(draft().kind)?.portWord === "outlet" && side === "from" ? "Outlet" : "Port"}
          value={draft()[`${side}_port`]}
          onInput={(e) => set({ [`${side}_port`]: e.currentTarget.value })}
        />
      </div>
    );
  };

  return (
    <div class="flex flex-col gap-1.5 rounded-box border border-dashed border-base-300 p-2.5">
      <select class="select select-bordered select-sm w-full" aria-label="Connection kind" value={draft().kind} onChange={(e) => set({ kind: e.currentTarget.value })}>
        <option value="">Declare a connection: pick a kind…</option>
        <For each={CONNECTION_KINDS}>{(k) => <option value={k.name}>{k.label}</option>}</For>
      </select>
      <Show when={draft().kind}>
        {endFields("from", "From")}
        {endFields("to", "To")}
        <div class="flex justify-end gap-1">
          <Button square size="xs" intent="action" icon={Plus} label="Declare connection" title="Declare" disabled={!ready()} onClick={() => void declare()} />
          <Button reads square size="xs" icon={X} label="Cancel connection declaration" title="Cancel" onClick={() => setDraft(blank)} />
        </div>
      </Show>
    </div>
  );
}
