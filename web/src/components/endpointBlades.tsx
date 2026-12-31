import { For, Show, createMemo, createSignal } from "solid-js";
import { changedFields, hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";
import { keyPrefix, revalidated, useRead } from "../lib/read";
import { Sliders } from "./icons";
import InfoTip from "./InfoTip";
import BladeTitle from "./BladeTitle";
import EndpointDetail from "./EndpointDetail";
import DriverInputFields from "./DriverInputFields";
import {
  type Endpoint,
  type UpdateEndpoint,
  endpointsQuery,
  transportsQuery,
  createEndpoint,
  updateEndpoint,
  deleteEndpoint,
  endpointTarget,
  SECRET_STATE,
} from "../lib/endpoints";
import { reachabilityQuery } from "../lib/reachability";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { attachable, driversQuery, type Driver } from "../lib/drivers";
import { componentsQuery } from "../lib/components";
import { outpostsQuery, SERVER_PIN, outpostPlacement } from "../lib/outposts";
import { effectivePlacementQuery, inheritedLabel, type Placement } from "../lib/placement";
import { bindSelectValue } from "../lib/selectvalue";
import { entityLabel } from "../lib/entities";
import { useMe, can, canFleet } from "../lib/auth";
import { describeError } from "../lib/format";
import { type BladeDef, useBlades, useBladeEdit } from "../lib/blades";
import { confirmDelete } from "../lib/confirm";
import { whenGone } from "../lib/leave_guard";
import Unopened from "./Unopened";
import ListProblems from "./ListProblems";

// The endpoint blades, salvaged from the retired standalone page and folded
// onto the component detail's shared blade stack (an endpoint belongs to its
// component, so it surfaces as a panel there, not a top-level tab). Two kinds:
//   endpoint         the read -> edit -> save detail blade (edit outpost placement and
//                    target, Delete), addressed by the endpoint's surrogate id.
//   endpoint-create   the new-endpoint Drawer body, addressed by the OWNING
//                    component's name (an endpoint added from a component always
//                    belongs to it), so the create form pre-sets and hides the
//                    component picker.
// Both invalidate the endpoints list AND the component's reachability read after a
// write, so the component's Endpoints panel (ReachabilityPanel) refreshes. They
// deliberately never touch the components query, so the TreeList blade index stays
// stable and the blade survives on the stack (like the secret cascade blade).

function useEndpointById(id: string): () => Endpoint | null {
  const endpoints = useRead(endpointsQuery);
  return () => endpoints.data?.find((x) => x.id === id) ?? null;
}

// An outpost-placement select shared by the create and edit forms: the enrolled outposts
// plus an unassigned option. The value is the outpost's name (its address).
// SERVER_PIN is the select value for "pin this endpoint to the server" (#3513).
// Every consumer turns it into the request fields with outpostPlacement.
export { SERVER_PIN };

// useInherited is what an endpoint of this component takes when it has no pin
// of its own: the component's effective placement (#3514). With no component, or
// before the read answers, it is unknown and the choice says so without a name.
export function useInherited(component: () => string | undefined): () => Placement | undefined {
  const read = useRead(effectivePlacementQuery, () => !!component() && ([component()!] as const));
  return () => (component() ? read.data?.placement : { source: "default" });
}

export function OutpostSelect(props: { value: string; onChange: (v: string) => void; disabled?: boolean; id?: string; allowNone?: boolean; inherits?: Placement }) {
  // The list takes a fleet-wide outpost:read (#4376).
  const me = useMe();
  const outposts = useRead(outpostsQuery, () => canFleet(me.data, "outpost", "read") && ([] as const));
  // The enrolled-outpost list answers on its own schedule, and the edit face is
  // routinely on screen first, so the control takes its value through the shared
  // binder rather than a value= prop (lib/selectvalue.ts, #772).
  return (
    <>
    <select id={props.id} ref={bindSelectValue(() => props.value, () => outposts.data)} class="select select-bordered w-full" disabled={props.disabled} onChange={(e) => props.onChange(e.currentTarget.value)}>
      <Show when={props.allowNone ?? true}><option value="">{inheritedLabel(props.inherits)}</option></Show>
      <option value={SERVER_PIN}>{props.allowNone ?? true ? "The server (pinned)" : "The server"}</option>
      <For each={outposts.data}>{(n) => <option value={n.name}>{n.name}</option>}</For>
    </select>
    <ListProblems reads={[["outposts", outposts, canFleet(me.data, "outpost", "read")]]} />
    </>
  );
}

// endpointBlade renders an endpoint on the shared blade stack (same chrome and
// footer action rail as the identity blades): read-only facts, a pencil into an
// inline edit of the mutable fields (outpost placement, target), and Delete as the one
// destructive action.
export const endpointBlade: BladeDef = {
  // The whole story of an endpoint (#2436) wants the room the detail pages get.
  width: "wide",
  Title: (p) => <EndpointBladeTitle id={p.id} />,
  Body: (p) => <EndpointBladeBody id={p.id} />,
};

// The heading is the label, falling back to the derived name in the data face,
// through the one blade-heading primitive. It was a bare span until the entity
// gained a label (#613), which is the moment #581 said to switch, and it matters
// more here than anywhere: every SSH endpoint in the fleet is named `ssh`, so
// without a label two blades on two components are titled identically.
function EndpointBladeTitle(props: { id: string }): JSX.Element {
  const iface = useEndpointById(props.id);
  return <BladeTitle row={() => iface() ?? undefined} fallback="endpoint" />;
}

// EndpointBladeBody re-derives the endpoint from the live query by id (not a row
// snapshot), so an edit reflects after the invalidate. Only the outpost placement and
// the probed target are mutable (name, type, and owning component are fixed at
// creation); the edit slot seeds its inputs each time edit begins, and a Cancel
// reverts by leaving edit (the next begin re-seeds).
function EndpointBladeBody(props: { id: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const i = useEndpointById(props.id);
  // The same read, for why there is no endpoint to show.
  const endpoints = useRead(endpointsQuery);
  const [outpost, setOutpost] = createSignal("");
  const [target, setTarget] = createSignal("");
  const [label, setLabel] = createSignal("");
  // A driver-attached endpoint's inputs edit in place (#1061): the host, the
  // port, an attached secret's reference name, as the driver declares them.
  const [inputs, setInputs] = createSignal<Record<string, string>>({});
  const drivers = useRead(driversQuery);
  const declaredInputs = createMemo(() => drivers.data?.find((d) => d.name === i()?.driver)?.spec?.inputs ?? []);
  const [err, setErr] = createSignal<string | null>(null);
  // What it takes with no pin: its component's bindings (#3514).
  const inherited = useInherited(() => i()?.component_id);

  // The endpoint's held session and its ladder (#1059), off the component's
  // reachability read: the same cache entry the component's view polls, so
  // the pill moves here as it moves there, and polled here too for a blade
  // opened where nothing else polls it.
  const reach = useRead(reachabilityQuery, () => !!i()?.component_id && ([i()!.component_id!] as const), { refetchInterval: LEAF_POLL_MS });
  const held = createMemo(() => (reach.data?.endpoints ?? []).find((e) => e.endpoint === i()?.name));
  // Why the endpoint cannot use the secret an input holds, "" when it can.
  const secretState = (input: string) => SECRET_STATE[i()?.secrets?.find((s) => s.input === input)?.state ?? "ready"];
  // The secret input a refused credential is fixed through: the first one the
  // driver declares. Pointing it at a secret holding the right credential
  // moves the connection fingerprint, so the gate lifts with no retry.
  const secretInput = createMemo(() => declaredInputs().find((d) => d.kind === "secret")?.name);
  const authRefused = () => held()?.rejection?.class === "auth" && !!secretInput();
  function fixEndpoint() {
    edit.begin();
    const name = secretInput();
    if (name && authRefused()) setTimeout(() => document.getElementById(`edit-iface-input-${name}`)?.focus(), 0);
  }

  // Invalidate the endpoints list and, when the endpoint is on a component, that
  // component's reachability read, so the component's Endpoints panel refreshes.
  // Keyed on component_id (the uuid), not component (a NAME per the wire,
  // internal/api/endpoints.go): ReachabilityPanel reads the reachability query by the
  // component's uuid (#627 review finding 1), and a name-keyed invalidate here
  // missed that cache entry entirely (review round 3, regression 2).
  async function refresh(iface: Endpoint) {
    await revalidated([endpointsQuery.key, ...(iface.component_id ? [keyPrefix(reachabilityQuery, iface.component_id)] : [])]);
  }

  // Fill the drafts from the row as it stands; bound below, the slot runs this
  // on entering edit and again on reseed (#748).
  // The endpoint as the edit opened on it, which a save compares with (#4182).
  let was: ReturnType<typeof i>;
  const seedDrafts = () => {
    const iface = i();
    was = iface;
    setOutpost(iface?.pinned_to_server ? SERVER_PIN : iface?.outpost ?? "");
    setTarget(iface ? endpointTarget(iface) : "");
    // The RAW column, never entityLabel: seeding the editor with the fallback
    // would turn "no label" into a label the operator never typed.
    setLabel(iface?.label ?? "");
    setInputs({ ...(iface?.inputs ?? {}) });
    setErr(null);
  };

  async function removeEndpoint() {
    const iface = i();
    if (!iface) return;
    if (!(await confirmDelete({ kind: "endpoint", name: entityLabel(iface) }))) return;
    setErr(null);
    try {
      await deleteEndpoint(iface.id);
      // Pop just this blade (not the whole stack): a component opened as a blade
      // behind it must stay.
      blades.pop();
      await refresh(iface);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  async function save() {
    const iface = was;
    if (!iface) return;
    // Patch only the changed mutable fields. Choosing "use what it inherits" clears the
    // pin: an empty outpost for an outpost pin, pinned_to_server false for a server pin.
    const patch: UpdateEndpoint = {};
    if (outpost() === SERVER_PIN) {
      if (!iface.pinned_to_server) patch.pinned_to_server = true;
    } else if (outpost() && outpost() !== (iface.outpost ?? "")) patch.outpost = outpost();
    else if (!outpost() && iface.pinned_to_server) patch.pinned_to_server = false;
    else if (!outpost() && iface.outpost) patch.outpost = "";
    // A driver-attached endpoint's target derives from its host and port
    // inputs (edited below, #1061), so a raw target patch is a bare probe
    // endpoint's alone.
    if (!iface.driver && target().trim() !== endpointTarget(iface)) patch.params = { target: target().trim() };
    // The label is sent whenever it differs, including when it is now empty:
    // clearing one is an instruction, not an omission.
    Object.assign(patch, changedFields({ label: iface.label ?? "" }, { label: label() }));
    // A driver-attached endpoint sends only the inputs the operator changed;
    // the server validates them against the driver and re-derives in place.
    if (iface.driver) {
      // A cleared field is sent empty: the server clears an optional input
      // (its default fills it) and refuses a required one by name.
      const keys = Object.keys(inputs());
      const trimmed = (from: Record<string, unknown>) => Object.fromEntries(keys.map((k) => [k, String(from[k] ?? "").trim()]));
      const changed = changedFields(trimmed(iface.inputs ?? {}), trimmed(inputs()));
      if (hasChanges(changed)) patch.inputs = changed as Record<string, string>;
    }
    setErr(null);
    try {
      if (hasChanges(patch)) await updateEndpoint(iface.id, patch);
      await refresh(iface);
    } catch (e) {
      setErr(describeError(e));
      throw e; // keep the blade in edit mode on failure
    }
  }

  edit.bind({
    editable: () => !!i() && can(me.data, "endpoint", "update"),
    seed: seedDrafts,
    save,
    destructive: () => (i() && can(me.data, "endpoint", "delete") ? { label: "Delete", tone: "danger", onClick: removeEndpoint } : undefined),
  });

  return (
    <Show
      when={i()}
      fallback={<Unopened noun="endpoint" pending={endpoints.isPending} error={endpoints.error} retrying={endpoints.isFetching} onRetry={() => endpoints.refetch()} />}
    >
      {(iface) => (
        <div class="flex flex-col gap-4">
          <div class="flex items-center gap-3">
            <span class="text-faint"><Sliders size={22} /></span>
            <span class="badge badge-ghost badge-sm">{iface().transport}</span>
          </div>

          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>

          <Show
            when={edit.editing()}
            fallback={
              <EndpointDetail
                id={iface().id}
                host="blade"
                onFix={!edit.editing() && edit.editable() ? fixEndpoint : undefined}
                fixLabel={authRefused() ? "Edit credential" : "Edit endpoint"}
              />
            }
          >
            <div class="flex flex-col gap-3">
              <p class="text-xs text-faint">Set the label an operator reads, change who collects it, or change where the endpoint connects. The name, type, and component are fixed after creation.</p>
              <div>
                <label class="eyebrow mb-1.5 block" for="edit-iface-label">Label</label>
                <input id="edit-iface-label" autocomplete="off" class="input input-bordered w-full" value={label()} placeholder="Control processor" onInput={(e) => setLabel(e.currentTarget.value)} />
              </div>
              <div>
                <label class="eyebrow mb-1.5 block" for="edit-iface-outpost">Collected by</label>
                <OutpostSelect id="edit-iface-outpost" value={outpost()} onChange={setOutpost} inherits={inherited()} />
              </div>
              {/* A driver-attached endpoint's target is DERIVED from its inputs
                  (its host and port), so it edits through them, in place
                  (#1061): the server validates each against the driver's
                  declared inputs, and changing where a credential is sent
                  needs the editor to be able to use that credential. */}
              <Show
                when={!iface().driver}
                fallback={
                  <div class="flex flex-col gap-3">
                    <For each={declaredInputs()}>
                      {(decl) => (
                        <div>
                          <div class="mb-1.5 flex items-center gap-1.5">
                            <label class="eyebrow block" for={`edit-iface-input-${decl.name}`}>{decl.name}</label>
                            <Show when={decl.kind === "secret"}>
                              <InfoTip label={decl.name} text="The name of the secret this endpoint keeps, never its value. A name takes the nearest secret of that name to the component; an id takes that one. Pointing it at a secret that holds the right credential lifts a refusal the login was held under. Changing where a credential is sent needs you to be able to use it." />
                            </Show>
                            <Show when={secretState(decl.name)}>
                              {(state) => <span class="badge badge-soft badge-warning badge-xs">{state()}</span>}
                            </Show>
                            <Show when={decl.name === "host" || decl.name === "port"}>
                              <InfoTip label={decl.name} text="The endpoint's target derives from its host and port. Saving reconnects the endpoint on the new address, and lifts a refusal it was held under." />
                            </Show>
                          </div>
                          <input
                            id={`edit-iface-input-${decl.name}`}
                            autocomplete="off"
                            class="input input-bordered w-full font-data"
                            value={inputs()[decl.name] ?? ""}
                            placeholder={decl.kind === "secret" ? `a ${decl.secret_type ?? "secret"} secret's name or id` : decl.default ?? ""}
                            onInput={(e) => setInputs({ ...inputs(), [decl.name]: e.currentTarget.value })}
                          />
                        </div>
                      )}
                    </For>
                  </div>
                }
              >
                <div>
                  <label class="eyebrow mb-1.5 block" for="edit-iface-target">Target</label>
                  <input id="edit-iface-target" autocomplete="off" class="input input-bordered w-full font-data" value={target()} placeholder="10.0.0.1:22" onInput={(e) => setTarget(e.currentTarget.value)} />
                </div>
              </Show>
            </div>
          </Show>
        </div>
      )}
    </Show>
  );
}

// endpointCreateBlade hosts the new-endpoint form on the shared blade stack,
// addressed by the OWNING component's name. On success it invalidates the
// component's reachability read (the form already invalidates the endpoints list)
// and swaps itself for the created endpoint's detail blade.
export const endpointCreateBlade: BladeDef = {
  Title: () => <span>New endpoint</span>,
  Body: (p) => <EndpointCreateBody component={p.id} />,
};

function EndpointCreateBody(props: { component: string }): JSX.Element {
  const blades = useBlades();
  const gone = whenGone();
  return (
    <CreateEndpointForm
      component={props.component}
      onCreated={(created) => {
        void revalidate(keyPrefix(reachabilityQuery, props.component));
        if (gone()) return;
        blades.pop();
        blades.push({ kind: "endpoint", id: created.id });
      }}
    />
  );
}

// CreateEndpointForm is the new-endpoint form: transport or driver attach, owning
// component (or server-hosted), outpost placement, and the probed target. When
// `component` is set the endpoint always belongs to it, so the form pre-sets that
// component and hides the picker. On success it invalidates the list and hands the
// created endpoint to onCreated, which opens its detail blade.
export function CreateEndpointForm(props: { onCreated: (i: Endpoint) => void; component?: string }) {
  // Always fetched (not gated on `!props.component`): a preset component still
  // needs this list to resolve its uuid to a readable label below. The
  // TreeList page already warms the components read, so this reuses that cache
  // entry rather than issuing a second request.
  const components = useRead(componentsQuery);
  const componentLabel = () => {
    if (!props.component) return "";
    const match = components.data?.find((c) => c.id === props.component);
    return match ? entityLabel(match) : props.component;
  };
  // The transports come from the code registry the server ships (GET
  // /transports), so the picker can never drift from what a create refuses;
  // only the built ones are offered, since an unbuilt transport would author
  // a check no outpost can run yet.
  const transports = useRead(transportsQuery);
  const builtTransports = () => (transports.data ?? []).filter((t) => t.built);
  // Only the drivers an endpoint can take (#813, #3633) are offered.
  const drivers = useRead(driversQuery);
  const offered = () => (drivers.data ?? []).filter(attachable);
  const [mode, setMode] = createSignal<"attach" | "probe">("probe");
  const [driverName, setDriverName] = createSignal("");
  const [inputs, setInputs] = createSignal<Record<string, string>>({});
  const chosenDriver = createMemo<Driver | undefined>(() => offered().find((d) => d.name === driverName()));
  const [type, setType] = createSignal<string>("icmp");
  const [label, setLabel] = createSignal("");
  const [component, setComponent] = createSignal(props.component ?? "");
  const [outpost, setOutpost] = createSignal("");
  const inherited = useInherited(component);
  const [target, setTarget] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  // This create form is hosted on the BLADE stack, not in a Drawer, so its action
  // registers on the blade's footer slot rather than the Drawer's. Same contract
  // either way: the body declares what the button does and the shell draws it. No
  // Cancel, because a blade already has two ways out (the header close and Back)
  // and every other blade in the stack reads the same.
  useBladeEdit().bind({
    primary: () => ({
      label: mode() === "attach" ? "Attach driver" : "Create endpoint",
      onClick: () => void submit(),
      busy,
      disabled: () => mode() === "attach" && !driverName(),
    }),
  });

  async function submit() {
    // The footer button is disabled without a driver in attach mode, but the
    // form's implicit submission (Enter in the single label field) bypasses the
    // footer, so the guard lives here too.
    if (mode() === "attach" && !driverName()) return;
    setBusy(true);
    setErr(null);
    try {
      const supplied = Object.fromEntries(
        Object.entries(inputs()).map(([k, v]) => [k, v.trim()]).filter(([, v]) => v !== ""),
      );
      const created = await createEndpoint(
        mode() === "attach"
          ? {
              driver: driverName(),
              inputs: supplied,
              label: label().trim() || undefined,
              component: component() || undefined,
              ...outpostPlacement(outpost()),
            }
          : {
              transport: type(),
              label: label().trim() || undefined,
              component: component() || undefined,
              ...outpostPlacement(outpost()),
              params: target().trim() ? { target: target().trim() } : undefined,
            },
      );
      await revalidated(endpointsQuery.key);
      props.onCreated(created);
    } catch (er) {
      setErr(describeError(er));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form class="flex flex-col gap-3" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <p class="text-xs text-faint">An API on a component, named by the transport it speaks. The label is yours: say what the connection is for, since the name only says how it is reached. Its reachability task derives automatically.</p>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <div>
        <label class="eyebrow mb-1.5 block" for="new-iface-label">Label</label>
        <input id="new-iface-label" autocomplete="off" class="input input-bordered w-full" value={label()} placeholder="Control processor" onInput={(e) => setLabel(e.currentTarget.value)} disabled={busy()} />
      </div>
      <div role="tablist" class="tabs tabs-border tabs-sm">
        {/* Probe first: a bare reachability check needs no driver. Attach
            derives the endpoint from a driver's spec (#813), whose poll
            functions the outpost then collects over the transport (#814). */}
        <button type="button" role="tab" aria-selected={mode() === "probe" ? "true" : "false"} class={["tab", { "tab-active": mode() === "probe" }]} onClick={() => setMode("probe")}>Probe</button>
        <button type="button" role="tab" aria-selected={mode() === "attach" ? "true" : "false"} class={["tab", { "tab-active": mode() === "attach" }]} onClick={() => setMode("attach")}>Attach a driver</button>
      </div>
      <Show when={mode() === "probe"}>
        <div>
          <label class="eyebrow mb-1.5 block" for="new-iface-type">Transport</label>
          {/* The transport list answers after the blade opens, and a <select> keeps no
              value it has no option for, so the control takes its value through
              the shared binder (lib/selectvalue.ts, ADR-0133). */}
          <select id="new-iface-type" ref={bindSelectValue(type, builtTransports)} class="select select-bordered w-full" onChange={(e) => setType(e.currentTarget.value)} disabled={busy()}>
            <For each={builtTransports()}>{(t) => <option value={t.name}>{t.name}</option>}</For>
          </select>
        </div>
      </Show>
      <Show when={mode() === "attach"}>
        <div>
          <label class="eyebrow mb-1.5 block" for="new-iface-driver">Driver</label>
          {/* Same async-select rule as the transport picker (ADR-0133). */}
          <select id="new-iface-driver" ref={bindSelectValue(driverName, offered)} class="select select-bordered w-full" onChange={(e) => { setDriverName(e.currentTarget.value); setInputs({}); }} disabled={busy()}>
            <option value="">Pick a driver…</option>
            <For each={offered()}>{(d) => <option value={d.name}>{entityLabel(d)}</option>}</For>
          </select>
          <p class="mt-1 text-[11px] text-faint">The spec derives the transport and the endpoint's tasks; you supply only its inputs.</p>
        </div>
        <Show when={chosenDriver()}>
          {(d) => (
            <DriverInputFields
              inputs={d().spec?.inputs ?? []}
              values={inputs()}
              onChange={(name, value) => setInputs({ ...inputs(), [name]: value })}
              disabled={busy()}
              idPrefix="new-iface-input-"
            />
          )}
        </Show>
      </Show>
      <Show
        when={props.component}
        fallback={
          <div>
            <label class="eyebrow mb-1.5 block" for="new-iface-component">Component</label>
            <select id="new-iface-component" class="select select-bordered w-full" value={component()} onChange={(e) => setComponent(e.currentTarget.value)} disabled={busy()}>
              <option value="">Server-hosted (no component)</option>
              <For each={components.data}>{(c) => <option value={c.name}>{entityLabel(c)}</option>}</For>
            </select>
          </div>
        }
      >
        <div>
          <span class="eyebrow mb-1.5 block">Component</span>
          <div class="input input-bordered flex w-full items-center font-data text-sm text-base-content/70">{componentLabel()}</div>
        </div>
      </Show>
      <div>
        <label class="eyebrow mb-1.5 block" for="new-iface-outpost">Collected by</label>
        <OutpostSelect id="new-iface-outpost" value={outpost()} onChange={setOutpost} disabled={busy()} inherits={inherited()} />
      </div>
      <Show when={mode() === "probe"}>
        <div>
          <label class="eyebrow mb-1.5 block" for="new-iface-target">Target</label>
          <input id="new-iface-target" autocomplete="off" class="input input-bordered w-full font-data" value={target()} placeholder="10.0.0.1:22" onInput={(e) => setTarget(e.currentTarget.value)} disabled={busy()} />
          <p class="mt-1 text-[11px] text-faint">host:port for tcp, host for icmp.</p>
        </div>
      </Show>
    </form>
  );
}
