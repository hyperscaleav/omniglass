import { api } from "../api/client";
import { can, canFleet, type Me } from "./auth";
import { entityLabel } from "./entities";
import type { CreateStandardFromTemplateInputBody, TemplateBody, TemplateSlotBody } from "../api/api.gen";
import { query } from "@solidjs/router";

// The template catalog's data layer (#827, #1329): the binary's shipped
// templates, read-only, and the route that starts a standard from one. The
// standard template is the one kind left (ADR-3287): a system is created from a
// standard with a product per slot (lib/system_from_standard), a component from
// its product, and locations are the fleet's own. A template is an example an
// operator clones: creating a standard from one writes a standard the operator
// owns, and nothing points back at the template (ADR-0071). Shapes are the
// generated client's; everything below the fetches is pure, so the page's rules
// (what a form posts, where a success lands) are unit-tested without a server.

export type Template = TemplateBody;
export type TemplateKind = Template["kind"];
export type TemplateSlot = TemplateSlotBody;

export type StandardFromTemplateBody = CreateStandardFromTemplateInputBody;

// What a template is, in the words every surface that offers one teaches it
// with (the Templates rail, the create dialogs' choice).
export const TEMPLATE_HINT =
  "A template is an example you clone. Starting from one writes ordinary rows that are yours from that moment: nothing points back at the template, so a later release can change it without touching your fleet.";

// One cache entry for the whole catalog: the page and the Catalog's Templates
// count read the same list.
export const templatesQuery = query(listTemplates, "templates");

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

// --- Who may start one ---------------------------------------------------------

// What a start needs: POST /standards:createFromTemplate is gated by
// standard:create; a template that carries system event rules writes them
// and binds each to the new standard, so it also takes what those writes
// take (#3333): rule:create, and the standard binding's rule:read,
// standard:update and system:update.
export type Perm = readonly [string, string];

export function startNeeds(t: Template): Perm[] {
  const needs: Perm[] = [["standard", "create"]];
  if ((t.standard?.rules ?? []).length > 0) needs.push(["rule", "create"], ["rule", "read"], ["standard", "update"], ["system", "update"]);
  return needs;
}

export function missingNeeds(needs: Perm[], allow: (resource: string, action: string) => boolean): Perm[] {
  return needs.filter(([r, a]) => !allow(r, a));
}

// FLEET_NEEDS are the start's needs the route holds to an all-scope grant:
// the rules it writes are catalog rules bound across the fleet.
const FLEET_NEEDS = new Set(["rule:create", "system:update"]);

// startMissing is what a start needs that me lacks, judged as the route
// judges it: a fleet need counts only an all-scope grant (canFleet), so a
// location-scoped user is never offered a Start the server refuses.
export function startMissing(t: Template, me: Me | null | undefined): Perm[] {
  return missingNeeds(startNeeds(t), (r, a) => (FLEET_NEEDS.has(`${r}:${a}`) ? canFleet(me, r, a) : can(me, r, a)));
}

export const permText = (ps: Perm[]): string => ps.map(([r, a]) => `${r}:${a}`).join(", ");

// --- What a template creates ---------------------------------------------------

// summary is the one line a list row says about what the template makes.
// A variant names its parent by the parent template's label (the catalog
// passed as all), falling back to its name when the catalog lists none.
export function templateSummary(t: Template, all: Template[]): string {
  if (t.standard) {
    const slots = t.standard.slots?.length ?? 0;
    const head = `${slots} ${slots === 1 ? "slot" : "slots"}`;
    const parent = t.standard.parent;
    if (!parent) return head;
    const p = all.find((x) => x.name === parent);
    return `${head}, a variant of ${p ? entityLabel(p) : parent}`;
  }
  return "";
}

// The quorum cell: "2" for an exact slot, "1 to 3" for a capped range, "2 or
// more" for an uncapped one beyond its floor. A quorum of 0 is an optional slot.
export function quorumText(r: TemplateSlot): string {
  if (r.quorum === 0) return r.capacity == null ? "Optional" : `Optional, up to ${r.capacity}`;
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
// system create takes and which is unique, so the form's choice reads the same in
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
