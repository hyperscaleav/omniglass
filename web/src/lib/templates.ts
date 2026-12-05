import { api } from "../api/client";
import type { CreateComponentFromTemplateInputBody, CreateComponentFromTemplateOutputBody, CreateLocationsFromTemplateInputBody, CreateLocationsFromTemplateOutputBody, CreateStandardFromTemplateInputBody, CreateSystemFromTemplateInputBody, CreateSystemFromTemplateOutputBody, TemplateBody, TemplateLocationBody, TemplateSlotBody } from "../api/api.gen";
import type { Chip } from "./predicate";
import { entityLabel } from "./entities";

// The template catalog's data layer (#827, #1329): the binary's shipped
// templates, read-only, and the four routes that start something from one. A
// template is an example an operator clones: creating a standard, a component,
// a system or a subtree of locations from a template writes ordinary rows the
// operator owns, and nothing points back at the template (ADR-0071). Shapes are
// the generated client's; everything below the fetches is pure, so the page's
// rules (which kinds a URL asks for, what a form posts, where a success lands)
// are unit-tested without a server.

export type Template = TemplateBody;
export type TemplateKind = Template["kind"];
export type TemplateLocation = TemplateLocationBody;
export type TemplateSlot = TemplateSlotBody;

export type StandardFromTemplateBody = CreateStandardFromTemplateInputBody;
export type ComponentFromTemplateBody = CreateComponentFromTemplateInputBody;
export type ComponentFromTemplateResult = CreateComponentFromTemplateOutputBody;
export type SystemFromTemplateBody = CreateSystemFromTemplateInputBody;
export type SystemFromTemplateResult = CreateSystemFromTemplateOutputBody;
export type LocationsFromTemplateBody = CreateLocationsFromTemplateInputBody;
export type LocationsFromTemplateResult = CreateLocationsFromTemplateOutputBody;

// What a template is, in the words every surface that offers one teaches it
// with (the Templates rail, the create dialogs' choice).
export const TEMPLATE_HINT =
  "A template is an example you clone. Starting from one writes ordinary rows that are yours from that moment: nothing points back at the template, so a later release can change it without touching your fleet.";

// The kinds in catalog order, and the one word an operator reads for each.
export const TEMPLATE_KINDS: TemplateKind[] = ["standard_template", "system_template", "location_template", "component_template"];
export const KIND_WORD: Record<TemplateKind, string> = {
  standard_template: "standard",
  system_template: "system",
  location_template: "location",
  component_template: "component",
};

// One cache entry for the whole catalog: the page and the Catalog's three
// Templates counts read the same list and filter it by kind.
export const TEMPLATES_KEY = ["templates"] as const;

export async function listTemplates(): Promise<Template[]> {
  const { data, error } = await api.GET("/templates", {});
  if (error) throw error;
  return data?.templates ?? [];
}

export async function createStandardFromTemplate(body: StandardFromTemplateBody): Promise<{ name: string }> {
  const { data, error } = await api.POST("/standards:createFromTemplate", { body });
  if (error) throw error;
  return data as { name: string };
}

export async function createComponentFromTemplate(body: ComponentFromTemplateBody): Promise<ComponentFromTemplateResult> {
  const { data, error } = await api.POST("/components:createFromTemplate", { body });
  if (error) throw error;
  return data as ComponentFromTemplateResult;
}

export async function createSystemFromTemplate(body: SystemFromTemplateBody): Promise<SystemFromTemplateResult> {
  const { data, error } = await api.POST("/systems:createFromTemplate", { body });
  if (error) throw error;
  return data as SystemFromTemplateResult;
}

export async function createLocationsFromTemplate(body: LocationsFromTemplateBody): Promise<LocationsFromTemplateResult> {
  const { data, error } = await api.POST("/locations:createFromTemplate", { body });
  if (error) throw error;
  return data as LocationsFromTemplateResult;
}

// --- Which kinds, and where they are asked for ------------------------------

const isKind = (s: string): s is TemplateKind => (TEMPLATE_KINDS as string[]).includes(s);

// parseKinds reads `?kind=` (a comma list, so the Catalog's Systems slot can ask
// for standard and system templates at once). Unknown words are dropped, the
// order is the catalog's, and an empty answer means every kind.
export function parseKinds(raw: string | string[] | undefined | null): TemplateKind[] {
  const s = Array.isArray(raw) ? raw.join(",") : (raw ?? "");
  const asked = new Set(s.split(",").map((x) => x.trim()).filter(isKind));
  return TEMPLATE_KINDS.filter((k) => asked.has(k));
}

// templatesHref is the address of the Templates page filtered to kinds, with a
// place to start at carried as the form's default target.
export function templatesHref(kinds: TemplateKind[], location?: string): string {
  const q = new URLSearchParams();
  if (kinds.length) q.set("kind", kinds.join(","));
  if (location) q.set("location", location);
  const qs = q.toString().replace(/%2C/g, ",");
  return `/templates${qs ? `?${qs}` : ""}`;
}

// The kind a fleet create flow starts from: a location's create starts from a
// location template, the others from their own kind.
export const CREATE_KIND: Record<"location" | "system" | "component", TemplateKind> = {
  location: "location_template",
  system: "system_template",
  component: "component_template",
};

// The kind facet is the URL's: an equals chip on `kind` is the `?kind=` list,
// and every other chip stays the page's own. kindChip builds the chip from the
// URL; splitKindChip reads an edited chip set back into the two halves.
export const KIND_FACET = "kind";

export function kindChip(kinds: TemplateKind[]): Chip[] {
  return kinds.length ? [{ key: KIND_FACET, op: "eq", values: [...kinds] }] : [];
}

export function splitKindChip(chips: Chip[]): { kinds: TemplateKind[]; rest: Chip[] } {
  const kinds = new Set<TemplateKind>();
  const rest: Chip[] = [];
  for (const c of chips) {
    if (c.key === KIND_FACET && c.op === "eq") {
      for (const v of c.values) if (isKind(v)) kinds.add(v);
    } else {
      rest.push(c);
    }
  }
  return { kinds: TEMPLATE_KINDS.filter((k) => kinds.has(k)), rest };
}

export function ofKinds(rows: Template[], kinds: TemplateKind[]): Template[] {
  return kinds.length ? rows.filter((t) => kinds.includes(t.kind)) : rows;
}

// --- Who may start one ---------------------------------------------------------

// The permission a kind's start route is gated by: each :createFromTemplate
// writes the collection it is a custom method on.
export const START_RESOURCE: Record<TemplateKind, "standard" | "system" | "location" | "component"> = {
  standard_template: "standard",
  system_template: "system",
  location_template: "location",
  component_template: "component",
};

// The full set a start needs, mirroring the routes (internal/api/from_template.go):
// each route is gated by one create permission and then requires the rest of
// what its pieces write, and a plan that creates a standard from its template
// needs standard:create (the storage refuses it without). The form's own choices move the
// set: an address needs endpoint:create, and a system built to a standard the
// fleet does not hold creates it from its template. held answers whether the fleet holds a
// standard of that name.
export type Perm = readonly [string, string];
export type StartContext = {
  all: Template[];
  held: (standard: string) => boolean;
  // The form's Standard choice for a system template; empty takes the template's.
  standard?: string;
  // Whether any address is entered (an attach).
  address?: boolean;
};

const SYSTEM_NEEDS: Perm[] = [["system", "create"], ["system", "read"], ["system", "update"], ["component", "create"], ["component", "update"]];

// The standards a location template's systems are built to.
function locationStandards(p: TemplateLocation, all: Template[]): string[] {
  const out: string[] = [];
  for (const r of locationTreeRows(p)) {
    if (r.kind !== "system") continue;
    const st = all.find((x) => x.kind === "system_template" && x.name === r.template)?.system?.standard;
    if (st) out.push(st);
  }
  return out;
}

export function startNeeds(t: Template, ctx: StartContext): Perm[] {
  const needs: Perm[] = [];
  const add = (p: Perm) => { if (!needs.some((n) => n[0] === p[0] && n[1] === p[1])) needs.push(p); };
  switch (t.kind) {
    case "standard_template":
      add(["standard", "create"]);
      break;
    case "component_template":
      add(["component", "create"]);
      if (Object.keys(t.component?.properties ?? {}).length) add(["component", "update"]);
      if (ctx.address) add(["endpoint", "create"]);
      break;
    case "system_template": {
      SYSTEM_NEEDS.forEach(add);
      const std = ctx.standard || t.system?.standard || "";
      if (std && !ctx.held(std)) add(["standard", "create"]);
      if (ctx.address) add(["endpoint", "create"]);
      break;
    }
    case "location_template": {
      add(["location", "create"]);
      const stds = t.location ? locationStandards(t.location, ctx.all) : [];
      const carries = t.location ? locationTreeRows(t.location).some((r) => r.kind === "system") : false;
      if (carries) SYSTEM_NEEDS.forEach(add);
      if (stds.some((s) => !ctx.held(s))) add(["standard", "create"]);
      break;
    }
  }
  return needs;
}

export function missingNeeds(needs: Perm[], allow: (resource: string, action: string) => boolean): Perm[] {
  return needs.filter(([r, a]) => !allow(r, a));
}

export const permText = (ps: Perm[]): string => ps.map(([r, a]) => `${r}:${a}`).join(", ");

// --- What a template creates ---------------------------------------------------

// summary is the one line a list row says about what the template makes.
export function templateSummary(t: Template): string {
  if (t.standard) {
    const slots = t.standard.slots?.length ?? 0;
    const head = `${slots} ${slots === 1 ? "slot" : "slots"}`;
    return t.standard.parent ? `${head}, a variant of ${t.standard.parent}` : head;
  }
  if (t.system) {
    const fills = Object.values(t.system.slots ?? {});
    const empty = fills.filter(isEmptyFill).length;
    const filled = fills.length - empty;
    const parts = [`built to ${t.system.standard}`];
    if (filled) parts.push(`${filled} ${filled === 1 ? "component" : "components"}`);
    if (empty) parts.push(`${empty} ${empty === 1 ? "slot" : "slots"} to fill`);
    return parts.join(", ");
  }
  if (t.location) {
    const rows = locationTreeRows(t.location);
    const locations = rows.filter((r) => r.kind === "location").length;
    const systems = rows.filter((r) => r.kind === "system").length;
    const p = `${locations} ${locations === 1 ? "location" : "locations"}`;
    return systems ? `${p}, ${systems} ${systems === 1 ? "system" : "systems"}` : p;
  }
  if (t.component) return t.component.product;
  return "";
}

// A location template's subtree, flattened in pre-order for the indented tree: a
// location row, then the systems that land in it, then the locations beneath it.
export type LocationTreeRow =
  | { kind: "location"; depth: number; type: string; name?: string; label?: string }
  | { kind: "system"; depth: number; template: string; label?: string };

export function locationTreeRows(p: TemplateLocation, depth = 0): LocationTreeRow[] {
  const out: LocationTreeRow[] = [{ kind: "location", depth, type: p.type, name: p.name, label: p.label }];
  for (const s of p.systems ?? []) out.push({ kind: "system", depth: depth + 1, template: s.template, label: s.label });
  for (const c of p.locations ?? []) out.push(...locationTreeRows(c, depth + 1));
  return out;
}

// A slot a system template staffs, with how many components fill it and what
// fills it. The count is the quorum of the standard the plan builds to: the
// fleet's own standard of that name when it holds one (its slots passed as
// `held`, which is what the route reads), else the standard template it creates the standard from
// (one when the catalog does not hold that either). A slot the template leaves
// empty (#3284) gets no component: its count is zero, to fill later.
export type SlotFill = { slot: string; label: string; count: number; fill: string; empty: boolean };

const isEmptyFill = (f: { component?: string; product?: string }): boolean => !f.component && !f.product;
type DeclaredLike = { name: string; label?: string; quorum: number };

export function systemSlotFills(t: Template, all: Template[], held?: DeclaredLike[]): SlotFill[] {
  if (!t.system) return [];
  const tpl = all.find((x) => x.kind === "standard_template" && x.name === t.system!.standard);
  const slots: DeclaredLike[] = held ?? tpl?.standard?.slots ?? [];
  const declared = new Map(slots.map((r) => [r.name, r]));
  return Object.entries(t.system.slots ?? {})
    .map(([slot, f]) => {
      const r = declared.get(slot);
      const comp = f.component ? all.find((x) => x.kind === "component_template" && x.name === f.component) : undefined;
      const empty = isEmptyFill(f);
      return {
        slot,
        label: r ? entityLabel(r) : slot,
        count: empty ? 0 : Math.max(1, r?.quorum ?? 1),
        fill: comp ? entityLabel(comp) : (f.component ?? f.product ?? ""),
        empty,
      };
    })
    .sort((a, b) => declaredOrder(slots, a.slot) - declaredOrder(slots, b.slot) || a.slot.localeCompare(b.slot));
}

function declaredOrder(slots: DeclaredLike[], slot: string): number {
  const i = slots.findIndex((r) => r.name === slot);
  return i < 0 ? Number.MAX_SAFE_INTEGER : i;
}

// The quorum cell: "2" for an exact slot, "1 to 3" for a capped range, "2 or
// more" for an uncapped one beyond its floor.
export function quorumText(r: TemplateSlot): string {
  if (r.capacity == null) return r.quorum > 1 ? `${r.quorum} or more` : "1 or more";
  return r.capacity === r.quorum ? String(r.quorum) : `${r.quorum} to ${r.capacity}`;
}

// A declared value, read back as text for a fact.
export function valueText(v: unknown): string {
  return typeof v === "string" ? v : JSON.stringify(v);
}

// --- What each form posts -----------------------------------------------------

const opt = (s: string | undefined): string | undefined => (s && s.trim() ? s.trim() : undefined);

export type StandardDraft = { name: string; label: string; parent: string };

export function standardBody(template: string, d: StandardDraft): StandardFromTemplateBody {
  return { template, name: opt(d.name), label: opt(d.label), parent: opt(d.parent) };
}

export type ComponentDraft = {
  location: string;
  name: string;
  label: string;
  outpost: string;
  address: string;
  // A driver secret input's name -> the name of a secret of yours; empty omits it.
  secrets: Record<string, string>;
};

// The driver input an address rides on (template.AddressInput in Go).
export const ADDRESS_INPUT = "host";

export function componentBody(template: string, d: ComponentDraft): ComponentFromTemplateBody {
  const inputs: Record<string, string> = {};
  if (opt(d.address)) inputs[ADDRESS_INPUT] = d.address.trim();
  for (const [k, v] of Object.entries(d.secrets)) if (opt(v)) inputs[k] = v.trim();
  return {
    template,
    location: opt(d.location),
    name: opt(d.name),
    label: opt(d.label),
    outpost: opt(d.outpost),
    inputs: Object.keys(inputs).length ? inputs : undefined,
  };
}

export type SystemDraft = {
  location: string;
  name: string;
  label: string;
  standard: string;
  outpost: string;
  // Per slot, one address per component slot in order; an empty one leaves
  // that component unattached.
  addresses: Record<string, string[]>;
};

export function systemBody(template: string, d: SystemDraft): SystemFromTemplateBody {
  const attach: Record<string, Record<string, string>[]> = {};
  for (const [slot, list] of Object.entries(d.addresses)) {
    // Keep the slots in order up to the last address given, so the second
    // component of a slot can attach while the first does not.
    let last = -1;
    list.forEach((a, i) => { if (opt(a)) last = i; });
    if (last < 0) continue;
    attach[slot] = list.slice(0, last + 1).map((a): Record<string, string> => (opt(a) ? { [ADDRESS_INPUT]: a.trim() } : {}));
  }
  return {
    template,
    location: opt(d.location),
    name: opt(d.name),
    label: opt(d.label),
    standard: opt(d.standard),
    outpost: opt(d.outpost),
    attach: Object.keys(attach).length ? attach : undefined,
  };
}

export type LocationsDraft = { parent: string; name: string; label: string };

export function locationsBody(template: string, d: LocationsDraft): LocationsFromTemplateBody {
  return { template, parent: opt(d.parent), name: opt(d.name), label: opt(d.label) };
}

// An address with no outpost to place its endpoint on is refused by the API
// (422); the form says so beside the outpost before submit.
export function needsOutpost(d: { outpost: string; address?: string; addresses?: Record<string, string[]> }): boolean {
  if (opt(d.outpost)) return false;
  if (opt(d.address)) return true;
  return Object.values(d.addresses ?? {}).some((l) => l.some((a) => !!opt(a)));
}

// --- Where a success lands ------------------------------------------------------

// FROM_PARAM carries the template's name to the created row's page, where the
// notice says it is now the operator's own.
export const FROM_PARAM = "from";

export function landingHref(base: string, template: string, extra: Record<string, string> = {}): string {
  const q = new URLSearchParams({ ...extra, [FROM_PARAM]: template });
  return `${base}?${q.toString()}`;
}

// --- Which place --------------------------------------------------------------

// A location is offered and posted by its dotted path (hq.west.level-2), which the
// start routes take and which is unique, so the form's choice reads the same in
// a script as on screen; a row the list has not pathed yet falls back to its
// uuid. locationRef resolves a carried default (the create flows carry a uuid) to
// that value.
type LocationRow = { id: string; name: string; path?: string };

export function locationValue(l: LocationRow): string {
  return l.path || l.id;
}

export function locationRef(rows: LocationRow[], ref: string | undefined): string {
  if (!ref) return "";
  const hit = rows.find((l) => l.id === ref || l.path === ref) ?? (rows.filter((l) => l.name === ref).length === 1 ? rows.find((l) => l.name === ref) : undefined);
  return hit ? locationValue(hit) : ref;
}
