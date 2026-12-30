import { attachable, onlyReceives, type Driver, type DriverSpecInput } from "./drivers";
import type { Product } from "./products";
import type { ComponentType } from "./component_types";
import { outpostPlacement, SERVER_PIN } from "./outposts";
import type { Placement } from "./placement";
import type { Secret } from "./secrets";
import type { EffectiveSlot } from "./system_slots";
import type { PollFailure } from "./poll_test";
import type { PickerOption } from "../components/ui/Picker";
import { entityLabel } from "./entities";
import { componentSlots } from "./child_slots";

// The add-a-component flow (#2460): one path from a product to an endpoint the
// operator has seen answer. The pure half lives here (what each step needs,
// which driver a product suggests, which secrets fit an input, where a failed
// test sends the operator back to, and the create/undo sequence); the
// component (components/AddComponentFlow.tsx) only draws it.
//
// Nothing is created until the operator commits at the credentials step: the
// poll test needs a real endpoint to run, so "Create and test" creates the
// component and its endpoint. From then on they are saved (#3881, ADR-3881.2):
// Back, Fix, Cancel, leaving the page and a save refused half way delete
// nothing. Only the Delete a person presses in Cancel's prompt does.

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
  // Every driver input by name, the secret ones holding the id of the secret
  // picked, or the name a simulated component's plan gives.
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

// secretChoice: the option a held id shows as, none for a secret the caller
// cannot read.
export function secretChoice(secrets: Pick<Secret, "id">[], id: string): string | null {
  return secrets.find((s) => s.id === id)?.id ?? null;
}

// splitInputs: a driver's inputs, the parameters on the endpoint step and the
// credentials (its secret inputs) on their own step.
export function splitInputs(driver: Driver | undefined): { params: DriverSpecInput[]; secrets: DriverSpecInput[] } {
  const inputs = driver?.spec?.inputs ?? [];
  return { params: inputs.filter((i) => i.kind !== "secret"), secrets: inputs.filter((i) => i.kind === "secret") };
}

// secretOptions: the secrets an input of this type may hold, valued on the id,
// so the endpoint keeps the exact one picked, and told apart by who owns them.
export function secretOptions(secrets: Pick<Secret, "id" | "name" | "label" | "secret_type" | "owner_kind" | "owner_name">[], secretType: string | undefined): PickerOption[] {
  return secrets
    .filter((s) => !secretType || s.secret_type === secretType)
    .map((s) => ({ value: s.id, label: entityLabel(s), detail: `${s.name}, ${[s.owner_kind, s.owner_name].filter(Boolean).join(" ")}` }));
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
// that holds systems takes no component (#3645). A service fills a slot through
// its link to the system (#3756), so a new one is offered none.
export function slotsFor(slots: EffectiveSlot[], product: Product | undefined, types: ComponentType[]): EffectiveSlot[] {
  if (!product || product.kind === "service") return [];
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
// the address it would answer on, and the driver attach with its inputs. The plan
// names the platform's secret, the one the simulator answers to; the choice holds
// that secret's id, so what the page shows is what it sends. A name the caller
// cannot read is left for them to pick. It is null until the drivers are read,
// and the secrets when the plan names one. A plan the simulator can only probe
// offers nothing: this flow attaches a driver.
export function simChoice(plan: SimPlan, drivers: Driver[] | undefined, secrets: Pick<Secret, "id" | "name" | "owner_kind">[] | undefined): SimChoice | null {
  const ep = (plan.endpoints ?? []).find((e) => !!e.driver);
  if (!ep || !drivers) return null;
  const inputs = { ...(ep.inputs ?? {}) };
  for (const { name } of splitInputs(drivers.find((x) => x.name === ep.driver)).secrets) {
    if (!inputs[name]) continue;
    if (!secrets) return null;
    const id = secrets.find((s) => s.name === inputs[name] && s.owner_kind === "platform")?.id;
    if (id) inputs[name] = id;
    else delete inputs[name];
  }
  return { outpost: plan.outpost, address: plan.address, driver: ep.driver as string, inputs };
}

// replanned: a draft's inputs after its simulated component is planned again.
// The fresh plan's address and settings win; a secret the draft holds stays.
export function replanned(from: Pick<FlowDraft, "driver" | "inputs">, fresh: SimChoice, drivers: Driver[] | undefined): Record<string, string> {
  const next = { ...from.inputs, ...fresh.inputs };
  if (from.driver !== fresh.driver) return next;
  for (const { name } of splitInputs(drivers?.find((x) => x.name === fresh.driver)).secrets) {
    if (from.inputs[name]) next[name] = from.inputs[name];
  }
  return next;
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

// Created is what the save made: the component's id and the name a person
// reads (for the delete prompt), and its endpoint when the driver takes one.
export type Created = { component: string; name?: string; endpoint?: string };

export type FlowIO = {
  createComponent: (b: { product: string; name?: string; expected_name?: string; label?: string; system?: string; location?: string }) => Promise<{ id: string; name?: string; label?: string }>;
  assignSlot: (system: string, slot: string, component: string) => Promise<void>;
  createEndpoint: (b: { driver: string; inputs: Record<string, string>; component: string; outpost?: string; pinned_to_server?: boolean }) => Promise<{ id: string }>;
  updateEndpoint: (id: string, b: { inputs: Record<string, string>; outpost?: string; pinned_to_server?: boolean }) => Promise<unknown>;
  deleteEndpoint: (id: string) => Promise<void>;
  deleteComponent: (id: string) => Promise<void>;
};

// filledInputs is the draft's inputs as the API takes them: trimmed, blanks left out.
function filledInputs(d: FlowDraft): Record<string, string> {
  return Object.fromEntries(
    Object.entries(d.inputs)
      .map(([k, v]) => [k, v.trim()])
      .filter(([, v]) => v !== ""),
  );
}

// PartialSave is a save the server refused part way (#3881, ADR-3881.2): the
// component was made and is kept, since nothing a person creates deletes
// itself. made is what exists, at is the part refused (its slot or its
// endpoint), cause is the refusal. The page shows it, and the next save makes
// what is missing.
export class PartialSave extends Error {
  constructor(
    readonly made: Created,
    readonly at: "slot" | "endpoint",
    readonly cause: unknown,
  ) {
    super(`saved the component, but its ${at} was refused`);
  }
}

// commitFlow creates what the draft describes: the component (in its system
// and place), its slot, then the driver attach with every input filled. A
// draft with no driver makes no endpoint. A refusal after the component is
// made deletes nothing: it throws a PartialSave naming what was made.
export async function commitFlow(d: FlowDraft, io: FlowIO): Promise<Created> {
  const nm = d.name.trim();
  const c = await io.createComponent({
    product: d.product,
    name: nm || undefined,
    expected_name: nm ? undefined : d.expectedName,
    label: d.label.trim() || undefined,
    system: d.system || undefined,
    location: d.location || undefined,
  });
  const name = c.name ? entityLabel({ name: c.name, label: c.label }) : undefined;
  const made: Created = name ? { component: c.id, name } : { component: c.id };
  if (d.system && d.slot) {
    try {
      await io.assignSlot(d.system, d.slot, c.id);
    } catch (e) {
      throw new PartialSave(made, "slot", e);
    }
  }
  try {
    return await saveAgain(made, d, io);
  } catch (e) {
    throw new PartialSave(made, "endpoint", e);
  }
}

// isSimAddressTaken: the server's refusal of an endpoint's simulated address
// (#2557): a 409 naming the address, and who holds it when the caller may know,
// or a 403 saying it is not available to them. The address was planned for this
// commit and was free then, so planning again fixes it.
export function isSimAddressTaken(e: unknown): boolean {
  const o = e as { status?: number; detail?: string } | null | undefined;
  return (o?.status === 409 || o?.status === 403) && /\bsimulated address \S+ is (already taken|not available)\b/.test(o.detail ?? "");
}

// How many times a commit plans again after losing the race for its address.
export const SIM_REPLAN_LIMIT = 3;

// commitReplanning is commitFlow that recovers from a taken simulated address
// (#2557): the component is kept, the draft is planned again (replan returns
// it with the next free address) and only the endpoint is attached again,
// without the operator retyping anything. Any other refusal, or a race lost
// SIM_REPLAN_LIMIT times running, is thrown as a PartialSave once the
// component exists.
export async function commitReplanning(
  d: FlowDraft,
  io: FlowIO,
  replan: (d: FlowDraft) => Promise<FlowDraft>,
): Promise<Created> {
  let draft = d;
  let made: Created | null = null;
  for (let tries = 0; ; tries++) {
    try {
      return made ? await saveAgain(made, draft, io) : await commitFlow(draft, io);
    } catch (e) {
      if (e instanceof PartialSave) made = e.made;
      const cause = e instanceof PartialSave ? e.cause : e;
      const endpointRace = isSimAddressTaken(cause) && (!(e instanceof PartialSave) || e.at === "endpoint");
      if (!endpointRace || tries >= SIM_REPLAN_LIMIT) throw made && !(e instanceof PartialSave) ? new PartialSave(made, "endpoint", e) : e;
      draft = await replan(draft);
    }
  }
}

// placementPatch is the endpoint update's fields for an outpost select's value
// (#3881). Unlike a create, an update must clear what the last save set: a
// blank takes both pins off, so the endpoint follows its bindings again.
export function placementPatch(value: string): { outpost?: string; pinned_to_server?: boolean } {
  if (value === SERVER_PIN) return { pinned_to_server: true };
  return { outpost: value, pinned_to_server: false };
}

// saveAgain saves the draft on top of what was saved before (#3881): an
// endpoint takes the new inputs and placement in place (the driver is the
// endpoint's for good, so it is not sent), and an endpoint a refused save did
// not make is made now. Nothing is deleted and nothing is made twice.
export async function saveAgain(made: Created, d: FlowDraft, io: Pick<FlowIO, "updateEndpoint" | "createEndpoint">): Promise<Created> {
  if (made.endpoint) {
    await io.updateEndpoint(made.endpoint, { inputs: filledInputs(d), ...placementPatch(d.outpost) });
    return made;
  }
  if (!d.driver) return made;
  const ep = await io.createEndpoint({ driver: d.driver, inputs: filledInputs(d), component: made.component, ...outpostPlacement(d.outpost) });
  return { ...made, endpoint: ep.id };
}

// undoCreated deletes what a save made, only behind the Delete a person
// pressed in Cancel's prompt (ADR-3881.2): the endpoint first, since a component
// that owns endpoints refuses its delete (#138).
export async function undoCreated(made: Created, io: Pick<FlowIO, "deleteEndpoint" | "deleteComponent">): Promise<void> {
  if (made.endpoint) await io.deleteEndpoint(made.endpoint);
  await io.deleteComponent(made.component);
}
