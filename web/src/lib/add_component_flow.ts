import { attachable, onlyReceives, type Driver, type DriverSpecInput } from "./drivers";
import type { Product } from "./products";
import type { ComponentType } from "./component_types";
import { outpostPlacement, SERVER_PIN } from "./outposts";
import type { Placement } from "./placement";
import type { Secret } from "./secrets";
import type { EffectiveSlot } from "./system_slots";
import type { ComponentTestBody, PollFailure } from "./poll_test";
import type { PickerOption } from "../components/ui/Picker";
import { entityLabel } from "./entities";
import { componentSlots } from "./child_slots";

// The add-a-component flow (#2460): one path from a product to an endpoint the
// operator has seen answer. The pure half lives here (what each step needs,
// which driver a product suggests, which secrets fit an input, where a failed
// test sends the operator back to, and the create/undo sequence); the
// component (components/AddComponentFlow.tsx) only draws it.
//
// Nothing is created before the operator presses Add (#3871): for a driver the
// outpost can run on its own (an http, https or snmp poll, or a tcp line with
// no session), the test step runs the polls against the device as described,
// storing nothing, and Add creates the component and its endpoint after. A
// driver the test cannot run that way (one that holds a session, a server
// collected one) and a simulated device, which only answers once its component
// exists, are still created first: "Create and test" makes both, and every way
// out short of Done (Back from the test, Cancel, leaving the page) takes both
// back out. A commit refused half way takes back what it made, so a refusal
// also leaves nothing.

// addComponentHref: the flow's address, starting where the operator stands.
export function addComponentHref(at: { system?: string; under?: string; product?: string; simulated?: boolean }): string {
  const q = new URLSearchParams();
  if (at.under) q.set("under", at.under);
  if (at.system) q.set("system", at.system);
  if (at.product) q.set("product", at.product);
  if (at.simulated) q.set("simulated", "1");
  const s = q.toString();
  return `/components/add${s ? `?${s}` : ""}`;
}

export type StepKey = "product" | "where" | "endpoint" | "credentials" | "test" | "done";

export const STEPS: { key: StepKey; title: string }[] = [
  { key: "product", title: "Product" },
  { key: "where", title: "Where" },
  { key: "endpoint", title: "Endpoint" },
  { key: "credentials", title: "Credentials" },
  { key: "test", title: "Test" },
  { key: "done", title: "Done" },
];

// stepsFor: the steps for a product. One that sends its own data (#3633) has no
// endpoint, so it has no credentials and nothing to test.
export function stepsFor(sendsOwn: boolean): { key: StepKey; title: string }[] {
  return sendsOwn ? STEPS.filter((s) => s.key !== "credentials" && s.key !== "test") : STEPS;
}

export type FlowDraft = {
  product: string;
  // The name the operator typed, or "" for the platform to mint one.
  name: string;
  label: string;
  // The minted name the form previewed: the create's precondition (#702).
  expectedName?: string;
  system: string;
  slot: string;
  // The place, a location uuid. Defaulted from the system's place.
  location: string;
  outpost: string;
  driver: string;
  // Every driver input by name, the secret ones holding a secret's NAME.
  inputs: Record<string, string>;
};

export const emptyDraft = (): FlowDraft => ({
  product: "",
  name: "",
  label: "",
  system: "",
  slot: "",
  location: "",
  outpost: "",
  driver: "",
  inputs: {},
});

// productOption: a product as the picker shows it, told apart from its
// namesakes by its type and vendor.
export function productOption(p: Product, typesByName: Map<string, ComponentType>): PickerOption {
  const t = typesByName.get(p.component_type);
  return { value: p.name, label: entityLabel(p), detail: [t ? entityLabel(t) : p.component_type, p.vendor].filter(Boolean).join(", ") };
}

// sendsItsOwnData: whether a product's driver only receives what its service
// pushes, so a component of it takes no endpoint.
export function sendsItsOwnData(drivers: Driver[], product: Product | undefined): boolean {
  return !!product?.driver && drivers.some((d) => d.name === product.driver && onlyReceives(d));
}

export type DriverChoice = { driver: Driver; why: "product" | "kin" | "other" };

// driverChoices: the drivers an endpoint can take, in the order a product suggests them: its own driver, then the drivers the other
// products of its type are on, then, only when asked for all or when the
// product suggests nothing, every other one. A product that sends its own data
// has none.
export function driverChoices(drivers: Driver[], products: Product[], productName: string, all: boolean): DriverChoice[] {
  const product = products.find((p) => p.name === productName);
  if (sendsItsOwnData(drivers, product)) return [];
  const able = drivers.filter(attachable);
  const own = product?.driver;
  const kin = new Set(
    products.filter((p) => p.name !== productName && !!product && p.component_type === product.component_type && p.driver).map((p) => p.driver as string),
  );
  const out: DriverChoice[] = [];
  const mine = able.find((d) => d.name === own);
  if (mine) out.push({ driver: mine, why: "product" });
  for (const d of able) if (d.name !== own && kin.has(d.name)) out.push({ driver: d, why: "kin" });
  if (all || out.length === 0) for (const d of able) if (!out.some((c) => c.driver.name === d.name)) out.push({ driver: d, why: "other" });
  return out;
}

// splitInputs: a driver's inputs, the parameters on the endpoint step and the
// credentials (its secret inputs) on their own step.
export function splitInputs(driver: Driver | undefined): { params: DriverSpecInput[]; secrets: DriverSpecInput[] } {
  const inputs = driver?.spec?.inputs ?? [];
  return { params: inputs.filter((i) => i.kind !== "secret"), secrets: inputs.filter((i) => i.kind === "secret") };
}

// secretOptions: the secrets an input of this type may name, valued on the
// name (what a driver input carries: a reference the cascade resolves, never
// the value), told apart by who owns them.
export function secretOptions(secrets: Pick<Secret, "name" | "label" | "secret_type" | "owner_kind" | "owner_name">[], secretType: string | undefined): PickerOption[] {
  return secrets
    .filter((s) => !secretType || s.secret_type === secretType)
    .map((s) => ({ value: s.name, label: entityLabel(s), detail: `${s.name}, ${[s.owner_kind, s.owner_name].filter(Boolean).join(" ")}` }));
}

// typeLine: a component type and each type above it, nearest first.
function typeLine(name: string, types: ComponentType[]): string[] {
  const byName = new Map(types.map((t) => [t.name, t]));
  const out: string[] = [];
  for (let t = byName.get(name), seen = 0; t && seen < 64; t = t.parent ? byName.get(t.parent) : undefined, seen++) out.push(t.name);
  return out.length ? out : [name];
}

// slotsFor: the system's slots a component of this product may fill, as the
// slot's typed guard decides (#626): an accepted type at or above the
// product's, and the product among the pins when the slot pins any. A slot
// that holds systems takes no component (#3645).
export function slotsFor(slots: EffectiveSlot[], product: Product | undefined, types: ComponentType[]): EffectiveSlot[] {
  if (!product) return [];
  const line = new Set(typeLine(product.component_type, types));
  return componentSlots(slots).filter(
    (s) =>
      (!s.accepted_types?.length || s.accepted_types.some((t) => line.has(t))) &&
      (!s.pinned_products?.length || s.pinned_products.includes(product.name)),
  );
}

// inheritedLocation: the place a component in this system takes, the
// system's own. The server does not inherit it yet (#878), so the flow sets it.
export function inheritedLocation(systems: { id: string; location_id?: string | null }[], system: string): string {
  return systems.find((s) => s.id === system)?.location_id ?? "";
}

export type SimPlan = {
  outpost: string;
  product: string;
  address: string;
  endpoints: { driver?: string; inputs?: Record<string, string>; transport?: string; target?: string }[] | null;
};
export type SimChoice = { outpost: string; address: string; driver: string; inputs: Record<string, string> };

// simChoice: what "use a simulated component" fills in, read off the server's plan
// for a new simulated component of the product: the outpost beside the simulator,
// the address it would answer on, and the driver attach with its inputs (the
// secret ones naming the platform secret the simulator answers to). A plan the
// simulator can only probe offers nothing: this flow attaches a driver.
export function simChoice(plan: SimPlan): SimChoice | null {
  const ep = (plan.endpoints ?? []).find((e) => !!e.driver);
  if (!ep) return null;
  return { outpost: plan.outpost, address: plan.address, driver: ep.driver as string, inputs: { ...(ep.inputs ?? {}) } };
}

// withoutSimulated: the driver inputs with the ones "use a simulated component"
// filled taken out (a value equal to the simulation's own). What the operator
// typed instead stays.
export function withoutSimulated(inputs: Record<string, string>, sim: SimChoice): Record<string, string> {
  return Object.fromEntries(Object.entries(inputs).filter(([k, v]) => sim.inputs[k] !== v));
}

// collectorOf: the outpost that will collect the new endpoint, or "" for the
// server (#3514). The operator's pin wins, the server pin is the server, and with
// no pin it is what the location gives.
export function collectorOf(pick: string, inherited: Placement): string {
  if (pick === SERVER_PIN) return "";
  return pick || inherited.outpost || "";
}

// simOutpostFor: the outpost a new simulated component is planned on, the
// connected one nearest above the component's place (a lab runs one per site,
// #2933, and only the simulator beside the site's outpost serves a device
// placed there); with no place, or no outpost above it, the first connected.
export function simOutpostFor(
  sim: { outpost: string; connected?: boolean }[],
  outposts: { name: string; location?: string }[],
  locations: { id: string; name: string; parent_id?: string }[],
  location: string,
  // The outpost the endpoint will be collected by (#3514): when the simulator is
  // connected beside it, the device is planned there.
  prefer = "",
): string {
  const connected = sim.filter((o) => o.connected).map((o) => o.outpost);
  if (prefer && connected.includes(prefer)) return prefer;
  const byId = new Map(locations.map((l) => [l.id, l]));
  const seen = new Set<string>();
  for (let at = byId.get(location); at && !seen.has(at.id); at = at.parent_id ? byId.get(at.parent_id) : undefined) {
    seen.add(at.id);
    const here = outposts.find((o) => o.location === at!.name && connected.includes(o.name));
    if (here) return here.name;
  }
  return connected[0] ?? "";
}

const filled = (v: string | undefined) => (v ?? "").trim() !== "";

// stepReady: whether the operator may go on from a step. sendsOwn is a product
// with no endpoint to fill in.
export function stepReady(step: StepKey, d: FlowDraft, driver: Driver | undefined, sendsOwn = false): boolean {
  const { params, secrets } = splitInputs(driver);
  switch (step) {
    case "product":
      return !!d.product;
    case "where":
      return !d.slot || !!d.system;
    case "endpoint":
      return sendsOwn || !!d.driver && !!driver && params.every((i) => !i.required || filled(d.inputs[i.name]));
    case "credentials":
      return secrets.every((i) => !i.required || filled(d.inputs[i.name]));
    default:
      return true;
  }
}

// failureStep: the step a failed test is fixed on. A refused login (the
// gate's reason starts with its class, "auth: ...") is the credential; any
// other failure (no answer, the wrong port, an outpost not connected) is the
// endpoint's address or placement.
export function failureStep(f: PollFailure): "endpoint" | "credentials" {
  return /^auth\b|unauthori[sz]ed|authori[sz]ation|credential|community|login|\b401\b|\b403\b/i.test(f.reason) ? "credentials" : "endpoint";
}

// The transports whose polls an outpost runs without an endpoint: a request of
// its own (the server's previewable transports). A tcp poll is one only when
// the driver holds no session.
const TESTED_BEFORE_SAVING = ["http", "https", "snmp", "tcp"];

// testsBeforeSaving: whether the test step can run before anything is saved
// (#3871). It needs a driver with polls whose transport the outpost runs on
// its own, an outpost to run it (collector, "" for the server), and a real
// device: a simulated one answers only once its component exists.
export function testsBeforeSaving(driver: Driver | undefined, collector: string, simulated: boolean): boolean {
  const sp = driver?.spec;
  if (!sp?.transport || simulated || !collector || sp.collector === "server") return false;
  if (!(sp.polls ?? []).length || !TESTED_BEFORE_SAVING.includes(sp.transport)) return false;
  return !(sp.transport === "tcp" && sp.session);
}

// filledInputs: the inputs the operator filled in, trimmed; an empty one is
// left out, so the driver's default applies.
export function filledInputs(inputs: Record<string, string>): Record<string, string> {
  return Object.fromEntries(
    Object.entries(inputs)
      .map(([k, v]) => [k, v.trim()])
      .filter(([, v]) => v !== ""),
  );
}

// testBody: what a test before saving sends, read off the draft: where the
// component would sit, its product and driver, an outpost pin when the
// operator set one, and the inputs.
export function testBody(d: FlowDraft): ComponentTestBody {
  return {
    location: d.location || undefined,
    product: d.product || undefined,
    driver: d.driver,
    outpost: d.outpost && d.outpost !== SERVER_PIN ? d.outpost : undefined,
    inputs: filledInputs(d.inputs),
  };
}

export type Created = { component: string; endpoint?: string };

export type FlowIO = {
  createComponent: (b: { product: string; name?: string; expected_name?: string; label?: string; system?: string; location?: string; being_added?: boolean }) => Promise<{ id: string }>;
  assignSlot: (system: string, slot: string, component: string) => Promise<void>;
  createEndpoint: (b: { driver: string; inputs: Record<string, string>; component: string; outpost?: string; pinned_to_server?: boolean }) => Promise<{ id: string }>;
  deleteEndpoint: (id: string) => Promise<void>;
  deleteComponent: (id: string) => Promise<void>;
  finishAdding: (id: string) => Promise<void>;
};

// commitFlow creates what the draft describes: the component (in its system
// and place), its slot, then the driver attach with every input filled. A
// draft with no driver makes no endpoint. A refusal part way takes back what was made before it rethrows.
// The component is marked as being added (#3546): it stays out of lists until
// finishAdding, and the server removes it, with its endpoint, if the page is
// closed or reloaded before then.
export async function commitFlow(d: FlowDraft, io: FlowIO): Promise<Created> {
  const nm = d.name.trim();
  const c = await io.createComponent({
    product: d.product,
    name: nm || undefined,
    expected_name: nm ? undefined : d.expectedName,
    label: d.label.trim() || undefined,
    system: d.system || undefined,
    location: d.location || undefined,
    being_added: true,
  });
  try {
    if (d.system && d.slot) await io.assignSlot(d.system, d.slot, c.id);
    if (!d.driver) return { component: c.id };
    const ep = await io.createEndpoint({ driver: d.driver, inputs: filledInputs(d.inputs), component: c.id, ...outpostPlacement(d.outpost) });
    return { component: c.id, endpoint: ep.id };
  } catch (e) {
    await undoCreated({ component: c.id }, io);
    throw e;
  }
}

// isSimAddressTaken: the server's refusal of a driver attach aimed at a
// simulated address another component already holds (#2557), a 409 naming the
// address and the holder. The address was planned for this commit and taken by
// another before it landed, so planning again fixes it.
export function isSimAddressTaken(e: unknown): boolean {
  const o = e as { status?: number; detail?: string } | null | undefined;
  return o?.status === 409 && /\bsimulated address \S+ is already taken\b/.test(o.detail ?? "");
}

// How many times a commit plans again after losing the race for its address.
export const SIM_REPLAN_LIMIT = 3;

// commitReplanning is commitFlow that recovers from a taken simulated address
// (#2557): commitFlow has already taken its component back out, so the draft
// is planned again (replan returns it with the next free address) and
// committed again, without the operator retyping anything. Any other refusal,
// or a race lost SIM_REPLAN_LIMIT times running, is thrown as it came.
export async function commitReplanning(
  d: FlowDraft,
  io: FlowIO,
  replan: (d: FlowDraft) => Promise<FlowDraft>,
): Promise<Created> {
  let draft = d;
  for (let tries = 0; ; tries++) {
    try {
      return await commitFlow(draft, io);
    } catch (e) {
      if (!isSimAddressTaken(e) || tries >= SIM_REPLAN_LIMIT) throw e;
      draft = await replan(draft);
    }
  }
}

// finishAdding ends the add: the component it made is kept and shows in lists.
export async function finishAdding(made: Created, io: Pick<FlowIO, "finishAdding">): Promise<void> {
  await io.finishAdding(made.component);
}

// undoCreated takes a commit back out: the endpoint first, since a component
// that owns endpoints refuses its delete (#138).
export async function undoCreated(made: Created, io: Pick<FlowIO, "deleteEndpoint" | "deleteComponent">): Promise<void> {
  if (made.endpoint) await io.deleteEndpoint(made.endpoint);
  await io.deleteComponent(made.component);
}
