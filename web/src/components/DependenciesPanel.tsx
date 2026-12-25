import { For, Show, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";

import { revalidate } from "@solidjs/router";
import { useRead } from "../lib/read";
import Button from "./Button";
import ConfirmDialog from "./ui/ConfirmDialog";
import Eyebrow from "./Eyebrow";
import HealthBadge from "./HealthBadge";
import { Check, Plus, RefreshCw, Trash, X } from "./icons";
import { componentsQuery } from "../lib/components";
import { fleetViewQuery } from "../lib/fleet";
import { reachabilityQuery } from "../lib/reachability";
import { dotHealth, LEAF_POLL_MS } from "../lib/component_leaf";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import {
  DEPENDENCY_KINDS,
  SIGNAL_ROLES,
  acceptProposal,
  addDependency,
  disagreeing,
  dismissProposal,
  evidenceWords,
  portDown,
  proposalsQuery,
  dependenciesQuery,
  dependencyChoices,
  distantHolders,
  edgeKey,
  groupDependents,
  kindLabel,
  refusalWords,
  removeDependency,
  upstreamHolds,
  type Dependency,
  type Dependent,
  type DependencyKind,
  type Proposal,
  type SignalRole,
} from "../lib/dependencies";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { relationshipsHref } from "../lib/relationships";

// A row wraps rather than cut the name: in a side panel or on a phone its kind
// and its health go under it (#4036).
const ROW = "flex flex-wrap items-center gap-x-2 gap-y-1 px-3 py-1.5";
const NAME = "min-w-40 flex-1 break-words hover:underline";

// DependenciesPanel is a component's dependency edges (#2428, #1648), both
// ways: UPSTREAM is what this component needs (power from an outlet, a host,
// a path it is reached through) with each upstream's health and whether it is
// holding this component right now, and DOWNSTREAM is what needs this one, so
// "the switch is down, which holds these six devices" reads off the switch's
// page. Rows link to the other component.
//
// An edge is a fact about the dependent, so adding and removing are on the
// UPSTREAM list and need update on this component (canUpdate, from the page's
// own row); a downstream row is edited from the dependent's page. A viewer
// sees both lists read-only. A side with nothing in it is not drawn, and with
// nothing at all the card is only the button that adds the first (#4036). The
// server stays the authority: a cycle, a self-reference, a repeated edge or a missing outlet is refused and its
// reason shows in place, beside the form that asked.
//
// A path edge may name the upstream's port (#2875): a component plugged into
// a network switch, the port the switch's port table names. A port the switch
// reports down is marked on the row, which is what explains the component
// being dark. Below the lists, PROPOSED are the edges discovery found evidence
// for (the switch's LLDP neighbor and forwarding tables), each with the table
// entries behind it, for an operator to accept (the edge is recorded) or
// dismiss (it is not proposed again). A decision is a fact about the
// dependent, so it needs update on it (canDecide; the server is the authority
// on each one).
export default function DependenciesPanel(props: { component: string; canUpdate: boolean; canDecide?: boolean }): JSX.Element {
  const depsQ = useRead(dependenciesQuery, () => [props.component] as const, { refetchInterval: LEAF_POLL_MS });
  const components = useRead(componentsQuery);
  const view = useRead(fleetViewQuery);
  // The same read the page's collection section polls: an endpoint's gate
  // names the upstream that holds it.
  const reach = useRead(reachabilityQuery, () => [props.component] as const);
  const proposalsQ = useRead(proposalsQuery, () => [props.component] as const, { refetchInterval: LEAF_POLL_MS });
  const proposals = createMemo(() => proposalsQ.data ?? []);
  const canDecide = () => props.canDecide ?? props.canUpdate;

  const upstreams = createMemo(() => depsQ.data?.upstreams ?? []);
  const dependents = createMemo(() => depsQ.data?.dependents ?? []);
  const downstream = createMemo(() => groupDependents(dependents()));
  const hidden = () => depsQ.data?.hidden ?? 0;
  const holds = createMemo(() => upstreamHolds(reach.data));
  const further = createMemo(() => distantHolders(holds(), upstreams()));

  const labelOf = (id: string, name: string) => {
    const hit = (components.data ?? []).find((c) => c.id === id);
    return hit ? entityLabel(hit) : name;
  };
  const healthOf = (id: string) => (view.data ? (dotHealth(view.data, id) ?? undefined) : undefined);

  const [adding, setAdding] = createSignal(false);
  const [query, setQuery] = createSignal("");
  const [picked, setPicked] = createSignal("");
  const [kind, setKind] = createSignal<DependencyKind>("power");
  const [outlet, setOutlet] = createSignal("");
  const [port, setPort] = createSignal("");
  const [role, setRole] = createSignal<SignalRole>("media");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const formId = createUniqueId();

  const choices = createMemo(() => dependencyChoices(components.data ?? [], props.component, query()));
  const refresh = () => revalidate(dependenciesQuery.keyFor(props.component));
  // The one button that opens the form. It gives way to the form's own, so the
  // focus goes to the form's first field, and comes back when the form closes.
  const addId = `dep-add-${formId}`;
  const AddButton = () => <div id={addId}><Button size="xs" icon={Plus} onClick={openForm}>Add dependency</Button></div>;
  const closeForm = () => {
    setAdding(false);
    setTimeout(() => document.getElementById(addId)?.querySelector("button")?.focus(), 0);
  };
  const canAdd = () => !!picked() && (kind() !== "power" || !!outlet().trim());

  const openForm = () => {
    setAdding(true);
    setTimeout(() => document.getElementById(`dep-form-${formId}`)?.querySelector("input")?.focus(), 0);
    setQuery("");
    setPicked("");
    setOutlet("");
    setPort("");
    setRefusal(null);
  };

  async function add() {
    if (!canAdd()) return;
    setBusy(true);
    setRefusal(null);
    try {
      await addDependency(props.component, picked(), kind(), outlet().trim(), port().trim(), role());
      closeForm();
      setPicked("");
      setQuery("");
      setOutlet("");
      setPort("");
      await refresh();
    } catch (e) {
      setRefusal(refusalWords(e));
      if ((e as { status?: number } | null)?.status === 404) void revalidate(componentsQuery.key);
    } finally {
      setBusy(false);
    }
  }

  // The upstream a remove is asked of: the dialog is open while it is set, and
  // a refusal shows in the dialog, beside the button that asked.
  const [removing, setRemoving] = createSignal<Dependency | null>(null);
  const [removeRefusal, setRemoveRefusal] = createSignal<string | null>(null);

  async function remove(d: Dependency) {
    setBusy(true);
    setRemoveRefusal(null);
    try {
      await removeDependency(props.component, d.kind, d.upstream_id);
      setRemoving(null);
      await refresh();
    } catch (e) {
      setRemoveRefusal(refusalWords(e));
      if ((e as { status?: number } | null)?.status === 404) void refresh();
    } finally {
      setBusy(false);
    }
  }

  // The proposal a decision is in flight for, and a refusal keyed by the
  // proposal it answers, shown beside that proposal's buttons.
  const [deciding, setDeciding] = createSignal<string | null>(null);
  const [decisionRefusal, setDecisionRefusal] = createSignal<{ id: string; words: string } | null>(null);

  async function decide(p: Proposal, accept: boolean) {
    setDeciding(p.id);
    setDecisionRefusal(null);
    try {
      if (accept) await acceptProposal(p.id);
      else await dismissProposal(p.id);
      await Promise.all([revalidate(proposalsQuery.keyFor(props.component)), refresh()]);
    } catch (e) {
      setDecisionRefusal({ id: p.id, words: refusalWords(e) });
      if ((e as { status?: number } | null)?.status === 404 || (e as { status?: number } | null)?.status === 409) {
        void revalidate(proposalsQuery.keyFor(props.component));
      }
    } finally {
      setDeciding(null);
    }
  }

  const failure = () => depsQ.error;
  const edges = () => upstreams().length + dependents().length + hidden();
  const shown = () => !!failure() || edges() + proposals().length > 0 || (props.canUpdate && adding());

  const KindBadge = (p: { kind: DependencyKind; outlet?: string; port?: string; role?: string }) => (
    <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-sm font-data" content={DEPENDENCY_KINDS.find((k) => k.kind === p.kind)?.hint}>
      {kindLabel(p.kind)}
      <Show when={p.outlet}> · outlet {p.outlet}</Show>
      <Show when={p.port}> · port {p.port}</Show>
      <Show when={p.role}> · {p.role}</Show>
    </Tooltip>
  );

  const PortDown = (p: { d: Dependency; upstream: string }) => (
    <Show when={portDown(p.d)}>
      <Tooltip
        as="span"
        tabIndex={0}
        data-testid="dep-port-down"
        class="badge badge-error badge-sm badge-outline whitespace-nowrap"
        content={`${p.upstream} reports port ${p.d.port} down: no link, and no PoE through it. Whatever is plugged into it is dark until the port comes back.`}
      >
        port {p.d.port} down
      </Tooltip>
    </Show>
  );

  // A named port the switch reports no link on: not yet read, or not one of
  // its ports (a typo), so a down port there would explain nothing.
  const PortUnknown = (p: { d: Dependency; upstream: string }) => (
    <Show when={!!p.d.port && p.d.port_state === "unknown"}>
      <Tooltip
        as="span"
        tabIndex={0}
        data-testid="dep-port-unknown"
        class="badge badge-ghost badge-sm whitespace-nowrap text-muted"
        content={`${p.upstream} reports no link for a port named ${p.d.port}: it has not read its port table yet, or names its ports otherwise. Check the spelling against the port names its port table reads, or a port going down here will explain nothing.`}
      >
        {p.d.port}: no link reported
      </Tooltip>
    </Show>
  );

  const UpstreamRow = (p: { d: Dependency }) => (
    <li data-testid={`dep-up-${edgeKey(p.d)}`} class={ROW}>
      <a href={withBase(relationshipsHref("component", p.d.upstream_id))} class={NAME}>{labelOf(p.d.upstream_id, p.d.upstream)}</a>
      <KindBadge kind={p.d.kind} outlet={p.d.outlet} port={p.d.port} role={p.d.role} />
      <PortDown d={p.d} upstream={labelOf(p.d.upstream_id, p.d.upstream)} />
      <PortUnknown d={p.d} upstream={labelOf(p.d.upstream_id, p.d.upstream)} />
      <Show when={holds().some((h) => h.id === p.d.upstream_id)}>
        <Tooltip as="span" tabIndex={0} data-testid="dep-holding" class="badge badge-error badge-sm badge-outline" content="This upstream's gate is closed on this component's endpoints, so they are held until it opens.">holding this</Tooltip>
      </Show>
      <HealthBadge health={healthOf(p.d.upstream_id)} size="sm" />
      <Show when={props.canUpdate}>
        <Button square size="xs" icon={X} label={`Remove ${labelOf(p.d.upstream_id, p.d.upstream)} as ${p.d.kind} upstream`} title="Remove" disabled={busy()} onClick={() => { setRemoveRefusal(null); setRemoving(p.d); }} />
      </Show>
    </li>
  );

  const DownstreamRow = (p: { dep: Dependent }) => (
    <li data-testid={`dep-down-${p.dep.id}`} class={ROW}>
      <a href={withBase(relationshipsHref("component", p.dep.id))} class={NAME}>{labelOf(p.dep.id, p.dep.name)}</a>
      <For each={p.dep.edges} keyed={edgeKey}>{(e) => <><KindBadge kind={e().kind} outlet={e().outlet} port={e().port} role={e().role} /><PortDown d={e()} upstream="This component" /><PortUnknown d={e()} upstream="This component" /></>}</For>
      <HealthBadge health={healthOf(p.dep.id)} size="sm" />
    </li>
  );

  return (
    <Show
      when={shown()}
      fallback={
        <Show when={props.canUpdate && depsQ.data}>
          <AddButton />
        </Show>
      }
    >
      <section data-testid="leaf-dependencies" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          class="flex-wrap gap-y-2"
          label="Dependencies"
          hint="What this component needs and what needs it, apart from where it sits. A power edge is fed from an outlet of the upstream, a host edge is hosted by it, a path edge is reached through it, and a signal edge needs what it sends (media, audio or control). When an upstream stops answering it holds the components reached through it, and it is named as the cause when one of them stops answering too, or has no signal."
          right={
            <Show when={props.canUpdate && !adding()}><AddButton /></Show>
          }
        />
        <Show when={failure()}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its dependencies: {describeError(err())}</span>
              <Button size="xs" icon={RefreshCw} onClick={() => void refresh()}>Retry</Button>
            </div>
          )}
        </Show>

        <Show when={props.canUpdate && adding()}>
          <div id={`dep-form-${formId}`} data-testid="dep-form" class="mt-3 flex flex-col gap-1.5 rounded-field border border-base-300 bg-base-200/60 p-2.5">
            <div class="flex flex-wrap items-center gap-1.5">
              <span class="text-xs text-muted">This component depends on</span>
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
              <select
                class="select select-bordered select-sm min-w-48 max-w-xs flex-1"
                aria-label="Upstream component"
                value={picked()}
                onChange={(e) => setPicked(e.currentTarget.value)}
              >
                <option value="">{choices().length === 0 ? "No component matches" : `Pick a component (${choices().length})…`}</option>
                <For each={choices()}>{(c) => <option value={c.id}>{entityLabel(c)}</option>}</For>
              </select>
              <select class="select select-bordered select-sm w-auto" aria-label="Dependency kind" value={kind()} onChange={(e) => setKind(e.currentTarget.value as DependencyKind)}>
                <For each={DEPENDENCY_KINDS}>{(k) => <option value={k.kind}>{k.label}</option>}</For>
              </select>
              <Show when={kind() === "power"}>
                <input
                  class="input input-bordered input-sm w-24 font-data"
                  placeholder="Outlet"
                  aria-label="Outlet"
                  value={outlet()}
                  onInput={(e) => setOutlet(e.currentTarget.value)}
                />
              </Show>
              <Show when={kind() === "path"}>
                <input
                  class="input input-bordered input-sm w-28 font-data"
                  placeholder="Port (optional)"
                  aria-label="Port"
                  value={port()}
                  onInput={(e) => setPort(e.currentTarget.value)}
                />
              </Show>
              <Show when={kind() === "signal"}>
                <select class="select select-bordered select-sm w-auto" aria-label="Signal role" value={role()} onChange={(e) => setRole(e.currentTarget.value as SignalRole)}>
                  <For each={SIGNAL_ROLES}>{(r) => <option value={r.role}>{r.label}</option>}</For>
                </select>
              </Show>
              <Button size="sm" intent="action" icon={Check} loading={busy()} disabled={!canAdd()} onClick={() => void add()}>Add dependency</Button>
              <Button square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={closeForm} />
            </div>
            <Show when={refusal()}>
              {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
            </Show>
          </div>
        </Show>

        <Show when={edges() > 0}>
        <div class={["mt-3 grid gap-4", { "@3xl:grid-cols-2": upstreams().length > 0 && dependents().length + hidden() > 0 }]}>
          <Show when={upstreams().length > 0 || further().length > 0}>
          <div class="flex min-w-0 flex-col gap-1.5">
            <Eyebrow label={`Upstream${upstreams().length > 0 ? ` (${upstreams().length})` : ""}`} hint="What this component needs. If one of these is down, a power, host or path edge holds this component and explains why it stopped answering, and a signal edge explains why it has no signal. Its other alarms stand alone." />
            <Show when={upstreams().length > 0}>
              <ul data-testid="dep-upstream" class="divide-y divide-base-300 rounded-field border border-base-300">
                <For each={upstreams()} keyed={edgeKey}>{(d) => <UpstreamRow d={d()} />}</For>
              </ul>
            </Show>
            <Show when={further().length > 0}>
              <p data-testid="dep-held-through" class="text-xs text-base-content/70">
                Held through <For each={further()}>{(h, i) => <>{i() > 0 ? ", " : ""}<Show when={h.id} fallback={<>{h.name || "a deleted component"}</>}><a href={withBase(`/components/${h.id}`)} class="underline">{labelOf(h.id, h.name)}</a></Show></>}</For>, further up the chain.
              </p>
            </Show>
          </div>
          </Show>
          <Show when={dependents().length + hidden() > 0}>
          <div class="flex min-w-0 flex-col gap-1.5">
            <Eyebrow label={`Downstream (${downstream().length + hidden()})`} hint="What needs this component. If this one goes down, it holds those on power, host and path edges and explains why they stopped answering, and explains why those on signal edges have no signal. Their other alarms stand alone." />
            <ul data-testid="dep-downstream" class="divide-y divide-base-300 rounded-field border border-base-300">
              <For each={downstream()} keyed={(dep) => dep.id}>{(dep) => <DownstreamRow dep={dep()} />}</For>
              <Show when={hidden() > 0}>
                <li class="px-3 py-1.5 text-xs text-muted">and {hidden()} more you cannot see</li>
              </Show>
            </ul>
          </div>
          </Show>
        </div>
        </Show>

        <Show when={proposals().length > 0}>
          <div class="mt-4 flex flex-col gap-1.5">
            <Eyebrow
              label="Proposed"
              hint="Edges discovery found evidence for and nobody has decided yet: a component plugged into a network switch's port, read from the switch's LLDP neighbor table (the neighbor's own name and MAC address) and its forwarding table (the MAC addresses it learned on each port). Nothing is recorded until an operator accepts one; a dismissed one is not proposed again."
              right={<span class="text-xs tabular-nums text-muted">{proposals().length} to review</span>}
            />
            <ul data-testid="dep-proposals" class="divide-y divide-base-300 rounded-field border border-dashed border-base-300">
              <For each={proposals()} keyed={(p) => p.id}>
                {(p) => {
                  const who = () => labelOf(p().component_id, p().component);
                  const on = () => labelOf(p().upstream_id, p().upstream);
                  const where = () => `${who()} on ${on()}${p().port ? ` port ${p().port}` : p().outlet ? ` outlet ${p().outlet}` : ""}`;
                  return (
                    <li data-testid={`dep-proposal-${p().id}`} class="flex flex-col gap-1 px-3 py-2">
                      <div class="flex flex-wrap items-center gap-2">
                        <span class="min-w-0 flex-1 truncate">
                          <a href={withBase(`/components/${p().component_id}`)} class="hover:underline">{who()}</a>
                          <span class="text-muted"> depends on </span>
                          <a href={withBase(`/components/${p().upstream_id}`)} class="hover:underline">{on()}</a>
                        </span>
                        <KindBadge kind={p().kind} outlet={p().outlet} port={p().port} />
                        <Show when={canDecide()}>
                          <Button size="xs" intent="action" icon={Check} label={`Accept ${where()}`} loading={deciding() === p().id} disabled={!!deciding()} onClick={() => void decide(p(), true)}>Accept</Button>
                          <Button size="xs" icon={X} label={`Dismiss ${where()}`} disabled={!!deciding()} onClick={() => void decide(p(), false)}>Dismiss</Button>
                        </Show>
                      </div>
                      <ul class="flex flex-col gap-0.5 pl-1 text-xs text-base-content/70">
                        <For each={p().evidence ?? []} keyed={(e) => `${e.table}:${e.row}:${e.field}`}>
                          {(e) => {
                            const w = evidenceWords(e());
                            return (
                              <li class="flex items-baseline gap-1.5">
                                <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-xs font-data" content={`${e().table} row ${e().row}, ${e().field}`}>{w.source}</Tooltip>
                                <span>{w.words}</span>
                              </li>
                            );
                          }}
                        </For>
                      </ul>
                      <Show when={disagreeing(p()).length > 0}>
                        <p data-testid="dep-proposal-disagrees" class="text-xs text-warning">
                          The tables disagree: an entry puts it on {disagreeing(p()).map((e) => e.port).join(", ")}. LLDP, the neighbor's own word, names port {p().port}.
                        </p>
                      </Show>
                      <Show when={decisionRefusal()?.id === p().id}>
                        <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-1.5 text-xs text-error">{decisionRefusal()!.words}</div>
                      </Show>
                    </li>
                  );
                }}
              </For>
            </ul>
          </div>
        </Show>
      <ConfirmDialog
        open={!!removing()}
        onClose={() => setRemoving(null)}
        title="Remove this dependency?"
        confirmLabel="Remove"
        confirmIcon={Trash}
        busy={busy()}
        error={removeRefusal()}
        onConfirm={() => { const d = removing(); if (d) void remove(d); }}
      >
        <Show when={removing()}>
          {(d) => (
            <p class="text-sm">
              <span class="font-semibold">{labelOf(d().upstream_id, d().upstream)}</span> stops being a {d().kind} upstream of this
              component, so when it goes down it no longer {d().kind === "signal" ? "explains" : "holds"} this one.
            </p>
          )}
        </Show>
      </ConfirmDialog>
      </section>
    </Show>
  );
}
