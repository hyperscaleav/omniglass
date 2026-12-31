import { api } from "../api/client";
import { catalogAddress, findCatalogRow, type CatalogNameRef } from "./catalog_key";
import type { CalcInputBody, CalcInputReadBody, CalcOwnerStateBody, ComponentCalcPreviewInputBody, SystemCalcPreviewInputBody, CalcPreviewOutputBody, CalcPreviewOwnerBody, CalcReduceBody, CalcRuleBody, CreateCalcRuleInputBody, UpdateCalcRuleInputBody } from "../api/api.gen";
import { DRAWER_ADDRESS_PREFIX, drawerHref } from "./drawer_address";
import { entityNameError } from "./names";
import { CALC_ALIAS_MAX, CALC_RESERVED_NAMES } from "./calc_names.gen";
import { query } from "@solidjs/router";

// The calc rules data layer (#999, #1018, epic #525; ADR-0147, ADR-0148): thin
// typed wrappers over /calc-rules (component rules) and /system-calc-rules
// (system rules), the same catalog split by tier, plus the pure core the Calc
// rules page reads a rule through. A calc rule derives one output key on each
// owner a binding reaches (each component, or each system from its slot-bound
// members) by an expression over its inputs, each bound by its alias as the
// list of its current values. Every read or write of a rule goes to its own
// tier's route, by the rule's owner kind. Rules read like a catalog:
// any rule:read lists them all, with live counts over the owners the caller
// may read; writing one takes an all-scope grant.
//
// The pure half (the alias rules, the draft a form edits, the bodies it
// sends, the starters) takes plain values, so the form's rules are unit-tested
// without a component.

// The Go server sends an empty list as null; the layer reads every list as a
// list, so the page never guards one.
type Lists<T, K extends keyof T> = Omit<T, K> & { [P in K]-?: NonNullable<T[P]> };
export type CalcInput = CalcInputBody;
export type CalcInputRead = CalcInputReadBody;
// A rule's tier is the catalog it was read from, never a field of the API's
// (#3329): the layer tags each row with it, so the page reads one list.
export type OwnerKind = "component" | "system";
export type CalcRule = Lists<CalcRuleBody, "inputs"> & { owner_kind: OwnerKind };
export type CalcReduce = CalcReduceBody;
export type CalcOwnerState = Lists<CalcOwnerStateBody, "missing" | "skipped" | "stale"> & { owner_kind: OwnerKind };
export type CalcRuleState = { owners: CalcOwnerState[]; total: number; pending_depth: number };
// A preview body on either tier: the candidate and the tier's points (#3329).
export type CalcPreviewInput = ComponentCalcPreviewInputBody & SystemCalcPreviewInputBody;
export type CalcPreviewOwner = Lists<CalcPreviewOwnerBody, "missing" | "skipped" | "stale"> & { owner_kind: OwnerKind };
export type CalcPreview = Omit<CalcPreviewOutputBody, "owners"> & { owners: CalcPreviewOwner[] };
export type CreateCalcRule = CreateCalcRuleInputBody;
export type UpdateCalcRule = UpdateCalcRuleInputBody;

export const calcRulesQuery = query(listCalcRules, "calc_rules");
// Keyed by the rule's tier, namespace and name (ADR-0318), so builtin/x and
// local/x keep apart, and so do a component rule and a system rule of one name.
export const calcStateQuery = query((kind: OwnerKind, namespace: string, name: string, limit: number) => getCalcState({ namespace, name }, limit || undefined, kind), "calc_rules/state");

// calcRuleHref is where a calc rule opens: the Calc rules page, its blade open.
// The ref is the rule's name or its uuid; the page resolves either.
export const calcRuleHref = (ref: string) => drawerHref("calc_rule", ref);

const SYSTEM_PREFIX = DRAWER_ADDRESS_PREFIX.system_calc_rule!;

// calcRowId is a rule's row address on the Calc rules page: a system rule's
// carries the tier's prefix (system:<namespace>/<name>), so a component rule
// of the same name, in the other catalog, never answers it (#3333).
export const calcRowId = (r: CalcRule) => (r.owner_kind === "system" ? SYSTEM_PREFIX : "") + catalogAddress(r);

// findCalcRow reads a row address: system:<address> names the system tier;
// any other names a component rule first, else a system rule (a uuid, which a
// link written by either tier carries, or an untiered name a legacy ?rule= or
// bookmark carries).
export function findCalcRow(rows: readonly CalcRule[] | undefined, id: string): CalcRule | undefined {
  if (!rows || !id) return undefined;
  const sys = rows.filter((r) => r.owner_kind === "system");
  if (id.startsWith(SYSTEM_PREFIX)) return findCatalogRow(sys, id.slice(SYSTEM_PREFIX.length));
  return findCatalogRow(rows.filter((r) => r.owner_kind === "component"), id) ?? findCatalogRow(sys, id);
}

// calcDrawerKind is the drawer a rule opens in: its tier's, so a link to a
// system rule never lands on a component rule of the same name.
export const calcDrawerKind = (r: Pick<CalcRule, "owner_kind">): "calc_rule" | "system_calc_rule" =>
  r.owner_kind === "system" ? "system_calc_rule" : "calc_rule";

// listCalcRules lists both catalogs, component rules then system rules; each
// row is tagged with the tier its catalog computes on.
export async function listCalcRules(): Promise<CalcRule[]> {
  const [comp, sys] = await Promise.all([api.GET("/calc-rules"), api.GET("/system-calc-rules")]);
  if (comp.error) throw comp.error;
  if (sys.error) throw sys.error;
  return [...(comp.data?.calc_rules ?? []).map((r) => normalizeRule(r, "component")), ...(sys.data?.calc_rules ?? []).map((r) => normalizeRule(r, "system"))];
}

function normalizeRule(r: CalcRuleBody, kind: OwnerKind): CalcRule {
  return { ...r, inputs: r.inputs ?? [], owner_kind: kind };
}

function lists<T extends { missing?: string[] | null; skipped?: unknown[] | null; stale?: unknown[] | null }>(o: T) {
  return { ...o, missing: o.missing ?? [], skipped: o.skipped ?? [], stale: o.stale ?? [] };
}

// getCalcState reads a rule's state on the owners the caller may read, at
// most limit of them in the server's order (failing, pending, missing,
// valued), with how many there are in all.
export async function getCalcState(ref: CatalogNameRef, limit?: number, kind: OwnerKind = "component"): Promise<CalcRuleState> {
  const params = { path: { namespace: ref.namespace, name: ref.name }, query: limit ? { limit } : {} };
  const { data, error } = kind === "system" ? await api.GET("/system-calc-rules/{namespace}/{name}/state", { params }) : await api.GET("/calc-rules/{namespace}/{name}/state", { params });
  if (error) throw error;
  return {
    owners: (data?.owners ?? []).map((o) => ({ ...lists(o), owner_kind: kind }) as CalcOwnerState),
    total: data?.total ?? 0,
    pending_depth: data?.pending_depth ?? 0,
  };
}

export async function createCalcRule(body: CreateCalcRule, kind: OwnerKind = "component"): Promise<CalcRule> {
  const { data, error } = kind === "system" ? await api.POST("/system-calc-rules", { body }) : await api.POST("/calc-rules", { body });
  if (error) throw error;
  return normalizeRule(data as CalcRuleBody, kind);
}

// A rule is addressed by its ref and its owner kind, which picks its catalog.
export type CalcRuleRef = CatalogNameRef & { owner_kind?: OwnerKind };

export async function updateCalcRule(ref: CalcRuleRef, body: UpdateCalcRule): Promise<CalcRule> {
  const params = { path: { namespace: ref.namespace, name: ref.name } };
  const { data, error } = ref.owner_kind === "system" ? await api.PATCH("/system-calc-rules/{namespace}/{name}", { params, body }) : await api.PATCH("/calc-rules/{namespace}/{name}", { params, body });
  if (error) throw error;
  return normalizeRule(data as CalcRuleBody, ref.owner_kind ?? "component");
}

// renameCalcRule moves a rule's name: its own custom method, as for event
// rules (#977); nothing inside the platform holds the name.
export async function renameCalcRule(ref: CalcRuleRef, to: string): Promise<CalcRule> {
  const params = { path: { namespace: ref.namespace, name: ref.name } };
  const { data, error } = ref.owner_kind === "system" ? await api.POST("/system-calc-rules/{namespace}/{name}:rename", { params, body: { name: to } }) : await api.POST("/calc-rules/{namespace}/{name}:rename", { params, body: { name: to } });
  if (error) throw error;
  return normalizeRule(data as CalcRuleBody, ref.owner_kind ?? "component");
}

export async function deleteCalcRule(ref: CalcRuleRef): Promise<void> {
  const params = { path: { namespace: ref.namespace, name: ref.name } };
  const { error } = ref.owner_kind === "system" ? await api.DELETE("/system-calc-rules/{namespace}/{name}", { params }) : await api.DELETE("/calc-rules/{namespace}/{name}", { params });
  if (error) throw error;
}

export async function previewCalcRule(body: CalcPreviewInput, kind: OwnerKind = "component"): Promise<CalcPreview> {
  const { data, error } = kind === "system" ? await api.POST("/system-calc-rules:preview", { body }) : await api.POST("/calc-rules:preview", { body });
  if (error) throw error;
  return { ...(data as CalcPreviewOutputBody), owners: (data?.owners ?? []).map((o) => ({ ...lists(o), owner_kind: kind }) as CalcPreviewOwner) };
}

// ---- the value types ------------------------------------------------------

export type ValueType = "number" | "text" | "bool";

// valueTypeOf is the value type a key reads as: a metric is a number, a bool
// property a bool, any other property text.
export function valueTypeOf(lane: "metric" | "property", dataType?: string): ValueType {
  if (lane === "metric") return "number";
  return dataType === "bool" ? "bool" : "text";
}

// liveWords reads a rule's live counts for a title: "3 computed, 1 pending".
export function liveWords(r: Pick<CalcRule, "owners_computed" | "owners_pending" | "owners_unsupported" | "owners_failed">): string {
  const parts = [
    r.owners_computed ? `${r.owners_computed} computed` : "",
    r.owners_pending ? `${r.owners_pending} pending` : "",
    r.owners_unsupported ? `${r.owners_unsupported} without inputs` : "",
    r.owners_failed ? `${r.owners_failed} failing` : "",
  ].filter(Boolean);
  return parts.length ? parts.join(", ") : "nothing computed yet";
}

// ---- aliases -----------------------------------------------------------------

// An input's alias (#1018) is the name the reduce's expression binds it by,
// held to the server's rules, generated from them (calc_names.gen.ts, make
// gen) so the form refuses exactly what a save would: an identifier of at
// most CALC_ALIAS_MAX, not a reserved name, unique in the rule.
const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/;
const RESERVED = new Set(CALC_RESERVED_NAMES);

// aliasError says what is wrong with an alias, given the other inputs'
// aliases; undefined when it is fine.
export function aliasError(alias: string, others: string[]): string | undefined {
  if (!alias) return "An alias is required: the name the expression uses for this input.";
  if (!IDENT.test(alias)) return "An alias is a letter or underscore, then letters, digits or underscores.";
  if (alias.length > CALC_ALIAS_MAX) return `An alias is at most ${CALC_ALIAS_MAX} characters.`;
  if (RESERVED.has(alias)) return `${alias} is reserved: a keyword, a function's name, or one the expression binds itself.`;
  if (others.includes(alias)) return `${alias} names two inputs.`;
  return undefined;
}

// suggestAlias is the alias a key's name suggests: its name in snake_case
// (camel humps split, every run of other characters one underscore), made
// valid: a leading digit prefixed with _, a reserved or taken name suffixed
// _2, _3, and so on, never past CALC_ALIAS_MAX.
export function suggestAlias(key: string, taken: string[]): string {
  let base = key
    .replace(/([a-z0-9])([A-Z])/g, "$1_$2")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "_")
    .replace(/^_+|_+$/g, "");
  if (!base) base = "input";
  if (/^[0-9]/.test(base)) base = "_" + base;
  base = base.slice(0, CALC_ALIAS_MAX);
  if (!aliasError(base, taken)) return base;
  for (let n = 2; ; n++) {
    const suffix = `_${n}`;
    const candidate = base.slice(0, CALC_ALIAS_MAX - suffix.length) + suffix;
    if (!aliasError(candidate, taken)) return candidate;
  }
}

// ---- the form draft -------------------------------------------------------

// A draft input: its alias and key, the one instance of the key it reads when
// it holds one (#2905; absent or empty reads every instance), the window it
// reads over when the rule was written with one (the form has no window field,
// #1143, so it only carries it through an edit), and whether the author has
// edited the alias (until then, choosing a key fills it from the key's name).
export type DraftInput = { alias: string; key: string; instance?: string; window_seconds?: number; aliasEdited: boolean };

// inputKeyLabel names an input's key as the server tells it apart from the
// same key at another instance: the key, then the instance it holds in
// brackets (outlet-state[3]).
export function inputKeyLabel(i: { key: string; instance?: string | null }): string {
  const n = i.instance?.trim();
  return n ? `${i.key}[${n}]` : i.key;
}

// inputOut is an input as a body sends it: its window and its instance only
// when it has them.
function inputOut(i: { alias: string; key: string; instance?: string | null; window_seconds?: number | null }): CalcInput {
  const out: CalcInput = { alias: i.alias, key: i.key };
  if (i.window_seconds) out.window_seconds = i.window_seconds;
  const n = i.instance?.trim();
  if (n) out.instance = n;
  return out;
}

export type CalcDraft = {
  name: string;
  label: string;
  description: string;
  ownerKind: OwnerKind;
  inputs: DraftInput[];
  expr: string;
  outputKey: string;
  enabled: boolean;
};

export function emptyCalcDraft(): CalcDraft {
  return {
    name: "", label: "", description: "", ownerKind: "component",
    inputs: [{ alias: "", key: "", aliasEdited: false }], expr: "", outputKey: "", enabled: true,
  };
}

export function draftFromCalcRule(r: CalcRule): CalcDraft {
  return {
    name: r.name,
    label: r.label ?? "",
    description: r.description ?? "",
    ownerKind: r.owner_kind,
    inputs: (r.inputs ?? []).map((i) => ({ ...inputOut(i), aliasEdited: true })),
    expr: r.reduce.expr ?? "",
    outputKey: r.output_key,
    enabled: r.enabled,
  };
}

// withInputKey is the inputs with one input's key chosen: its alias filled
// from the key's name (suggestAlias, clear of the other inputs' aliases)
// unless the author has edited it.
export function withInputKey(inputs: DraftInput[], i: number, key: string): DraftInput[] {
  return inputs.map((x, j) => {
    if (j !== i) return x;
    if (x.aliasEdited) return { ...x, key };
    const taken = inputs.filter((_, k) => k !== i).map((y) => y.alias);
    return { ...x, key, alias: key ? suggestAlias(key, taken) : "" };
  });
}

export type CalcDraftErrors = Partial<Record<"name" | "inputs" | "reduce" | "outputKey", string>> & { input?: Record<number, string> };

// validateCalcDraft is the form's one judgement, on create and edit alike.
export function validateCalcDraft(d: CalcDraft, editing?: string): CalcDraftErrors {
  const e: CalcDraftErrors = {};
  const name = d.name.trim();
  if (!name) e.name = "A name is required.";
  else if (name !== editing && entityNameError(name)) e.name = entityNameError(name)!;
  const input: Record<number, string> = {};
  const seenKey = new Set<string>();
  d.inputs.forEach((x, i) => {
    const earlier = d.inputs.slice(0, i).map((y) => y.alias);
    const key = inputKeyLabel(x);
    if (!x.key) input[i] = "A key is required: choose what this input reads.";
    else if (seenKey.has(key)) input[i] = `${key} is read twice; read it once and use its alias.`;
    else {
      const a = aliasError(x.alias, earlier);
      if (a) input[i] = a;
    }
    seenKey.add(key);
  });
  if (Object.keys(input).length) e.input = input;
  if (d.inputs.length === 0) e.inputs = "At least one input is required.";
  if (!d.expr.trim()) e.reduce = "An expression is required, e.g. max(" + (d.inputs[0]?.alias || "x") + ").";
  if (!d.outputKey) e.outputKey = "Writes is required: choose a property or metric.";
  return e;
}

export function hasErrors(e: CalcDraftErrors): boolean {
  return Object.keys(e).some((k) => k !== "input") || Object.keys(e.input ?? {}).length > 0;
}

// boundInputs are the inputs an expression check can bind now: each with a
// key and an alias the server would accept, the first of a repeated alias.
export function boundInputs(inputs: DraftInput[]): CalcInput[] {
  const out: CalcInput[] = [];
  for (const x of inputs) {
    if (x.key && !aliasError(x.alias, out.map((y) => y.alias)) && !out.some((y) => inputKeyLabel(y) === inputKeyLabel(x))) out.push(inputOut(x));
  }
  return out;
}

const inputsOut = (d: CalcDraft): CalcInput[] => d.inputs.map(inputOut);

// createCalcBody: the POST a valid draft sends; the owner kind picks the
// catalog it goes to, so it is not in the body.
export function createCalcBody(d: CalcDraft): CreateCalcRule {
  const body: CreateCalcRule = {
    name: d.name.trim(),
    inputs: inputsOut(d),
    reduce: { expr: d.expr },
    output_key: d.outputKey,
    enabled: d.enabled,
  };
  if (d.label.trim()) body.label = d.label.trim();
  if (d.description.trim()) body.description = d.description.trim();
  return body;
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

// The fields an edit saves, as a rule holds them and as a draft would leave
// them, so the two compare field for field.
export const ruleFields = (r: CalcRule) => ({
  name: r.name,
  label: r.label ?? "",
  description: r.description ?? "",
  inputs: r.inputs.map(inputOut),
  reduce: { expr: r.reduce.expr ?? "" },
  output_key: r.output_key,
  enabled: r.enabled,
});
export const draftFields = (d: CalcDraft): ReturnType<typeof ruleFields> => ({
  name: d.name.trim(),
  label: d.label.trim(),
  description: d.description.trim(),
  inputs: inputsOut(d),
  reduce: { expr: d.expr },
  output_key: d.outputKey,
  enabled: d.enabled,
});

// updateCalcBody: the PATCH an edit sends, carrying only what it changed (the
// owner kind is fixed at create, and the name moves by :rename).
export function updateCalcBody(d: CalcDraft, was: CalcRule): UpdateCalcRule {
  const body: UpdateCalcRule = {};
  if (d.label.trim() !== (was.label ?? "")) body.label = d.label.trim();
  if (d.description.trim() !== (was.description ?? "")) body.description = d.description.trim();
  const inputs = inputsOut(d);
  if (!same(inputs, was.inputs.map(inputOut))) body.inputs = inputs;
  if (d.expr !== (was.reduce.expr ?? "")) body.reduce = { expr: d.expr };
  if (d.outputKey !== was.output_key) body.output_key = d.outputKey;
  if (d.enabled !== was.enabled) body.enabled = d.enabled;
  return body;
}

// previewCalcBody: the candidate a preview computes. An edit names the saved
// rule, so its own stored version is not a second writer of its output and the
// preview reaches where its bindings reach, and sends only what it changed
// (#3333). The server reads that as the rule's own, with each binding's
// overrides on top, as after a save (#4467). A new rule previews on every owner
// of its tier.
export function previewCalcBody(d: CalcDraft, was?: CalcRule): CalcPreviewInput {
  if (!was) return { inputs: inputsOut(d), reduce: { expr: d.expr }, output_key: d.outputKey };
  const changed = updateCalcBody(d, was);
  return {
    name: was.name,
    ...(changed.inputs ? { inputs: changed.inputs } : {}),
    ...(changed.reduce ? { reduce: changed.reduce } : {}),
    ...(changed.output_key !== undefined ? { output_key: changed.output_key } : {}),
  };
}

// ---- starters ---------------------------------------------------------------

// A starter inserts a list function with an empty slot, the cursor in it,
// so the author's next keystroke (or a completion) names the input to fold.
// label draws the slot as ▮.
export type CalcStarter = { label: string; text: string; cursor: number; title: string };

function starter(text: string, cursor: number, title: string): CalcStarter {
  return { label: text.slice(0, cursor) + "▮" + text.slice(cursor), text, cursor, title };
}

// calcStarters are the starters for a rule of an owner kind: the list
// functions over one input's values, and on a system a count over its
// members' records.
export function calcStarters(ownerKind: OwnerKind): CalcStarter[] {
  const out = [
    starter("max()", 4, "The largest of an input's values"),
    starter("min()", 4, "The smallest of an input's values"),
    starter("avg()", 4, "The mean of an input's values"),
    starter("sum()", 4, "The total of an input's values"),
    starter("len()", 4, "How many values an input has"),
    starter("any()", 4, "Whether any of an input's bools is true"),
    starter("all()", 4, "Whether every one of an input's bools is true"),
    starter("majority()", 9, "The most common of an input's values; a tie goes to the one that sorts first"),
  ];
  if (ownerKind === "system") {
    out.push(starter("count(members, )", 15, "How many members pass a test of their own values, e.g. .has.t && .value.t > 30"));
  }
  return out;
}

// hiddenWords says how many members or instances the caller may not read:
// counted, never named.
export function hiddenWords(n: number, what: string): string {
  return n === 1 ? `1 ${what} you cannot read` : `${n} ${what}s you cannot read`;
}

// calcOwnerHref is where a rule's owner opens from its State row: a
// component on its Telemetry tab, where the value the rule wrote is listed
// (#3093); a system on its page.
export const calcOwnerHref = (kind: string, id: string): string => (kind === "system" ? `/systems/${id}` : `/components/${id}?tab=telemetry`);
