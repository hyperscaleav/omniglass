import { api } from "../api/client";
import { RULE_FIELD_LABELS } from "./rule_words";
import type {
  CalcBindingViewRow,
  EffectiveCalcRuleBody,
  EffectiveEventRuleBody,
  EffectiveSystemEventRuleBody,
  EventBindingViewRow,
  SystemBindingViewRow,
} from "../api/api.gen";
import type { DrawerKind } from "./drawer_address";
import type { CatalogNameRef } from "./catalog_key";
import { query } from "@solidjs/router";
import { keyPrefix } from "./read";

// Rule bindings in the console (#3224, #3257): one model for every rule kind.
// A rule is written once in a catalog and applies where a binding says: a
// component rule on a product (every component built from it) or one
// component (and an event rule on a transport too: every component with an
// endpoint on it), a system rule on a standard (every system built to it) or
// one system. A binding to one point may override the rule's fields, and the most
// specific binding wins. An entity reads its effective rules, each field
// marked with where its value came from: the rule itself, or the binding at a
// point.
//
// The four kinds differ only in their routes and wire shapes, and the points
// only in their words, so each is a row of KINDS or ENTITIES and
// every surface (a rule's bindings, an entity's effective rules, the override
// editor) is the same component configured by them. Values are carried as
// text, the form an operator reads and types, and turned into each kind's
// wire shape here, once.
//
// The server is the one authority on what the caller may do: the console
// reads these surfaces through views (/views/...), whose rows carry it (an
// entity's `actions`, a binding's `actions`, a rule's `bind_points`),
// computed by the checks the writes take, and never works it out; the public
// routes stay plain resource reads, and every write goes through them. A binding is found by its id (the
// entity's own is `here_binding_id`) and a point by its uuid, never by a
// name two placements may share.

export type RuleKind = "component-event" | "system-event" | "component-calc" | "system-calc";
export type EntityKind = "product" | "component" | "standard" | "system";
// platform is the one point with no row of its own: every system (#3645).
export type PointKind = EntityKind | "transport" | "platform";
export type FieldKey = "enabled" | "severity" | "fire_criteria" | "fire_sustain" | "clear_criteria" | "clear_sustain" | "reduce";
export type FieldControl = "toggle" | "severity" | "expression" | "duration";
export type FieldSpec = { key: FieldKey; label: string; control: FieldControl };
export type FieldSource = { from: string; bindingId?: string };

export type KindConfig = {
  // What the rule is called in a sentence, and the eyebrow over a group of them.
  noun: string;
  title: string;
  // The broad point first (product, standard), then the narrow one, then any
  // other broad point the kind binds at (a transport, for an event rule).
  points: PointKind[];
  fields: FieldSpec[];
  // The catalog page a rule of the kind opens on, when it has one.
  page?: DrawerKind;
  // What a rule of the kind reads or writes, as the row says it.
  subjectVerb: "reads" | "writes";
};

// Every kind speaks one wire shape (#3329): an expression is {expr} (an
// empty object inherits on a binding) and a sustain a Go duration (null
// inherits), so the two event kinds share their fields, and the calc kinds
// theirs.
const EVENT_FIELDS: FieldSpec[] = [
  { key: "enabled", label: "Enabled", control: "toggle" },
  { key: "severity", label: RULE_FIELD_LABELS.severity, control: "severity" },
  { key: "fire_criteria", label: RULE_FIELD_LABELS.fireCriteria, control: "expression" },
  { key: "fire_sustain", label: RULE_FIELD_LABELS.fireSustain, control: "duration" },
  { key: "clear_criteria", label: RULE_FIELD_LABELS.clearCriteria, control: "expression" },
  { key: "clear_sustain", label: RULE_FIELD_LABELS.clearSustain, control: "duration" },
];
const CALC_FIELDS: FieldSpec[] = [
  { key: "enabled", label: "Enabled", control: "toggle" },
  { key: "reduce", label: "Reduce", control: "expression" },
];

export const KINDS: Record<RuleKind, KindConfig> = {
  "component-event": { noun: "event rule", title: "Event rules", points: ["product", "component", "transport"], fields: EVENT_FIELDS, page: "event_rule", subjectVerb: "reads" },
  "component-calc": { noun: "calc rule", title: "Calc rules", points: ["product", "component"], fields: CALC_FIELDS, page: "calc_rule", subjectVerb: "writes" },
  "system-event": { noun: "system event rule", title: "Event rules", points: ["standard", "system"], fields: EVENT_FIELDS, page: "system_event_rule", subjectVerb: "reads" },
  "system-calc": { noun: "system calc rule", title: "Calc rules", points: ["standard", "system"], fields: CALC_FIELDS, page: "system_calc_rule", subjectVerb: "writes" },
};

export type EntityConfig = {
  kinds: RuleKind[];
  // A broad point: a catalog row (addressed by namespace and uuid) whose
  // binding reaches every owner built from or to it.
  broad: boolean;
  // The owner a binding at the point reaches, and how ("built from it").
  owner: string;
  reaches: string;
  // The choice a bind form offers for this point.
  choice: string;
  // What an empty kind says, its noun filled in.
  empty: (noun: string) => string;
};

export const ENTITIES: Record<PointKind, EntityConfig> = {
  product: {
    kinds: ["component-event", "component-calc"], broad: true, owner: "component", reaches: "built from it", choice: "A product",
    empty: (n) => `No ${n} is bound to this product. Bind one to evaluate it on every component built from it.`,
  },
  component: {
    kinds: ["component-event", "component-calc"], broad: false, owner: "component", reaches: "", choice: "One component",
    empty: (n) => `No ${n} applies here. Bind one to evaluate it on this component alone.`,
  },
  standard: {
    kinds: ["system-event", "system-calc"], broad: true, owner: "system", reaches: "built to it", choice: "A standard",
    empty: (n) => `No ${n} is bound to this standard. Bind one to evaluate it on every system built to it.`,
  },
  system: {
    kinds: ["system-event", "system-calc"], broad: false, owner: "system", reaches: "", choice: "One system",
    empty: (n) => `No ${n} applies here. Bind one to evaluate it on this system alone.`,
  },
  // A transport is a code registry row (ADR-0073), named and never a page:
  // a binding there reaches every component with an endpoint on it.
  transport: {
    kinds: ["component-event"], broad: true, owner: "component", reaches: "with an endpoint on it", choice: "A transport",
    empty: (n) => `No ${n} is bound to this transport. Bind one to evaluate it on every component with an endpoint on it.`,
  },
  // Only a rule that ships is bound here, and never from the console: it is
  // not a point a bind form offers.
  platform: {
    kinds: ["system-event"], broad: true, owner: "system", reaches: "", choice: "Every system",
    empty: (n) => `No ${n} is bound to every system.`,
  },
};

export const an = (noun: string) => (/^[aeiou]/.test(noun) ? `an ${noun}` : `a ${noun}`);

// boundNowhereWords is what a rule bound nowhere says, in its kind's points:
// each broad point and what it covers, then the one narrow point. The list holds
// only what the reader may read, so only one who may read it all is told the
// rule is bound nowhere (#4137); the advice is for one who may bind.
export function boundNowhereWords(kind: RuleKind, all = true, mayBind = true): string {
  const pts = KINDS[kind].points;
  const broad = pts.filter((pt) => ENTITIES[pt].broad).map((pt) => `to ${an(pt)} to cover every ${ENTITIES[pt].owner} ${ENTITIES[pt].reaches}`);
  const narrow = pts.find((pt) => !ENTITIES[pt].broad);
  const claim = all ? "Bound nowhere, so it evaluates nothing." : "No binding you can see.";
  return mayBind ? `${claim} Bind it ${broad.join(", ")}, or to one ${narrow}.` : claim;
}

// ---- the normalized shapes -----------------------------------------------------

export type EffectiveRule = {
  kind: RuleKind;
  rule: string;
  namespace: string;
  // The rule's uuid, where the read carries it (a system event rule's): it
  // stays the same when the rule is renamed.
  ruleId?: string;
  label?: string;
  // What the rule checks, in its author's words.
  description?: string;
  enabled: boolean;
  severity?: string;
  // Each overridable field's value as text ("" for none), and where it came from.
  values: Partial<Record<FieldKey, string>>;
  from: Partial<Record<FieldKey, FieldSource>>;
  boundVia: string[];
  // What the rule reads (an event rule's key) or writes (a calc rule's key).
  subject: string;
  // Why the rule in force here does not compile, when it does not.
  problem?: string;
  // The binding at the entity read, when the rule has one there.
  hereId?: string;
  hereOfficial: boolean;
  raw: EffectiveEventRuleBody | EffectiveSystemEventRuleBody | EffectiveCalcRuleBody;
};

// rowKey is what a list of effective rules holds a row by: the rule's uuid,
// so a rename leaves the row as it is (#4441), else its namespace and name (a
// builtin and a local rule may share a name).
export const rowKey = (r: Pick<EffectiveRule, "ruleId" | "namespace" | "rule">): string => r.ruleId ?? `${r.namespace}/${r.rule}`;

// An entity's effective rules of one kind, and what the caller may do there.
export type EffectiveSet = { rules: EffectiveRule[]; actions: string[] };

export type RuleBinding = {
  id: string;
  address: string;
  point: PointKind;
  pointId?: string;
  name: string;
  official: boolean;
  overrides: Partial<Record<FieldKey, string>>;
  actions: string[];
};

// A rule's bindings, and the points the caller may bind it at.
export type BindingSet = { bindings: RuleBinding[]; bindPoints: PointKind[] };

const sources = (fields: Record<string, { from: string; binding_id?: string }> | undefined, keys: FieldKey[]) => {
  const out: Partial<Record<FieldKey, FieldSource>> = {};
  for (const k of keys) {
    const f = fields?.[k];
    out[k] = f ? (f.binding_id ? { from: f.from, bindingId: f.binding_id } : { from: f.from }) : { from: "rule" };
  }
  return out;
};

// normalizeEffective reads any kind's effective rule into the one shape.
export function normalizeEffective(kind: RuleKind, body: EffectiveEventRuleBody | EffectiveSystemEventRuleBody | EffectiveCalcRuleBody): EffectiveRule {
  const keys = KINDS[kind].fields.map((f) => f.key);
  const base = {
    kind, rule: body.rule, namespace: body.rule_namespace, enabled: body.enabled, boundVia: body.bound_via ?? [], from: sources(body.fields, keys),
    hereId: body.here_binding_id || undefined, hereOfficial: !!body.here_binding_official, raw: body,
  };
  if (kind === "component-calc" || kind === "system-calc") {
    const b = body as EffectiveCalcRuleBody;
    return { ...base, subject: b.output_key, problem: b.calc_error?.message, values: { enabled: String(b.enabled), reduce: b.reduce.expr } };
  }
  // Both event kinds: one shape, differing only in what they read (a
  // component rule its sample key, a system rule the keys on its slots).
  const b = body as EffectiveEventRuleBody | EffectiveSystemEventRuleBody;
  const subject = "sample_key" in b ? b.sample_key : (b.reads ?? []).map((r) => `${r.slot}.${r.key}`).join(", ");
  return {
    ...base, ruleId: "rule_id" in b ? b.rule_id : undefined, label: "label" in b ? b.label : undefined, description: ("description" in b ? b.description : undefined) || undefined, severity: b.severity, subject, problem: b.criteria_error?.message,
    values: { enabled: String(b.enabled), severity: b.severity ?? "", fire_criteria: b.fire_criteria.expr, fire_sustain: b.fire_sustain, clear_criteria: b.clear_criteria?.expr ?? "", clear_sustain: b.clear_sustain },
  };
}

type AnyBindingRow = EventBindingViewRow | SystemBindingViewRow | CalcBindingViewRow;

// normalizeBinding reads any kind's bindings view row into the one shape: its
// point, the point's uuid and name, the fields it overrides as text, and what
// the caller may do to it (the view's hint).
export function normalizeBinding(row: AnyBindingRow): RuleBinding {
  const body = row.binding;
  const o: Partial<Record<FieldKey, string>> = {};
  const ov = body.overrides as Record<string, unknown>;
  if (ov.enabled !== undefined && ov.enabled !== null) o.enabled = String(ov.enabled);
  if (typeof ov.severity === "string") o.severity = ov.severity;
  for (const k of ["fire_criteria", "clear_criteria", "reduce"] as const) {
    const v = (ov[k] as { expr?: string } | undefined)?.expr;
    if (v !== undefined) o[k] = v;
  }
  for (const k of ["fire_sustain", "clear_sustain"] as const) {
    const v = ov[k];
    if (typeof v === "string" && v !== "") o[k] = v;
  }
  return {
    id: body.id, address: body.address, point: body.point as PointKind, pointId: body.point_id || undefined, name: body.point_name,
    official: body.official, overrides: o, actions: row.actions ?? [],
  };
}

// ---- provenance and words ------------------------------------------------------

// fieldOrigin says where one field of an effective rule came from, as seen from
// the entity it is read on: overridden here (the binding at the entity's own
// point), or inherited from the rule, its product or standard, or a transport.
export function fieldOrigin(
  src: FieldSource | undefined,
  here: EntityKind,
  names: { rule?: string; parent?: string; transport?: string },
): { overridden: boolean; words: string; source?: string } {
  const from = src?.from ?? "rule";
  if (from === here) return { overridden: true, words: "overridden here" };
  if (from === "product" || from === "standard") return { overridden: false, words: `from its ${from}`, source: `${from} ${names.parent ?? ""}`.trim() };
  if (from === "transport") return { overridden: false, words: `from transport ${names.transport ?? ""}`.trim(), source: `transport ${names.transport ?? ""}`.trim() };
  if (from === "platform") return { overridden: false, words: "from every system", source: "the binding to every system" };
  return { overridden: false, words: "from the rule", source: `rule ${names.rule ?? ""}`.trim() };
}

export function overriddenHere(from: Partial<Record<FieldKey, FieldSource>>, here: EntityKind): number {
  return Object.values(from).filter((s) => s?.from === here).length;
}

// viaWords says how a rule reaches an entity: bound here, through its product
// or standard, through a transport, or bound to every system.
export function viaWords(via: string[], here: EntityKind): string {
  const parts: string[] = [];
  if (via.includes(here)) parts.push("bound here");
  for (const v of via) {
    if (v === here) continue;
    if (v.startsWith("transport:")) parts.push(`through transport ${v.slice("transport:".length)}`);
    else if (v === "transport") parts.push("through its transport");
    else if (v === "platform") parts.push(parts.length ? "to every system" : "bound to every system");
    else parts.push(`through its ${v}`);
  }
  return parts.join(" and ");
}

// The transport a probe rule reaches a component through, from its bound_via.
export const transportOf = (via: string[]): string | undefined => via.find((v) => v.startsWith("transport:"))?.slice("transport:".length);

export const controlOf = (kind: RuleKind, key: FieldKey): FieldControl | undefined => KINDS[kind].fields.find((f) => f.key === key)?.control;

// sustainText is a sustain as an operator reads it: a duration as written,
// nothing at all "at once".
export function sustainText(v: string): string {
  return v === "0" || v === "0s" ? "at once" : v;
}

// bindingWords summarizes what a binding overrides, in a line.
export function bindingWords(o: Partial<Record<FieldKey, string>>): string {
  const sustain = (k: FieldKey) => sustainText(o[k]!);
  const parts: string[] = [];
  if (o.enabled === "false") parts.push("disabled here");
  if (o.enabled === "true") parts.push("enabled here");
  if (o.severity) parts.push(`severity ${o.severity}`);
  if (o.fire_criteria) parts.push(`fires when ${o.fire_criteria}`);
  if (o.fire_sustain) parts.push(`fire after ${sustain("fire_sustain")}`);
  if (o.clear_criteria) parts.push(`clears when ${o.clear_criteria}`);
  if (o.clear_sustain) parts.push(`clear after ${sustain("clear_sustain")}`);
  if (o.reduce) parts.push(`reduce ${o.reduce}`);
  // A binding that overrides nothing says nothing: the quiet state takes no space.
  return parts.join(", ");
}

// ---- writes, as each kind's wire shape --------------------------------------------

const GO_DURATION = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;

// isDuration says whether text is a Go duration a sustain takes ("0" too).
export const isDuration = (t: string): boolean => t === "0" || GO_DURATION.test(t);

// overrideError checks an override's text before it is written: a sentence, or
// undefined when it may be sent.
export function overrideError(kind: RuleKind, key: FieldKey, text: string): string | undefined {
  const t = text.trim();
  const control = controlOf(kind, key);
  if (control === "expression" && !t) return "Write an expression, or inherit the rule's.";
  if (control === "severity" && !t) return "Pick a level, or inherit the rule's.";
  if (control === "duration" && !isDuration(t)) return "A duration, e.g. 30s or 5m.";
  return undefined;
}

// overrideBody is the write that sets one field at a binding.
export function overrideBody(kind: RuleKind, key: FieldKey, text: string): Record<string, unknown> {
  const t = text.trim();
  const control = controlOf(kind, key);
  if (control === "toggle") return { [key]: t === "true" };
  if (control === "severity") return { [key]: t };
  if (control === "expression") return { [key]: { expr: t } };
  return { [key]: t === "0" ? "0s" : t };
}

// clearBody is the write that returns one field to inheriting: an empty
// object for an expression, null for anything else.
export function clearBody(kind: RuleKind, key: FieldKey): Record<string, unknown> {
  return controlOf(kind, key) === "expression" ? { [key]: {} } : { [key]: null };
}

// bindBody is a create's body: the point it binds, by uuid (a transport by
// its name), and any overrides it sets.
export function bindBody(point: PointKind, target: string, overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return { [point]: target, ...overrides };
}

// ---- I/O ------------------------------------------------------------------------

// The four kinds' routes, one row each: the API names the component event and
// calc catalogs /event-rules and /calc-rules.
const BASE: Record<RuleKind, string> = {
  "component-event": "/event-rules",
  "system-event": "/system-event-rules",
  "component-calc": "/calc-rules",
  "system-calc": "/system-calc-rules",
};

export const BINDINGS_PREFIX = "rule-bindings";
export const EFFECTIVE_PREFIX = "effective-rules";
export const bindingsQuery = query((kind: RuleKind, namespace: string, name: string) => listBindings(kind, { namespace, name }), BINDINGS_PREFIX);
export const bindOptionsQuery = query(
  (kind: RuleKind, namespace: string, name: string, point: PointKind) => listBindOptions(kind, { namespace, name }, point),
  `${BINDINGS_PREFIX}/options`,
);
// ruleBindingsKeys is every bindings read of one rule (the bindings and the
// bind options), for revalidate.
export const ruleBindingsKeys = (kind: RuleKind, ref: CatalogNameRef): string[] => [
  keyPrefix(bindingsQuery, kind, ref.namespace, ref.name),
  keyPrefix(bindOptionsQuery, kind, ref.namespace, ref.name),
];
// Keyed by the entity's uuid: two catalog rows of one name (builtin and
// local) never share an entry. The namespace rides last, for a catalog row's
// read.
export const effectiveQuery = query(
  (kind: RuleKind, entity: EntityKind, id: string, namespace?: string) => listEffective(kind, { kind: entity, id, namespace }),
  EFFECTIVE_PREFIX,
);

type Loose = { GET: (p: string, o?: unknown) => Promise<{ data?: unknown; error?: unknown }>; POST: (p: string, o?: unknown) => Promise<{ data?: unknown; error?: unknown }>; PATCH: (p: string, o?: unknown) => Promise<{ data?: unknown; error?: unknown }>; DELETE: (p: string, o?: unknown) => Promise<{ data?: unknown; error?: unknown }> };
// The routes are chosen by kind at run time; each is a generated route the
// typed client knows, reached through one loosely typed handle here.
const client = api as unknown as Loose;
const rulePath = (kind: RuleKind) => `${BASE[kind]}/{namespace}/{name}`;

// The console reads a rule's bindings through its view: the public list's
// rows, each with what the caller may do, and where the caller may bind.
export async function listBindings(kind: RuleKind, ref: CatalogNameRef): Promise<BindingSet> {
  const { data, error } = await client.GET(`/views${rulePath(kind)}/bindings`, { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
  const d = data as { bindings?: AnyBindingRow[] | null; bind_points?: string[] | null } | undefined;
  return { bindings: (d?.bindings ?? []).map(normalizeBinding), bindPoints: (d?.bind_points ?? []) as PointKind[] };
}

// The points of one kind a bind of the rule is offered at, by uuid (a
// transport by its name): the
// view's answer (the points the rule fits, by its bind's own fit, that the
// caller may bind at). The picker lists these and no others.
export async function listBindOptions(kind: RuleKind, ref: CatalogNameRef, point: PointKind): Promise<string[]> {
  const { data, error } = await client.GET(`/views${rulePath(kind)}/bind-options`, { params: { path: { namespace: ref.namespace, name: ref.name }, query: { point } } });
  if (error) throw error;
  return ((data as { ids?: string[] | null } | undefined)?.ids ?? []);
}

export async function bindRule(kind: RuleKind, ref: CatalogNameRef, body: Record<string, unknown>): Promise<void> {
  const { error } = await client.POST(`${rulePath(kind)}/bindings`, { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
}

export async function patchBinding(kind: RuleKind, ref: CatalogNameRef, binding: string, body: Record<string, unknown>): Promise<void> {
  const { error } = await client.PATCH(`${rulePath(kind)}/bindings/{binding}`, { params: { path: { namespace: ref.namespace, name: ref.name, binding } }, body });
  if (error) throw error;
}

export async function unbindRule(kind: RuleKind, ref: CatalogNameRef, binding: string): Promise<void> {
  const { error } = await client.DELETE(`${rulePath(kind)}/bindings/{binding}`, { params: { path: { namespace: ref.namespace, name: ref.name, binding } } });
  if (error) throw error;
}

// The effective-rule read for an entity: a product or standard by its
// namespace and uuid, a component or system by its uuid.
const EFFECTIVE: Record<RuleKind, { route: (e: EntityKind) => string; field: string }> = {
  "component-event": { route: (e) => (e === "product" ? "/products/{namespace}/{id}/event-rules" : "/components/{name}/event-rules"), field: "event_rules" },
  "component-calc": { route: (e) => (e === "product" ? "/products/{namespace}/{id}/calc-rules" : "/components/{name}/calc-rules"), field: "calc_rules" },
  "system-event": { route: (e) => (e === "standard" ? "/standards/{namespace}/{id}/system-event-rules" : "/systems/{name}/system-event-rules"), field: "system_event_rules" },
  "system-calc": { route: (e) => (e === "standard" ? "/standards/{namespace}/{id}/system-calc-rules" : "/systems/{name}/system-calc-rules"), field: "calc_rules" },
};

// EntityRef addresses an entity by its uuid (a catalog row with its
// namespace too).
export type EntityRef = { kind: EntityKind; id: string; namespace?: string };

export async function listEffective(kind: RuleKind, entity: EntityRef): Promise<EffectiveSet> {
  const e = EFFECTIVE[kind];
  const path = ENTITIES[entity.kind].broad ? { namespace: entity.namespace ?? "local", id: entity.id } : { name: entity.id };
  // Through the view: the public read's rows and what the caller may do here.
  const { data, error } = await client.GET(`/views${e.route(entity.kind)}`, { params: { path } });
  if (error) throw error;
  const d = data as Record<string, unknown> | undefined;
  const rows = (d?.[e.field] ?? []) as EffectiveEventRuleBody[];
  return { rules: rows.map((r) => normalizeEffective(kind, r)), actions: (d?.actions as string[] | null | undefined) ?? [] };
}

// A rule in a kind's catalog, as a bind picker lists it.
export type CatalogRule = { namespace: string; name: string; label?: string; official: boolean; enabled: boolean };

export async function listCatalog(kind: RuleKind): Promise<CatalogRule[]> {
  const { data, error } = await client.GET(BASE[kind]);
  if (error) throw error;
  const d = data as Record<string, CatalogRule[] | null> | undefined;
  const rows = d?.event_rules ?? d?.system_event_rules ?? d?.calc_rules ?? d?.system_calc_rules ?? [];
  return rows.map((r) => ({ namespace: r.namespace, name: r.name, label: r.label, official: r.official, enabled: r.enabled }));
}

export const ruleCatalogQuery = query(listCatalog, "rule-catalog");
