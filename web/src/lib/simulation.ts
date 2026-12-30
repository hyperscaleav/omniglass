import { api } from "../api/client";
import type * as S from "../api/api.gen";
import { entityNameError } from "./names";
import { fmtCount } from "./format";
import { can, type Me } from "./auth";
import { query } from "@solidjs/router";
export { ENTITY_NAME_RE, entityNameError } from "./names";

// The simulation data layer (#890): thin typed wrappers over the generated client
// plus the pure rules the Simulation page and the simulated component drawer share. Shapes are
// the generated ones (api/simfleet.go, api/impairment.go). A simulated component
// is addressed by its component's uuid everywhere here, never its name: the seeded
// fleet reuses names across locations (thirty rooms each hold a `display-1`), so a
// name is ambiguous and the API answers it with a 404 listing the candidates.

export type SimFleet = S.SimFleetOutputBody;
export type SimOutpost = S.SimOutpostBody;
// The generated schema keeps its old name for the row type; the console calls it
// what it is, a simulated component.
export type SimComponent = S.SimDeviceBody;
export type SimImpairmentStatus = S.SimImpairmentStatus;
export type SimProfile = S.SimProfileBody;
export type ComponentSim = S.ComponentSimOutputBody;
export type SimSurface = S.SimSurfaceBody;
export type SimRoute = S.SimRouteBody;
export type SimSet = S.SimSetBody;
export type SimCommand = S.SimCommandBody;
export type SimOID = S.SimOIDBody;
export type SimResult = S.SimOperationResult;
// The meeting in a simulated component's room (#4301).
export type SimMeeting = S.SimMeetingOutputBody;
export type StartSimMeeting = Omit<S.StartSimMeetingInputBody, "$schema">;
export type SimMeetingOrigin = NonNullable<StartSimMeeting["origin"]>;
export type FireInput = Omit<S.FireSimInputBody, "$schema">;
export type AddSimComponent = Omit<S.AddSimComponentInputBody, "$schema">;
export type AddSimComponentResult = S.AddSimComponentOutputBody;
export type SimSystemPlan = S.SimSystemPlanOutputBody;
export type SimSlotFill = S.SimSlotFillBody;
export type AddSimSystem = Omit<S.AddSimSystemInputBody, "$schema">;
export type AddSimSystemResult = S.AddSimSystemOutputBody;

// The impairment as the console holds it: every field present, since a PUT
// replaces the whole impairment and a field left out reads as zero.
export type Impairment = {
  unplugged: boolean;
  latency_ms: number;
  jitter_ms: number;
  loss_pct: number;
  rate_kbit: number;
  // The named faults planted inside the component (#3175), by the names its
  // family declares; input only on a fault that takes one, absent for the
  // input the component has selected.
  faults: DeviceFault[];
};
export type DeviceFault = { name: string; input?: string };
export type FaultChoice = S.FaultChoiceBody;
// ImpairmentLike is an impairment as an answer may carry it: any field left
// out, the faults possibly null.
export type ImpairmentLike = Partial<Omit<Impairment, "faults">> & { faults?: readonly { name: string; input?: string }[] | null };

export const HEALTHY: Impairment = { unplugged: false, latency_ms: 0, jitter_ms: 0, loss_pct: 0, rate_kbit: 0, faults: [] };

// toggleFault plants (on) or lifts a fault by name, keeping the others in the
// order planted; planting one already there moves it to the input given (empty:
// the selected input).
export function toggleFault(faults: readonly DeviceFault[], name: string, on: boolean, input?: string): DeviceFault[] {
  const f: DeviceFault = input ? { name, input } : { name };
  const i = faults.findIndex((x) => x.name === name);
  if (!on) return faults.filter((x) => x.name !== name);
  if (i < 0) return [...faults, f];
  return faults.map((x, j) => (j === i ? f : x));
}

// faultWords is one planted fault as the summary says it.
const faultWords = (f: DeviceFault) => (f.input ? `${f.name} on ${f.input}` : f.name);

// mayChangeSim is whether the caller may break, repair and send to a simulated
// component: the row's own answer, by the checks the routes make. The bare
// permission says only that it is held somewhere (ADR-4076).
export const mayChangeSim = (sim: Pick<SimComponent, "actions"> | undefined): boolean => sim?.actions?.includes("update") ?? false;

// Every simulation read is named under this prefix, so one revalidate reaches them all.
export const SIMULATION_KEY = "simulation";
export const simulationQuery = query(getSimulation, SIMULATION_KEY);
export const simProfilesQuery = query(listSimProfiles, `${SIMULATION_KEY}/profiles`);
export const componentSimQuery = query(getComponentSim, `${SIMULATION_KEY}/component`);
export const impairmentQuery = query(getImpairment, `${SIMULATION_KEY}/impairment`);
export const simMeetingQuery = query(getSimMeeting, `${SIMULATION_KEY}/meeting`);
export const simPlanQuery = query(planSimSystem, `${SIMULATION_KEY}/plan`);

// How often each surface reads the fleet: the sidebar only needs to know a
// simulator is there, the page wants hits as they land.
export const SIDEBAR_POLL_MS = 10_000;
// While no simulator is connected the sidebar asks far less often: most
// installs never run one, and the door only needs to appear eventually.
export const SIDEBAR_IDLE_POLL_MS = 60_000;
export const PAGE_POLL_MS = 1_000;
// How long a row's flash lasts; shorter than the page poll so a component hit
// on every poll flashes once per poll instead of glowing steadily.
export const BLINK_MS = 700;

// sidebarPollMs: the sidebar's interval for the fleet it last read.
export function sidebarPollMs(f: SimFleet | undefined): number {
  return f?.connected ? SIDEBAR_POLL_MS : SIDEBAR_IDLE_POLL_MS;
}

// simulatorConnected is the nav's "simulator" condition (#890): a user
// who can read simulation, with a simulator connected to the server. The
// sidebar's Simulation door and Platform health's simulation section (#1647)
// both wait on it, so they appear and disappear together. A showcase (#3225)
// hides the lab's simulator surfaces whatever is connected.
export function simulatorConnected(me: Me | null | undefined, f: SimFleet | undefined, showcase = false): boolean {
  return !showcase && can(me, "simulation", "read") && f?.connected === true;
}

// planSimComponent previews a new simulated component of a product beside the
// outpost (#2460): the address it would answer on and the driver attach the
// simulator answers to. Creates and reserves nothing; the add-a-component flow
// fills its endpoint from it.
export type SimComponentPlan = S.PlanSimComponentOutputBody;
export const simComponentPlanQuery = query((outpost: string, product: string) => planSimComponent(outpost, product), `${SIMULATION_KEY}/component-plan`);
export async function planSimComponent(outpost: string, product: string): Promise<SimComponentPlan> {
  const { data, error } = await api.GET("/outposts/{outpost}/simulation/components:plan", { params: { path: { outpost }, query: { product } } });
  if (error) throw error;
  return data as SimComponentPlan;
}

export async function getSimulation(): Promise<SimFleet> {
  const { data, error } = await api.GET("/simulation");
  if (error) throw error;
  return data as SimFleet;
}

export async function listSimProfiles(): Promise<SimProfile[]> {
  const { data, error } = await api.GET("/simulation/profiles");
  if (error) throw error;
  return data?.profiles ?? [];
}

// componentSimPollMs: a component's page refreshes its simulation while it is
// simulated; a component that is not is read once and left alone, since the
// chip and the section mount on every component page.
export const componentSimPollMs = (d: Pick<ComponentSim, "simulated"> | undefined): number | false => (d?.simulated ? 5_000 : false);

export async function getComponentSim(id: string): Promise<ComponentSim> {
  const { data, error } = await api.GET("/components/{name}/simulation", { params: { path: { name: id } } });
  if (error) throw error;
  return data as ComponentSim;
}

export async function fireSim(id: string, body: FireInput): Promise<SimResult> {
  const { data, error } = await api.POST("/components/{name}/simulation:fire", { params: { path: { name: id } }, body });
  if (error) throw error;
  return data as SimResult;
}

export async function addSimComponent(outpost: string, body: AddSimComponent): Promise<AddSimComponentResult> {
  const { data, error } = await api.POST("/outposts/{outpost}/simulation/components", { params: { path: { outpost } }, body });
  if (error) throw error;
  return data as AddSimComponentResult;
}

export async function planSimSystem(standard: string): Promise<SimSystemPlan> {
  const { data, error } = await api.GET("/simulation/standards/{standard}:plan", { params: { path: { standard } } });
  if (error) throw error;
  return data as SimSystemPlan;
}

export async function addSimSystem(outpost: string, body: AddSimSystem): Promise<AddSimSystemResult> {
  const { data, error } = await api.POST("/outposts/{outpost}/simulation/systems", { params: { path: { outpost } }, body });
  if (error) throw error;
  return data as AddSimSystemResult;
}

export async function getImpairment(id: string): Promise<Impairment> {
  const { data, error } = await api.GET("/components/{name}/impairment", { params: { path: { name: id } } });
  if (error) throw error;
  return toImpairment(data);
}

export async function setImpairment(id: string, body: Impairment): Promise<Impairment> {
  const { data, error } = await api.PUT("/components/{name}/impairment", { params: { path: { name: id } }, body });
  if (error) throw error;
  return toImpairment(data);
}

export async function getSimMeeting(id: string): Promise<SimMeeting> {
  const { data, error } = await api.GET("/components/{name}/simulation/meeting", { params: { path: { name: id } } });
  if (error) throw error;
  return data as SimMeeting;
}

export async function startSimMeeting(id: string, body: StartSimMeeting): Promise<SimMeeting> {
  const { data, error } = await api.POST("/components/{name}/simulation/meeting", { params: { path: { name: id } }, body });
  if (error) throw error;
  return data as SimMeeting;
}

export async function setSimMeetingPeople(id: string, attendees: number): Promise<SimMeeting> {
  const { data, error } = await api.PATCH("/components/{name}/simulation/meeting", { params: { path: { name: id } }, body: { attendees } });
  if (error) throw error;
  return data as SimMeeting;
}

export async function endSimMeeting(id: string): Promise<void> {
  const { error } = await api.DELETE("/components/{name}/simulation/meeting", { params: { path: { name: id } } });
  if (error) throw error;
}

// wholeNumber reads a typed whole number in a range, or undefined.
export function wholeNumber(text: string, min: number, max: number): number | undefined {
  const t = text.trim();
  if (!/^\d+$/.test(t)) return undefined;
  const n = Number(t);
  return n >= min && n <= max ? n : undefined;
}

// toImpairment fills the fields an answer left out with zero, which is what the
// server means by an absent field.
export function toImpairment(f: ImpairmentLike | null | undefined): Impairment {
  return {
    unplugged: !!f?.unplugged,
    latency_ms: f?.latency_ms ?? 0,
    jitter_ms: f?.jitter_ms ?? 0,
    loss_pct: f?.loss_pct ?? 0,
    rate_kbit: f?.rate_kbit ?? 0,
    faults: (f?.faults ?? []).map((x) => (x.input ? { name: x.name, input: x.input } : { name: x.name })),
  };
}

// isImpaired: anything broken at all. A healthy component reads all zero.
export function isImpaired(i: ImpairmentLike | null | undefined): boolean {
  const f = toImpairment(i);
  return f.unplugged || f.latency_ms > 0 || f.jitter_ms > 0 || f.loss_pct > 0 || f.rate_kbit > 0 || f.faults.length > 0;
}

// impairmentSummary says what is broken in a few words, for the status badge's
// line beneath a degraded or not-applied impairment.
export function impairmentSummary(i: ImpairmentLike | null | undefined): string {
  const f = toImpairment(i);
  if (f.unplugged) return "unplugged";
  const parts: string[] = [];
  if (f.latency_ms > 0) parts.push(f.jitter_ms > 0 ? `${f.latency_ms} ms ±${f.jitter_ms}` : `${f.latency_ms} ms`);
  else if (f.jitter_ms > 0) parts.push(`±${f.jitter_ms} ms`);
  if (f.loss_pct > 0) parts.push(`${f.loss_pct}% loss`);
  if (f.rate_kbit > 0) parts.push(`${f.rate_kbit} kbit/s`);
  parts.push(...f.faults.map(faultWords));
  return parts.length ? parts.join(", ") : "healthy";
}

// A simulated component's status is the server's state, most urgent first:
// offline (its simulator stopped reporting), failed (handed over, not served),
// starting (added since the simulator's last pull, or handed over moments ago),
// running. Elsewhere is none of these: another component's simulation answers
// for this one (#4077). What an operator broke on it is not a status; it rides beside the
// status as its own fact.
export type SimState = SimComponent["status"];
export const SIM_STATES: readonly SimState[] = ["offline", "failed", "starting", "running", "elsewhere"];

// answeredByName is what the component that answers for this one is called: its
// label, else its name.
export const answeredByName = (s: { served_by?: string; served_by_label?: string }): string => s.served_by_label || s.served_by || "";

// ownSimulations are the rows that are simulations of their own, not ones
// another component answers for.
export const ownSimulations = (n: Pick<SimOutpost, "components">): SimComponent[] => (n.components ?? []).filter((c) => c.status !== "elsewhere");
export type SimStatus = {
  state: SimState;
  // The impairment set on the component, when one is.
  impairment?: {
    unplugged: boolean;
    // A few words: "unplugged", or the shaped traffic ("150 ms, 2.5% loss").
    summary: string;
    // Whether the simulator applied it (it may not: impairments unavailable on
    // the outpost, the change not yet reached it, or the component not served).
    applied: boolean;
    // Only faults inside the component (#3175), nothing on its link.
    inside?: boolean;
  };
};

// simStatus derives the status and the impairment beside it. The state is the
// server's, never altered by an impairment: an offline component with an
// impairment set still reads offline.
export function simStatus(d: Pick<SimComponent, "status" | "impairment" | "impaired">): SimStatus {
  if (!isImpaired(d.impairment)) return { state: d.status };
  const i = toImpairment(d.impairment);
  // Faults inside a component are pins, which hold whenever it runs; the
  // impairer that reports impaired lists only a link it shaped or cut (#3175).
  const inside = !isImpaired({ ...i, faults: [] });
  const status: SimStatus = {
    state: d.status,
    impairment: { unplugged: i.unplugged, summary: impairmentSummary(i), applied: inside ? d.status === "running" : d.impaired },
  };
  if (i.faults.length > 0) status.impairment!.inside = inside;
  return status;
}

// The impairment's ranges, as the API states them. A draft field is the text
// the operator typed; validation parses it so the inputs never carry a native
// constraint attribute (ADR-0113).
export const IMPAIRMENT_LIMITS = { latency_ms: 10_000, loss_pct: 100, rate_kbit: 10_000_000 } as const;

export type ImpairmentDraft = {
  unplugged: boolean;
  latency_ms: string;
  jitter_ms: string;
  loss_pct: string;
  rate_kbit: string;
  faults: DeviceFault[];
};
export type ImpairmentErrors = Partial<Record<"latency_ms" | "jitter_ms" | "loss_pct" | "rate_kbit", string>>;

// draftOf is a stored impairment as the form's fields. A zero field is empty
// (its placeholder reads 0), so a value typed into it replaces the zero
// rather than trailing it ("0100").
export function draftOf(i: Impairment): ImpairmentDraft {
  const text = (n: number) => (n === 0 ? "" : String(n));
  return {
    unplugged: i.unplugged,
    latency_ms: text(i.latency_ms),
    jitter_ms: text(i.jitter_ms),
    loss_pct: text(i.loss_pct),
    rate_kbit: text(i.rate_kbit),
    faults: i.faults ?? [],
  };
}

const INT_RE = /^\d+$/;
const DECIMAL_RE = /^\d+(\.\d+)?$/;

// parseImpairment validates a draft and, when it holds, returns the full body a
// PUT sends. Empty reads as zero, so clearing a field is how to stop impairing it.
export function parseImpairment(d: ImpairmentDraft): { value: Impairment | null; errors: ImpairmentErrors } {
  const errors: ImpairmentErrors = {};
  const int = (k: "latency_ms" | "jitter_ms" | "rate_kbit", max: number, what: string): number => {
    const raw = d[k].trim();
    if (raw === "") return 0;
    if (!INT_RE.test(raw)) {
      errors[k] = "A whole number.";
      return 0;
    }
    const n = Number(raw);
    if (n > max) errors[k] = `At most ${fmtCount(max)} ${what}.`;
    return n;
  };
  const latency = int("latency_ms", IMPAIRMENT_LIMITS.latency_ms, "ms");
  const rate = int("rate_kbit", IMPAIRMENT_LIMITS.rate_kbit, "kbit/s");
  const jitter = int("jitter_ms", IMPAIRMENT_LIMITS.latency_ms, "ms");
  if (!errors.jitter_ms && !errors.latency_ms && jitter > latency) errors.jitter_ms = "At most the latency.";
  let loss = 0;
  const lossRaw = d.loss_pct.trim();
  if (lossRaw !== "") {
    if (!DECIMAL_RE.test(lossRaw)) errors.loss_pct = "A percentage, like 2.5.";
    else {
      loss = Math.round(Number(lossRaw) * 100) / 100;
      if (loss > IMPAIRMENT_LIMITS.loss_pct) errors.loss_pct = "At most 100%.";
    }
  }
  if (Object.keys(errors).length) return { value: null, errors };
  return { value: { unplugged: d.unplugged, latency_ms: latency, jitter_ms: jitter, loss_pct: loss, rate_kbit: rate, faults: d.faults }, errors };
}

export function sameImpairment(a: Impairment, b: Impairment): boolean {
  const key = (i: Impairment) => (i.faults ?? []).map(faultWords).sort().join("|");
  return a.unplugged === b.unplugged && a.latency_ms === b.latency_ms && a.jitter_ms === b.jitter_ms && a.loss_pct === b.loss_pct && a.rate_kbit === b.rate_kbit && key(a) === key(b);
}

// risenHits compares a fresh read against the hit counts last seen and returns
// the components whose count rose, then remembers the fresh counts. The first
// read of a component seeds it without flashing: arriving on the page is not a hit.
export function risenHits(seen: Map<string, number>, rows: readonly SimComponent[]): string[] {
  const risen: string[] = [];
  for (const d of rows) {
    const before = seen.get(d.component_id);
    if (before !== undefined && d.hits > before) risen.push(d.component_id);
    seen.set(d.component_id, d.hits);
  }
  return risen;
}

export function totalHits(n: SimOutpost): number {
  return (n.components ?? []).reduce((sum, d) => sum + d.hits, 0);
}

// The connected simulator outposts: where a simulated component can be added.
export function connectedOutposts(f: SimFleet | undefined): string[] {
  return (f?.outposts ?? []).filter((n) => n.connected).map((n) => n.outpost);
}

// hitsByProtocol orders a component's per-protocol counts, busiest first.
export function hitsByProtocol(d: SimComponent): { protocol: string; hits: number }[] {
  return Object.entries(d.hits_by_protocol ?? {})
    .map(([protocol, hits]) => ({ protocol, hits }))
    .sort((a, b) => b.hits - a.hits || a.protocol.localeCompare(b.protocol));
}

// The add-component form's rule: the name on the shared entity name rule
// (lib/names); outpost and product must be chosen.
export type AddComponentDraft = { outpost: string; product: string; name: string; location: string };
export type AddComponentErrors = Partial<Record<keyof AddComponentDraft, string>>;

export function validateAddComponent(d: AddComponentDraft): AddComponentErrors {
  const e: AddComponentErrors = {};
  if (!d.outpost) e.outpost = "Choose the outpost whose simulator serves it.";
  if (!d.product) e.product = "Choose a simulated product.";
  const nameErr = d.name.trim() ? entityNameError(d.name.trim()) : "Name the new component.";
  if (nameErr) e.name = nameErr;
  return e;
}

// The add-system form's rule: outpost, standard and system type must be chosen;
// the name is optional (the server mints one from the type) but, when typed,
// follows the entity name rule.
export type AddSystemDraft = { outpost: string; standard: string; system_type: string; name: string; location: string };
export type AddSystemErrors = Partial<Record<keyof AddSystemDraft, string>>;

export function validateAddSystem(d: AddSystemDraft): AddSystemErrors {
  const e: AddSystemErrors = {};
  if (!d.outpost) e.outpost = "Choose the outpost whose simulator serves it.";
  if (!d.standard) e.standard = "Choose the standard the system is built to.";
  if (!d.system_type) e.system_type = "Choose the system's type.";
  const nameErr = entityNameError(d.name.trim());
  if (nameErr) e.name = nameErr;
  return e;
}

// addSystemBody turns a draft into the request, leaving out what was left empty.
export function addSystemBody(d: AddSystemDraft): AddSimSystem {
  const name = d.name.trim();
  return {
    standard: d.standard,
    system_type: d.system_type,
    ...(name ? { name } : {}),
    ...(d.location ? { location: d.location } : {}),
  };
}

// planShortfall: the slots a plan leaves short, and by how many in all.
export function planShortfall(p: SimSystemPlan | undefined): { slots: SimSlotFill[]; missing: number } {
  const slots = (p?.slots ?? []).filter((r) => (r.missing ?? 0) > 0 || !r.product);
  return { slots, missing: slots.reduce((n, r) => n + (r.missing ?? 0), 0) };
}

// surfaceKind says which fire form a surface takes: an HTTP call, a command
// line, or an SNMP get. Anything else (ICMP) cannot be fired from the console.
export type SurfaceKind = "http" | "command" | "snmp" | "none";
export function surfaceKind(s: SimSurface): SurfaceKind {
  if (!s.fireable) return "none";
  const p = s.protocol.toLowerCase();
  if (p === "http" || p === "https") return "http";
  if (p === "snmp") return "snmp";
  return "command";
}

// The fire request a chosen operation pre-fills; the operator may edit any of it.
export type FireDraft = { surface: string; kind: SurfaceKind; method: string; path: string; body: string; command: string; oid: string };

export function fireDraftFor(s: SimSurface, pick?: { route?: SimRoute; command?: SimCommand; oid?: SimOID }): FireDraft {
  return {
    surface: s.name,
    kind: surfaceKind(s),
    method: pick?.route?.method ?? "GET",
    path: pick?.route?.path ?? "/",
    body: pick?.route?.example?.trim() ?? "",
    command: (pick?.command?.example ?? pick?.command?.match ?? "").trim(),
    oid: pick?.oid?.oid ?? "",
  };
}

// fireBody turns a draft into the request, sending only what its kind reads.
export function fireBody(d: FireDraft): FireInput {
  if (d.kind === "http") return { surface: d.surface, method: d.method || "GET", path: d.path || "/", ...(d.body.trim() ? { body: d.body } : {}) };
  if (d.kind === "snmp") return { surface: d.surface, oid: d.oid.trim() };
  return { surface: d.surface, command: d.command };
}

export function fireReady(d: FireDraft): boolean {
  if (d.kind === "http") return !!d.path.trim();
  if (d.kind === "snmp") return !!d.oid.trim();
  if (d.kind === "command") return !!d.command.trim();
  return false;
}

// groupProducts lays the profile catalog out for a grouped picker: each
// profile's products under its manufacturer and model.
export function productGroups(profiles: readonly SimProfile[]): { label: string; products: string[] }[] {
  return profiles
    .map((p) => ({ label: `${p.manufacturer} ${p.model} (${p.device_type})`, products: p.products ?? [] }))
    .filter((g) => g.products.length > 0)
    .sort((a, b) => a.label.localeCompare(b.label));
}
