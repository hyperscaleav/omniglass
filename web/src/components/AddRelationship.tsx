import { For, Show, createMemo, createSignal, onSettled } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";

import Button from "./Button";
import { Check, X } from "./icons";
import { useRead, revalidated } from "../lib/read";
import { componentsQuery } from "../lib/components";
import { entityLabel } from "../lib/entities";
import { DEPENDENCY_KINDS, DEPENDENCY_WORDS } from "../lib/joined";
import { SIGNAL_ROLES, addDependency, dependenciesQuery, dependencyChoices, refusalWords, type DependencyKind, type SignalRole } from "../lib/dependencies";

// AddRelationship is the form that joins a component to one it relies on
// (#2428, #4036). It opens on how the two are joined, in the words the table says
// it, then the other component, then the outlet, port or role. It offers the four
// kinds a person adds by hand: what a platform manages or schedules comes from its
// records. The server stays the authority: a loop, a component joined to itself,
// one already there or a missing outlet is refused, and its reason shows here.
export default function AddRelationship(props: { component: string; onClose: () => void }): JSX.Element {
  const components = useRead(componentsQuery);
  const [kind, setKind] = createSignal<DependencyKind>("power");
  const [query, setQuery] = createSignal("");
  const [picked, setPicked] = createSignal("");
  const [outlet, setOutlet] = createSignal("");
  const [port, setPort] = createSignal("");
  const [role, setRole] = createSignal<SignalRole>("media");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const choices = createMemo(() => dependencyChoices(components.data ?? [], props.component, query()));
  const ready = () => !!picked() && (kind() !== "power" || !!outlet().trim());

  let first: HTMLSelectElement | undefined;
  onSettled(() => first?.focus());

  async function add() {
    if (!ready()) return;
    setBusy(true);
    setRefusal(null);
    try {
      await addDependency(props.component, picked(), kind(), outlet().trim(), port().trim(), role());
      props.onClose();
      await revalidated(dependenciesQuery.keyFor(props.component));
    } catch (e) {
      setRefusal(refusalWords(e));
      if ((e as { status?: number } | null)?.status === 404) void revalidate(componentsQuery.key);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div data-testid="relationship-form" class="mt-3 flex flex-col gap-1.5 rounded-field border border-base-300 bg-base-200/60 p-2.5">
      <div class="flex flex-wrap items-center gap-1.5">
        <select ref={first} class="select select-bordered select-sm w-auto" aria-label="Relationship" value={kind()} onChange={(e) => setKind(e.currentTarget.value as DependencyKind)}>
          <For each={DEPENDENCY_KINDS}>{(k) => <option value={k}>{DEPENDENCY_WORDS[k].up.verb}</option>}</For>
        </select>
        <input
          type="search"
          class="input input-bordered input-sm w-44 font-data"
          placeholder="filter components"
          aria-label="Filter components"
          value={query()}
          onInput={(e) => {
            setQuery(e.currentTarget.value);
            setPicked("");
          }}
        />
        <select class="select select-bordered select-sm min-w-48 max-w-xs flex-1" aria-label="Component" value={picked()} onChange={(e) => setPicked(e.currentTarget.value)}>
          <option value="">{choices().length === 0 ? "No component matches" : `Pick a component (${choices().length})…`}</option>
          <For each={choices()}>{(c) => <option value={c.id}>{entityLabel(c)}</option>}</For>
        </select>
        <Show when={kind() === "power"}>
          <input class="input input-bordered input-sm w-24 font-data" placeholder="Outlet" aria-label="Outlet" value={outlet()} onInput={(e) => setOutlet(e.currentTarget.value)} />
        </Show>
        <Show when={kind() === "path"}>
          <input class="input input-bordered input-sm w-28 font-data" placeholder="Port (optional)" aria-label="Port" value={port()} onInput={(e) => setPort(e.currentTarget.value)} />
        </Show>
        <Show when={kind() === "signal"}>
          <select class="select select-bordered select-sm w-auto" aria-label="Signal role" value={role()} onChange={(e) => setRole(e.currentTarget.value as SignalRole)}>
            <For each={SIGNAL_ROLES}>{(r) => <option value={r.role}>{r.label}</option>}</For>
          </select>
        </Show>
        <span class="flex items-center gap-1.5">
          <Button size="sm" intent="action" icon={Check} loading={busy()} disabled={!ready()} onClick={() => void add()}>Add relationship</Button>
          <Button reads square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={() => props.onClose()} />
        </span>
      </div>
      <Show when={refusal()}>
        {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
      </Show>
    </div>
  );
}
