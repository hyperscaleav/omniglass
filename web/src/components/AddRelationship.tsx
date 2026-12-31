import { For, Show, createMemo, createSignal, onSettled } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";

import Button from "./Button";
import InfoTip from "./InfoTip";
import ListProblems, { noneWords, type Listed } from "./ListProblems";
import { Check, X } from "./icons";
import { useRead, revalidated } from "../lib/read";
import { componentsQuery } from "../lib/components";
import { CONNECTION_KINDS } from "../lib/connections.gen";
import { entityLabel } from "../lib/entities";
import { addDependency, dependenciesQuery, dependencyChoices, refusalWords } from "../lib/dependencies";
import { addConnection, subjectRelationshipsQuery } from "../lib/relationships";

// AddRelationship is the form that joins a component to one it relies on (#2428, #4036,
// #4165). It opens on what joins the two, then the other component, then the outlet or
// port it comes from. It offers the kinds of connection the catalog has, and a host: what
// a platform manages or schedules comes from its records. The server stays the authority:
// a loop, a component joined to itself, one already there, a missing outlet or a missing
// right is refused, and its reason shows here.
const HOST = "host";
// What a person adds most, first.
const KINDS = [...CONNECTION_KINDS].sort((a, b) => Number(b.portRequired) - Number(a.portRequired) || Number(b.name === "network-link") - Number(a.name === "network-link"));

export default function AddRelationship(props: { component: string; onClose: () => void }): JSX.Element {
  const components = useRead(componentsQuery);
  const [kind, setKind] = createSignal(KINDS[0]!.name);
  const [query, setQuery] = createSignal("");
  const [picked, setPicked] = createSignal("");
  const [port, setPort] = createSignal("");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const lists = (): Listed[] => [["components", components]];
  const cable = () => KINDS.find((k) => k.name === kind());
  const portName = () => { const w = cable()?.portWord ?? ""; return w && w[0]!.toUpperCase() + w.slice(1); };
  const choices = createMemo(() => dependencyChoices(components.data ?? [], props.component, query()));
  const ready = () => !!picked() && (!cable()?.portRequired || !!port().trim());

  let first: HTMLSelectElement | undefined;
  onSettled(() => first?.focus());

  async function add() {
    if (!ready()) return;
    setBusy(true);
    setRefusal(null);
    try {
      if (kind() === HOST) await addDependency(props.component, picked(), HOST);
      else await addConnection(props.component, picked(), kind(), port().trim());
      props.onClose();
      await revalidated([dependenciesQuery.keyFor(props.component), subjectRelationshipsQuery.keyFor("component", props.component)]);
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
        <select ref={first} class="select select-bordered select-sm w-auto" aria-label="Relationship" value={kind()} onChange={(e) => { setKind(e.currentTarget.value); setPort(""); }}>
          <For each={KINDS}>{(k) => <option value={k.name}>{k.label}</option>}</For>
          <option value={HOST}>Host</option>
        </select>
        <InfoTip label="Relationship" text="Pick the component this one relies on: the PDU that powers it, the switch it is plugged into, the source of its picture or sound, or the machine it runs on. A connection is made with update and command rights on both components." />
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
          <option value="">{choices().length === 0 ? noneWords(lists(), "No component matches") : `Pick a component (${choices().length})…`}</option>
          <For each={choices()}>{(c) => <option value={c.id}>{entityLabel(c)}</option>}</For>
        </select>
        <Show when={cable()}>
          {(k) => <input class="input input-bordered input-sm w-28 font-data" placeholder={k().portRequired ? portName() : `${portName()} (optional)`} aria-label={portName()} value={port()} onInput={(e) => setPort(e.currentTarget.value)} />}
        </Show>
        <span class="flex items-center gap-1.5">
          <Button size="sm" intent="action" icon={Check} loading={busy()} disabled={!ready()} onClick={() => void add()}>Add relationship</Button>
          <Button reads square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={() => props.onClose()} />
        </span>
      </div>
      <ListProblems reads={lists()} />
      <Show when={refusal()}>
        {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
      </Show>
    </div>
  );
}
