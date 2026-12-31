import { For, Match, Show, Switch, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { createStore } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { revalidated, useRead } from "../lib/read";
import Button from "./Button";
import ConfirmDialog from "./ui/ConfirmDialog";
import FieldRow from "./FieldRow";
import { noneWords } from "./ListProblems";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import TreeSelect from "./TreeSelect";
import LocationSelect from "./LocationSelect";
import CreateIdentity from "./CreateIdentity";
import DriverInputFields from "./DriverInputFields";
import SecretPicker from "./SecretPicker";
import PollTest, { type PollOutcome } from "./PollTest";
import FormActionBar from "./FormActionBar";
import Picker from "./ui/Picker";
import Collapsible from "./ui/Collapsible";
import { OutpostSelect } from "./endpointBlades";
import { ArrowRight, ChevronLeft, Check, FlaskConical, Zap } from "./icons";
import {
  commitFlow,
  commitReplanning,
  driverChoices,
  emptyDraft,
  failureStep,
  inheritedLocation,
  productOption,
  replanned,
  simChoice,
  withoutSimulated,
  simOutpostFor,
  collectorOf,
  slotsFor,
  splitInputs,
  sendsItsOwnData,
  stepReady,
  stepsFor,
  undoCreated,
  saveAgain,
  PartialSave,
  type Created,
  type FlowDraft,
  type SimPlan,
  type FlowIO,
  type StepKey,
} from "../lib/add_component_flow";
import { productsQuery } from "../lib/products";
import { componentTypesQuery } from "../lib/component_types";
import { driversQuery } from "../lib/drivers";
import { systemsQuery } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { locationTypesQuery } from "../lib/location_types";
import { outpostsQuery } from "../lib/outposts";
import { locationEffectivePlacementQuery, outpostBindingsQuery, type Placement } from "../lib/placement";
import { componentsQuery, createComponent, deleteComponent } from "../lib/components";
import { endpointsQuery, createEndpoint, deleteEndpoint, updateEndpoint } from "../lib/endpoints";
import { assignSlot, systemSlotsQuery } from "../lib/system_slots";
import { fleetViewQuery } from "../lib/fleet";
import { useShowcase } from "../lib/authStatus";
import { secretsQuery } from "../lib/secrets";
import { simulationQuery, planSimComponent, simComponentPlanQuery } from "../lib/simulation";
import { bindableSystemNodes } from "../lib/members";
import { locationTreeNodes } from "../lib/location_tree";
import { bucketPhrase, createPen, nameBucket, penIncomplete } from "../lib/namegen";
import { nameRefused, useLabelDraft } from "../lib/labeldraft";
import { pathTo } from "../lib/treeselect";
import { createFormActions } from "../lib/formactions";
import { can, canFleet, useMe } from "../lib/auth";
import { NoAnswerError } from "../api/client";
import { describeError } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { useNavigate, withBase } from "../lib/base";
import { notSaved, whenGone } from "../lib/leave_guard";
import { pushToast, toast } from "../lib/toast";

// AddComponentFlow (#2460): adding a component is one path that ends with data.
// Six steps on one page: the product and the name, where it sits (system,
// slot, location), the endpoint (driver, outpost, address, or a simulated component
// in a lab), the credentials (picked, never typed), a test that runs the
// driver's polls through the outpost, and the component's own page. Each
// step is the console's existing piece (the create form's identity section,
// the placement pickers, the driver inputs, the secret form, the poll test),
// not a copy. Nothing is created until "Create and test". From then on the
// component is saved (#3881): Back and the test's Fix go to an earlier step
// and "Save and test" updates the endpoint in place. Only a Delete the person
// presses in Cancel's prompt deletes it; leaving the page keeps it.
//
// Entry: /components/add, with ?under= (a location), ?system=, ?product= and
// ?simulated=1 to start where the operator stood. The plain create form stays
// at /components/create, linked here as the advanced way.

// How long the test waits for the simulator to take on a new component before
// it runs anyway. The lab's outpost pulls every few seconds.
const SIM_WAIT_MS = 20_000;

// How long the test waits for a new endpoint's probe to read it up. The probe
// reads a device down until the device answers, and a gate it closed reopens on
// its next up reading, which a learner's lab gives every 10s; a test run in the
// gap would report the stale gate as the device's answer (#3144).
const PROBE_WAIT = { within: 15_000, every: 1_000 };

const IO: FlowIO = {
  createComponent: (b) => createComponent(b),
  assignSlot,
  createEndpoint: (b) => createEndpoint(b),
  updateEndpoint,
  deleteEndpoint,
  deleteComponent,
};

export default function AddComponentFlow(): JSX.Element {
  const navigate = useNavigate();
  const me = useMe();
  const [params] = useSearchParams();
  const param = (k: string) => {
    const v = params[k];
    return (Array.isArray(v) ? v[0] : v) || "";
  };

  const products = useRead(productsQuery);
  const types = useRead(componentTypesQuery);
  const drivers = useRead(driversQuery);
  const systems = useRead(systemsQuery);
  const locations = useRead(locationsQuery);
  const locationTypes = useRead(locationTypesQuery);
  // The list takes a fleet-wide outpost:read (#4376).
  const outposts = useRead(outpostsQuery, () => canFleet(me.data, "outpost", "read") && ([] as const));
  // A showcase (#3225) hides the lab's simulator: the flow offers no simulated component.
  const showcase = useShowcase();
  const mayReadSim = () => can(me.data, "simulation", "read") && !showcase();
  const mayAdd = () => can(me.data, "component", "create") && (sendsOwn() || can(me.data, "endpoint", "create"));
  // A new simulated component answers from the simulator's next pull, so the
  // test waits until the simulator reports serving it (simWait, below).
  const [simWait, setSimWait] = createSignal(false);
  const sim = useRead(simulationQuery, () => mayReadSim() && ([] as const), { refetchInterval: () => (simWait() ? 1000 : false) });

  const [d, setD] = createStore<FlowDraft>({ ...emptyDraft(), product: param("product"), system: param("system"), location: param("under") });
  const namePen = createPen();
  const displayPen = createPen();
  const [step, setStep] = createSignal<StepKey>("product");
  const [allDrivers, setAllDrivers] = createSignal(false);
  const [created, setCreated] = createSignal<Created | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  // Cancel after the save asks first (#3881): deleting takes a pressed Delete.
  const [asking, setAsking] = createSignal(false);
  const [deleteErr, setDeleteErr] = createSignal<string | null>(null);
  const [outcomes, setOutcomes] = createStore<Record<string, PollOutcome | undefined>>({});

  const typesByName = createMemo(() => new Map((types.data ?? []).map((t) => [t.name, t])));
  const product = createMemo(() => products.data?.find((p) => p.name === d.product));
  const productOptions = createMemo(() => (products.data ?? []).map((p) => productOption(p, typesByName())));
  // A product whose driver only receives pushes (#3633) takes no endpoint.
  const sendsOwn = createMemo(() => sendsItsOwnData(drivers.data ?? [], product()));
  const steps = createMemo(() => stepsFor(sendsOwn()));
  const choices = createMemo(() => driverChoices(drivers.data ?? [], products.data ?? [], d.product, allDrivers()));
  const driver = createMemo(() => drivers.data?.find((x) => x.name === d.driver));
  const split = createMemo(() => splitInputs(driver()));
  const stepIndex = () => steps().findIndex((s) => s.key === step());

  // The name the platform would mint, rendered by the server from the same
  // body this flow posts (ADR-0098), exactly as the plain create form asks.
  const labelDraft = useLabelDraft(() =>
    d.product ? { kind: "component" as const, body: { product: d.product, name: namePen.value().trim() || undefined, location: d.location || undefined, system: d.system || undefined } } : null,
  );
  const locationItems = createMemo(() => locationTreeNodes(locations.data ?? [], locationTypes.data ?? []));
  const bucketText = createMemo(() => {
    const b = nameBucket("", d.location);
    return bucketPhrase("component", b, b.under === "location" ? pathTo(locationItems(), b.id) : []);
  });
  createEffect(
    () => ({ name: namePen.value(), label: displayPen.value(), expectedName: labelDraft.data?.name }),
    (v) => { setD((s) => { Object.assign(s, v); }); },
  );

  // A product suggests its driver: choosing one (or arriving with one) takes
  // its first suggestion, and changing the product starts the endpoint over.
  createEffect(
    () => [d.product, choices().length, sendsOwn()] as const,
    ([, , own]) => {
      if (own) {
        setD((s) => { s.driver = ""; s.inputs = {}; });
        return;
      }
      if (!d.product || d.driver && choices().some((c) => c.driver.name === d.driver)) return;
      const first = choices()[0];
      if (first) setD((s) => { s.driver = first.driver.name; s.inputs = {}; });
    },
  );
  // With no pin, an endpoint takes what its location gives (#3514): the nearest
  // location binding, else the platform's, else the server. The operator may pin
  // it to an outpost or to the server instead.
  const given = useRead(locationEffectivePlacementQuery, () => !!d.location && ([d.location] as const));
  // A device with no location yet can only take the platform's binding.
  const platformBinding = useRead(outpostBindingsQuery, () => !d.location && ([] as const));
  const givenPlacement = createMemo<Placement>(() => {
    if (d.location) return given.data?.placement ?? { source: "default" };
    const platform = (platformBinding.data ?? []).find((b) => b.owner_kind === "platform");
    return platform ? { outpost: platform.outpost, source: "platform" } : { source: "default" };
  });
  const collector = () => collectorOf(d.outpost, givenPlacement());

  // Where: the system's slots this product may fill, and the system's location.
  const bindable = createMemo(() => bindableSystemNodes(systems.data ?? []));
  const mayBind = () => can(me.data, "system", "update") && bindable().length > 0;
  const systemRow = () => systems.data?.find((s) => s.id === d.system);
  const slots = useRead(systemSlotsQuery, () => !!d.system && [d.system]);
  const fitting = createMemo(() => slotsFor(slots.data ?? [], product(), types.data ?? []));
  const inherited = () => inheritedLocation(systems.data ?? [], d.system);
  function chooseSystem(id: string) {
    setD((s) => { s.system = id; s.slot = ""; });
    const at = inheritedLocation(systems.data ?? [], id);
    if (at) setD((s) => { s.location = at; });
  }
  // A system named on arrival places the component as choosing it would.
  // It arrives by uuid or by name; the pickers hold the uuid.
  createEffect(
    () => systems.data,
    (all) => {
      const at = all?.find((s) => s.id === d.system || s.name === d.system);
      if (at && !d.location) chooseSystem(at.id);
    },
  );

  // In a lab: a new simulated component of this product, planned by the server
  // (its free address, and the driver attach the simulator answers to).
  const simOutpost = () => simOutpostFor(sim.data?.outposts ?? [], outposts.data ?? [], locations.data ?? [], d.location, collector());
  const simulatedKin = createMemo(() => (sim.data?.outposts ?? []).flatMap((o) => (o.components ?? []).filter((c) => c.product === d.product)));
  // The plan is read on the Endpoint step. Once read it stays for the steps
  // after (the commit reads it to know a simulated component is in use) for as
  // long as the product and outpost are the same.
  let planHeld: readonly [string, string] | undefined;
  const planArgs = () => {
    if (!mayReadSim() || !simOutpost() || !d.product || sendsOwn()) return false;
    const want = [simOutpost(), d.product] as const;
    if (step() === "endpoint") {
      planHeld = want;
      return want;
    }
    return planHeld && planHeld[0] === want[0] && planHeld[1] === want[1] ? want : false;
  };
  const plan = useRead(simComponentPlanQuery, planArgs, { retry: false });
  // The server cannot reach the simulated components, which answer only on an
  // outpost's network, so a server choice offers none and prefills none (#3513).
  const onServer = () => !collector();
  // A refused read of the secrets leaves the credential to pick.
  const secrets = useRead(secretsQuery);
  const chosen = (p: SimPlan) => simChoice(p, drivers.data, secrets.data ?? (secrets.error ? [] : undefined));
  const simPlanned = createMemo(() => (plan.data ? chosen(plan.data) : null));
  const simulated = createMemo(() => (onServer() ? null : simPlanned()));
  const usingSim = () => !!simulated() && d.inputs.host === simulated()!.address && collector() === simulated()!.outpost;
  const collectorHint = () =>
    onServer()
      ? "The server collects it. It cannot reach this lab's simulated components, which answer only on an outpost's network."
      : d.outpost
        ? "Pinned to this outpost, whatever its location says."
        : "Set an outpost on a location once, and every component there uses it. Pin one here to override it.";
  // Choosing the server starts the endpoint over: what the simulated component
  // filled in goes, what the operator typed stays.
  function collectBy(v: string) {
    const s = simPlanned();
    setD((draft) => {
      if (!collectorOf(v, givenPlacement()) && s) draft.inputs = withoutSimulated({ ...d.inputs }, s);
      draft.outpost = v;
    });
  }
  // The simulated component answers on its outpost's network. When that is already
  // the outpost the location gives, no pin is needed.
  function useSimulated() {
    const s = simulated();
    if (s) setD((draft) => { draft.outpost = collector() === s.outpost ? draft.outpost : s.outpost; draft.driver = s.driver; draft.inputs = { ...s.inputs }; });
  }
  createEffect(simulated, (s) => { if (s && param("simulated") === "1" && !d.inputs.host) useSimulated(); });

  // The save can land after the person left (#4180): it says so and moves nobody.
  const gone = whenGone();
  const open = (component: string) => navigate(`/components/${encodeURIComponent(component)}?tab=telemetry`);
  const landedLate = (component: string) =>
    pushToast({ tone: "success", title: "Component created.", action: { label: "Open", reads: true, onClick: () => open(component) } });

  async function commit() {
    setBusy(true);
    setErr(null);
    try {
      const saved = created();
      if (saved) {
        // Saved before: save on top of it (or make the endpoint a refused
        // save did not), then test again.
        const next = await saveAgain(saved, { ...d, inputs: { ...d.inputs }, driver: sendsOwn() ? "" : d.driver }, IO);
        setCreated(next);
        if (!next.endpoint) return await finish(next);
        await revalidated(endpointsQuery.key);
        setOutcomes((o) => {
          for (const k of Object.keys(o)) o[k] = undefined;
        });
        setSimWait(usingSim());
        setStep("test");
        return;
      }
      const sim = usingSim();
      // The plan reserves nothing, so a simulated component is planned again at
      // the commit: another add since the endpoint step may have taken the
      // address it showed, and the fresh plan names the next free one. An add
      // that lands in the moment between this plan and the endpoint create
      // makes the server refuse the address (a 409 naming its holder); the
      // commit then plans again on its own (#2557).
      const replan = async (from: FlowDraft): Promise<FlowDraft> => {
        const fresh = chosen(await planSimComponent(simOutpost(), d.product));
        if (!fresh) return from;
        const outpost = collectorOf(from.outpost, givenPlacement()) === fresh.outpost ? from.outpost : fresh.outpost;
        const next = { ...from, outpost, driver: fresh.driver, inputs: replanned(from, fresh, drivers.data) };
        setD((s) => { s.outpost = outpost; s.driver = fresh.driver; s.inputs = next.inputs; });
        return next;
      };
      let draft: FlowDraft = { ...d, inputs: { ...d.inputs } };
      if (sim) draft = await replan(draft);
      // A system the caller may not bind (one named in the address it arrived
      // by) is not sent: the Where step said so, and the server would refuse it.
      const send = { ...draft, driver: sendsOwn() ? "" : draft.driver, system: mayBind() ? draft.system : "", slot: mayBind() ? draft.slot : "" };
      const made = sim ? await commitReplanning(send, IO, replan) : await commitFlow(send, IO);
      if (gone()) {
        await revalidated([componentsQuery.key, endpointsQuery.key, fleetViewQuery.key]);
        return void landedLate(made.component);
      }
      if (!made.endpoint) return await finish(made);
      // Saved means listed (#3881): the lists show it now, before its test.
      await revalidated([componentsQuery.key, endpointsQuery.key, fleetViewQuery.key]);
      setSimWait(sim);
      setCreated(made);
      setStep("test");
    } catch (e) {
      if (gone()) {
        const kept = e instanceof PartialSave;
        const why = describeError(kept ? e.cause : e);
        if (kept) await revalidated([componentsQuery.key, endpointsQuery.key, fleetViewQuery.key]);
        if (!kept) return notSaved("The component was not saved.", e);
        // A lost answer is not a refusal here either (#4212).
        const lost = e.cause instanceof NoAnswerError;
        toast.error(lost ? `Component created. Check its ${e.at}.` : "Component created, but not all of it was saved.", {
          body: () => why,
          action: { label: "Open", reads: true, onClick: () => open(e.made.component) },
        });
      } else if (e instanceof PartialSave) {
        // Saved, but part of it was refused: the component is kept (ADR-3881.2),
        // and the Endpoint step is where the next save makes what is missing.
        setCreated(e.made);
        await revalidated([componentsQuery.key, endpointsQuery.key, fleetViewQuery.key]);
        // A lost answer is not a refusal (#4185): say only what is known.
        setErr(
          e.cause instanceof NoAnswerError
            ? `Saved the component. Its ${e.at}: ${e.cause.detail}`
            : e.at === "slot"
            ? `Saved the component, but its slot was refused: ${describeError(e.cause)} Fill the slot from the system's page. Save again here to add its endpoint.`
            : `Saved the component, but the server refused its endpoint: ${describeError(e.cause)} Fix it here and save again.`,
        );
        setStep("endpoint");
      } else setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  // Back never deletes (#3881): a saved component stays saved, and the step it
  // goes to saves on top of it.
  function back(to?: StepKey) {
    setErr(null);
    setStep(to ?? steps()[Math.max(0, stepIndex() - 1)].key);
  }

  // Cancel before the save leaves with nothing made. After it, it asks: Delete
  // removes the component and its endpoint, Keep it leaves them as they are.
  function cancel() {
    if (created()) return void setAsking(true);
    navigate("/explore");
  }

  async function deleteSaved() {
    const made = created();
    if (!made) return;
    setBusy(true);
    setDeleteErr(null);
    try {
      await undoCreated(made, IO);
    } catch (e) {
      setDeleteErr(describeError(e));
      return;
    } finally {
      setBusy(false);
    }
    setCreated(null);
    setAsking(false);
    await revalidated([componentsQuery.key, endpointsQuery.key, fleetViewQuery.key]);
    navigate("/explore");
  }

  // Once saved, Product and Where are changed on the component's own page: the
  // flow saves on top of the endpoint only, so Back stops at the Endpoint step.
  const editable = (k: StepKey) => !created() || k === "endpoint" || k === "credentials" || k === "test";

  async function finish(made = created()) {
    if (!made) return;
    await revalidated([componentsQuery.key, fleetViewQuery.key]);
    // Its values are on Telemetry (#3093): the flow lands there.
    if (gone()) landedLate(made.component);
    else open(made.component);
  }

  const simServing = () =>
    (sim.data?.outposts ?? []).some((o) => (o.components ?? []).some((c) => c.component_id === created()?.component && c.serving));
  // The wait is bounded: a simulator that never reports it still gets tested,
  // and the test then names why it did not answer.
  createEffect(
    () => (!simWait() ? "idle" : simServing() ? "served" : "waiting"),
    (state) => {
      if (state === "served") return void setSimWait(false);
      if (state !== "waiting") return;
      const t = setTimeout(() => setSimWait(false), SIM_WAIT_MS);
      return () => clearTimeout(t);
    },
  );

  const results = () => Object.values(outcomes).filter((o): o is PollOutcome => !!o);
  const anyRead = () => results().some((o) => o.ok);
  const firstFailure = () => results().find((o): o is Extract<PollOutcome, { ok: false }> => !o.ok)?.failure;

  const ready = () => stepReady(step(), d, driver(), sendsOwn()) && (step() !== "product" || !penIncomplete(!!labelDraft.data?.name, namePen));
  const actions = createFormActions();
  actions.bind({
    get submitLabel() {
      const s = step();
      if (s === "endpoint" && sendsOwn()) return "Create the component";
      return s === "credentials" ? (created() ? "Save and test" : "Create and test") : s === "test" ? (anyRead() ? "Open the component" : "Keep it untested") : "Next";
    },
    get submitIcon() {
      const s = step();
      return s === "credentials" ? Zap : s === "test" || (s === "endpoint" && sendsOwn()) ? Check : ArrowRight;
    },
    submit: () => {
      const s = step();
      if (s === "credentials" || (s === "endpoint" && sendsOwn())) return void commit();
      if (s === "test") return void finish();
      setErr(null);
      setStep(steps()[stepIndex() + 1].key);
    },
    busy,
    disabled: () => busy() || !mayAdd() || !ready() || (step() === "test" && simWait()),
    cancel,
    secondary: () => {
      const i = stepIndex();
      if (i === 0 || !editable(steps()[i - 1].key)) return undefined;
      return { label: "Back", icon: ChevronLeft, reads: true, onClick: () => back() };
    },
  });

  return (
    <section class="fade-in flex max-w-3xl flex-col gap-4" data-testid="add-component-flow">
      <div class="flex items-center justify-between gap-3">
        <Button reads class="flex-none" onClick={() => navigate("/explore")}>{"←"} Explore</Button>
        <a href={withBase(`/components/create${param("under") ? `?under=${encodeURIComponent(param("under"))}` : ""}`)} class="link link-hover text-xs text-muted">
          Use the plain form (advanced)
        </a>
      </div>
      <div class="card border border-base-300 bg-base-200 og-pad flex flex-col gap-5">
        <div class="flex flex-col gap-4">
          <h2 class="text-lg font-semibold tracking-tight">Add a component</h2>
          <ol class="steps steps-horizontal w-full text-xs" aria-label="Steps">
            <For each={steps()} keyed={false}>
              {(s, i) => (
                <li
                  class={["step", { "step-primary": i <= stepIndex() }]}
                  aria-current={s().key === step() ? "step" : undefined}
                  data-content={i < stepIndex() ? "✓" : String(i + 1)}
                >
                  <Show
                    when={i < stepIndex() && editable(s().key) && !busy()}
                    fallback={<span class={{ "font-semibold": s().key === step() }}>{s().title}</span>}
                  >
                    <button type="button" class="link link-hover" onClick={() => setStep(s().key)}>{s().title}</button>
                  </Show>
                </li>
              )}
            </For>
          </ol>
        </div>

        <Show when={!mayAdd()}>
          <div role="alert" class="alert alert-warning alert-soft text-sm">
            <span>Adding a component and its endpoint needs <code>component:create</code> and <code>endpoint:create</code>.</span>
          </div>
        </Show>
        <Show when={err()}>
          <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
        </Show>

        <Switch>
          <Match when={step() === "product"}>
            <div class="flex flex-col gap-5" data-step="product">
              <FieldRow label="Product" hint="What it is. The product decides its type, the driver it suggests and the name the platform gives it.">
                <Picker
                  options={productOptions()}
                  read={[["products", products]]}
                  value={d.product || null}
                  onChange={(v) => setD((s) => { s.product = v ?? ""; s.driver = ""; s.inputs = {}; s.slot = ""; })}
                  placeholder="Type a product, its type or its vendor"
                />
              </FieldRow>
              <CreateIdentity
                kind="component"
                draft={() => labelDraft.data}
                pending={() => labelDraft.isFetching}
                nameRefused={() => nameRefused(labelDraft.error)}
                bucket={bucketText}
                namePen={namePen}
                displayPen={displayPen}
                namePlaceholder="display-2 (optional)"
                displayPlaceholder="Lobby display"
              />
            </div>
          </Match>

          <Match when={step() === "where"}>
            <div class="flex flex-col gap-4" data-step="where">
              <Show
                when={mayBind()}
                fallback={
                  // Systems not read are not systems out of scope (#4490).
                  <Show
                    when={systems.data === undefined && can(me.data, "system", "update")}
                    fallback={<p class="text-xs text-muted">Putting a component in a system writes that system's membership, which needs <code>system:update</code> on a system you can see. Add it without one; it can join a system later.</p>}
                  >
                    <FieldRow label="System" read={[["systems", systems]]}>
                      <input class="input input-bordered w-full" disabled placeholder={noneWords([["systems", systems]], "None")} />
                    </FieldRow>
                  </Show>
                }
              >
                <FieldRow label="System" hint="The system it serves. Its location comes with it.">
                  <TreeSelect items={bindable()} value={d.system} onChange={chooseSystem} rootLabel="None" />
                </FieldRow>
                <Show when={d.system}>
                  <FieldRow
                    label="Slot"
                    info="The role it fills in the system, such as its display or its codec. Only the slots this product's type may fill are offered."
                    read={[["slots", slots], ["component types", types]]}
                    hint={slots.isLoading ? "Reading the system's slots" : slots.data && types.data && fitting().length === 0 ? "No slot of this system takes this product; it joins the system without one." : undefined}
                  >
                    <select class="select select-bordered w-full" value={d.slot} onChange={(e) => { const v = e.currentTarget.value; setD((s) => { s.slot = v; }); }} disabled={fitting().length === 0}>
                      <option value="">No slot</option>
                      <For each={fitting()}>{(s) => <option value={s.name}>{entityLabel(s)}{s.assigned ? ` (${s.assigned} in it)` : ""}</option>}</For>
                    </select>
                  </FieldRow>
                </Show>
              </Show>
              <FieldRow
                label="Location"
                hint={
                  d.system && inherited() && d.location === inherited()
                    ? `Taken from ${systemRow() ? entityLabel(systemRow()!) : "the system"}. The flow sets it, since the platform does not inherit a location from a system yet (#878).`
                    : "Where it physically sits."
                }
              >
                <LocationSelect value={d.location} onChange={(v) => setD((s) => { s.location = v; })} rootLabel="None" />
              </FieldRow>
            </div>
          </Match>

          <Match when={step() === "endpoint" && sendsOwn()}>
            <div class="flex flex-col gap-2 text-sm" data-step="endpoint" data-testid="sends-its-own-data">
              <p>{entityLabel(product()!)} sends its own data, so it needs no endpoint.</p>
              <p class="text-muted">Once it is created, give the service a token that may push as it. It sends its values to <code>POST /telemetry:push</code>.</p>
            </div>
          </Match>

          <Match when={step() === "endpoint"}>
            <div class="flex flex-col gap-4" data-step="endpoint">
              <Show when={simulated()}>
                {(s) => (
                  <div class="flex flex-col gap-2 rounded-box border border-base-300 bg-base-100 p-3" data-testid="simulated-device">
                    <div class="flex flex-wrap items-center gap-2">
                      <FlaskConical size={15} />
                      <Eyebrow label="Simulated component" hint="This is a lab: a simulator beside the outpost answers as any product it has a profile for, at an address of its own. Using one fills in the outpost, the address and the driver's inputs, so nothing has to be read off the Simulation page." />
                      <span class="text-sm">
                        A new {product() ? entityLabel(product()!) : d.product} answers at <span class="font-data">{s().address}</span> beside <span class="font-data">{s().outpost}</span>.
                      </span>
                      <div class="ml-auto">
                        <Show when={!usingSim() && !created()?.endpoint} fallback={<Show when={usingSim()}><span class="badge badge-healthy badge-sm">in use</span></Show>}>
                          <Button size="sm" intent="quiet" icon={FlaskConical} onClick={useSimulated}>Use a simulated component</Button>
                        </Show>
                      </div>
                    </div>
                    <Show when={simulatedKin().length}>
                      <Collapsible title={<span class="text-xs text-muted">{simulatedKin().length} simulated {product() ? entityLabel(product()!) : d.product} already answer, each a component of its own</span>}>
                        <ul class="grid grid-cols-[minmax(0,auto)_1fr] gap-x-4 gap-y-0.5 pt-1 text-xs">
                          <For each={simulatedKin().slice(0, 12)}>
                            {(c) => (
                              <>
                                <span class="font-data">{c.address}</span>
                                <a class="link link-hover truncate" href={withBase(`/components/${c.component_id}`)}>{c.component}</a>
                              </>
                            )}
                          </For>
                        </ul>
                      </Collapsible>
                    </Show>
                  </div>
                )}
              </Show>
              <FieldRow
                label="Driver"
                info="How the outpost talks to it and what it reads. The product's own driver comes first, then the drivers other products of its type use."
                hint={created()?.endpoint ? "Saved with this driver. Its address, collector and credentials can still change here." : undefined}
              >
                <Picker
                  read={[["drivers", drivers]]}
                  options={choices().map((c) => ({
                    value: c.driver.name,
                    label: entityLabel(c.driver),
                    detail: c.why === "product" ? "this product's driver" : c.why === "kin" ? `used by other ${typesByName().get(product()?.component_type ?? "")?.label ?? ""} products`.replace("  ", " ") : `${c.driver.spec?.transport ?? ""} driver`,
                  }))}
                  value={d.driver || null}
                  onChange={(v) => { const inputs = usingSim() ? d.inputs : {}; setD((s) => { s.driver = v ?? ""; s.inputs = inputs; }); }}
                  placeholder="Choose a driver"
                  disabled={!!created()?.endpoint}
                />
              </FieldRow>
              <label class="flex items-center gap-2 text-xs text-muted">
                <input type="checkbox" class="checkbox checkbox-xs" checked={allDrivers()} onChange={(e) => setAllDrivers(e.currentTarget.checked)} />
                Show every driver
              </label>
              <FieldRow label="Collected by" hint={collectorHint()}>
                <OutpostSelect value={d.outpost} onChange={collectBy} inherits={d.location ? (given.data ? givenPlacement() : undefined) : platformBinding.data ? givenPlacement() : undefined} />
              </FieldRow>
              <DriverInputFields
                inputs={split().params}
                values={d.inputs}
                onChange={(name, value) => setD((s) => { s.inputs[name] = value; })}
                idPrefix="flow-input-"
              />
            </div>
          </Match>

          <Match when={step() === "credentials"}>
            <div class="flex flex-col gap-4" data-step="credentials">
              <Show when={split().secrets.length} fallback={<p class="text-sm text-muted">This driver needs no credential. Create it and test it.</p>}>
                <p class="flex items-center gap-1 text-xs text-muted">
                  Pick the secret the device accepts. The endpoint keeps that exact secret; the value stays sealed on the server.
                  <InfoTip label="Credentials" text="A secret is named here, never copied: the outpost resolves it when it polls, so rotating the secret needs no edit to the endpoint." />
                </p>
                <DriverInputFields
                  inputs={split().secrets}
                  values={d.inputs}
                  onChange={(name, value) => setD((s) => { s.inputs[name] = value; })}
                  idPrefix="flow-input-"
                  secretControl={(input, id) => <SecretPicker id={id} secretType={input.secret_type} value={d.inputs[input.name] ?? ""} onChange={(v) => setD((s) => { s.inputs[input.name] = v; })} />}
                />
              </Show>
            </div>
          </Match>

          <Match when={step() === "test" && created()}>
            {(made) => (
              <div class="flex flex-col gap-4" data-step="test">
                <p class="text-sm text-base-content/70">
                  Saved, with its endpoint collected by <span class="font-data">{collector() || "the server"}</span>. The collector runs each of the driver's polls now and shows what it read. It is kept whether or not the test passes. <strong>Back</strong> lets you change its endpoint and save again; only a Delete you press removes it.
                </p>
                <Show when={simWait()}>
                  <p class="flex items-center gap-2 text-sm text-muted" data-testid="sim-wait">
                    <span class="loading loading-spinner loading-xs" />
                    Waiting for the simulator to answer at <span class="font-data">{d.inputs.host}</span>: it takes on a new component at its next pull.
                  </p>
                </Show>
                <PollTest endpoint={made().endpoint!} autoRun={!simWait()} retryUnreachable={PROBE_WAIT} onResult={(poll, o) => setOutcomes((s) => { s[poll] = o; })} />
                <Show when={!anyRead() && firstFailure()}>
                  {(f) => (
                    <div role="alert" class="alert alert-warning alert-soft flex flex-wrap items-center gap-2 text-sm" data-testid="flow-fix">
                      <span class="flex-1">
                        {failureStep(f()) === "credentials" ? "The device refused the credential." : "The device did not answer as set up."} The component stays saved: fix it, then save again.
                      </span>
                      <Button reads size="sm" intent="quiet" icon={ChevronLeft} onClick={() => back(failureStep(f()))} disabled={busy()}>
                        {failureStep(f()) === "credentials" ? "Fix the credentials" : "Fix the endpoint"}
                      </Button>
                    </div>
                  )}
                </Show>
              </div>
            )}
          </Match>
        </Switch>

        <FormActionBar actions={actions} inline />
      </div>
      <ConfirmDialog
        open={asking()}
        onClose={() => { setAsking(false); setDeleteErr(null); }}
        onCancel={() => { setAsking(false); navigate("/explore"); }}
        title={<>Delete {created()?.name ?? "this component"}?</>}
        confirmLabel="Delete"
        cancelLabel="Keep it"
        tone="danger"
        busy={busy()}
        error={deleteErr()}
        onConfirm={() => void deleteSaved()}
      >
        <p class="text-sm">
          It was saved when you pressed Create and test. Delete removes it for good, with its endpoint. Keep it leaves it as it is and takes you to Explore.
        </p>
      </ConfirmDialog>
    </section>
  );
}
