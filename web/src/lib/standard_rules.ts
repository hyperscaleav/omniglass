import { api } from "../api/client";
import type {
  EffectiveSystemEventRuleBody,
  SystemEventRuleBody,
  PreviewSystemEventRuleOutputBody,
  SystemEventRuleFillBody,
  SystemEventRuleSlotReadingBody,
} from "../api/api.gen";
import type { CatalogIdRef } from "./catalog_key";
import { entityLabel } from "./entities";
import { query } from "@solidjs/router";
import { keyPrefix } from "./read";

// A standard's rules (#3200, #3211, #3253): the system event rules bound to
// a standard, each a catalog rule over the slots it reads. A rule reads the
// members filling its slots (slot.<name>["<key>"]) and, evaluated on every
// system built to the standard, writes its events on the system and, with a
// severity, opens the system's alarm, naming the slots and members it
// evaluated. The standard's list is its effective rules (each as its standard
// binding makes it); adding a rule writes it into the catalog and binds it to
// the standard in one write; editing one edits the catalog rule (only the
// fields changed, from the rule as the catalog holds it). Overrides, binds and
// unbinds on the standard are the effective rules' own (lib/rule_bindings,
// #3257). The preview evaluates them against one system as it reads now,
// writing nothing.

export type StandardRule = EffectiveSystemEventRuleBody & { name: string };
export type StandardRulePreview = { rule: string; namespace: string; error?: string; fills: SystemEventRuleFillBody[] };
export type StandardRuleFill = SystemEventRuleFillBody;
export type StandardRuleSlotReading = SystemEventRuleSlotReadingBody;

export const STANDARD_RULES_PREFIX = "standard-rules";
export const systemRulesQuery = query(listSystemRules, "system-rules");
// The preview of a standard's rules against one system. rules is the rows'
// "namespace/name" pairs joined with commas, so the read follows the row set.
export const previewStandardRulesQuery = query(
  (namespace: string, id: string, system: string, rules: string) =>
    previewStandardRules(
      rules
        .split(",")
        .filter(Boolean)
        .map((s) => ({ rule_namespace: s.slice(0, s.indexOf("/")), name: s.slice(s.indexOf("/") + 1) })),
      system,
    ),
  `${STANDARD_RULES_PREFIX}/preview`,
);
// standardRulesKeys is every read of one standard's rules, for revalidate.
export const standardRulesKeys = (ref: CatalogIdRef): string[] => [keyPrefix(previewStandardRulesQuery, ref.namespace, ref.id)];

const withName = (r: EffectiveSystemEventRuleBody): StandardRule => ({ ...r, name: r.rule });

// listSystemRules is the rules bound to one system, through its standard or
// its own binding.
export async function listSystemRules(system: string): Promise<StandardRule[]> {
  const { data, error } = await api.GET("/systems/{name}/system-event-rules", { params: { path: { name: system } } });
  if (error) throw error;
  return (data?.system_event_rules ?? []).map(withName);
}

// The fields an author writes, as text: criteria as their expression ("" for
// a clear that negates fire), sustains as Go durations.
export type StandardRuleSpec = {
  label?: string;
  description?: string;
  fire_criteria?: string;
  clear_criteria?: string;
  fire_sustain?: string;
  clear_sustain?: string;
  severity?: string;
  message?: string;
  enabled?: boolean;
  // The events it writes and the rules it explains (#3333): the rule form
  // on the Event rules page sets them; a standard's panel leaves them as
  // they are.
  fire_event_type?: string;
  clear_event_type?: string;
  explains?: string[];
};

// wireOf turns a spec into the rule's body, the shape every rule kind takes
// (#3329): a criterion an {expr} object, a sustain a duration. An emptied
// clear criteria on an edit drops it (clear_negates); on a create it is left
// out.
export function wireOf(spec: StandardRuleSpec, update: boolean): Record<string, unknown> {
  const { fire_criteria, clear_criteria, ...rest } = spec;
  const out: Record<string, unknown> = { ...rest };
  if (fire_criteria !== undefined) out.fire_criteria = { expr: fire_criteria };
  if (clear_criteria) out.clear_criteria = { expr: clear_criteria };
  else if (clear_criteria === "" && update) out.clear_negates = true;
  return out;
}

// createStandardRule writes a rule into the catalog, with the generic event
// pair, bound to the standard in the same write when one is given: a bind the
// standard refuses leaves no rule behind.
export async function createStandardRule(ref: CatalogIdRef | null, name: string, spec: StandardRuleSpec): Promise<void> {
  const body = { name, ...(ref ? { standard: ref.id } : {}), fire_event_type: "rule-fired", clear_event_type: "rule-cleared", ...wireOf(spec, false) };
  const { error } = await api.POST("/system-event-rules", { body: body as { name: string } });
  if (error) throw error;
}

export type CatalogRule = SystemEventRuleBody;
export const catalogRuleQuery = query((namespace: string, name: string) => getCatalogRule({ rule_namespace: namespace, name }), "system-event-rule");

// getCatalogRule reads a rule as the catalog holds it, before any binding's
// override: what an edit of the rule starts from.
export async function getCatalogRule(rule: Pick<StandardRule, "name" | "rule_namespace">): Promise<CatalogRule> {
  const { data, error } = await api.GET("/system-event-rules/{namespace}/{name}", { params: { path: { namespace: rule.rule_namespace, name: rule.name } } });
  if (error) throw error;
  return data as CatalogRule;
}

// changedFields is the part of spec that differs from the catalog rule as it
// stands: an edit sends only what the author changed.
export function changedFields(spec: StandardRuleSpec, from: CatalogRule): StandardRuleSpec {
  const out: Record<string, unknown> = {};
  const was: Record<string, unknown> = {
    label: from.label ?? "", description: from.description ?? "", fire_criteria: from.fire_criteria.expr, clear_criteria: from.clear_criteria?.expr ?? "",
    fire_sustain: from.fire_sustain, clear_sustain: from.clear_sustain, severity: from.severity ?? "",
    message: from.message ?? "", enabled: from.enabled,
    fire_event_type: from.fire_event_type, clear_event_type: from.clear_event_type ?? "", explains: from.explains ?? [],
  };
  const same = (a: unknown, b: unknown) => (Array.isArray(a) ? JSON.stringify(a) === JSON.stringify(b) : a === b);
  for (const [k, v] of Object.entries(spec)) if (v !== undefined && !same(v, was[k])) out[k] = v;
  return out as StandardRuleSpec;
}

// updateStandardRule edits the catalog rule: every standard and system it is
// bound to reads the change.
export async function updateStandardRule(rule: Pick<StandardRule, "name" | "rule_namespace">, spec: StandardRuleSpec): Promise<void> {
  const { error } = await api.PATCH("/system-event-rules/{namespace}/{name}", {
    params: { path: { namespace: rule.rule_namespace, name: rule.name } },
    body: wireOf(spec, true) as Record<string, never>,
  });
  if (error) throw error;
}

// previewStandardRules previews each rule against a system, writing nothing.
export async function previewStandardRules(rules: Pick<StandardRule, "name" | "rule_namespace">[], system: string): Promise<StandardRulePreview[]> {
  return Promise.all(
    rules.map(async (r) => {
      // The preview every rule kind takes (#3329): the saved rule, at a point.
      const { data, error } = await api.POST("/system-event-rules:preview", { body: { name: r.name, system } });
      if (error) throw error;
      const owner = (data as PreviewSystemEventRuleOutputBody).owners?.[0];
      return { rule: r.name, namespace: r.rule_namespace, error: owner?.error, fills: owner?.fills ?? [] };
    }),
  );
}

// ruleLabel is a rule as an operator reads it: its label, else its name.
export const ruleLabel = (r: Pick<StandardRule, "name" | "label">): string => entityLabel(r);

// readsWords lists the keys a rule reads, slot by slot: "display: power,
// input; source: signal".
export function readsWords(reads: { slot: string; key: string }[] | null | undefined): string {
  const by = new Map<string, string[]>();
  for (const r of reads ?? []) by.set(r.slot, [...(by.get(r.slot) ?? []), r.key]);
  return [...by.entries()].map(([slot, keys]) => `${slot}: ${keys.join(", ")}`).join("; ");
}

// fillOutcome is what a preview fill says the rule would do: fire, clear or
// hold, or "not applicable: <why>" when the rule does not apply.
export function fillOutcome(b: Pick<StandardRuleFill, "applies" | "missing" | "would" | "error">): string {
  if (b.error) return `error: ${b.error}`;
  if (!b.applies) return b.missing ? `not applicable: ${b.missing}` : "not applicable";
  return `would ${b.would}`;
}

// readingWords is one slot's reading in a preview fill: the member (or that
// the slot has none the reader may see), and each value read, an instanced
// key one value per instance.
export function readingWords(s: StandardRuleSlotReading): string {
  return readingParts(s).join(", ");
}

// readingParts is each reading a member reports on its slot, one per entry.
export function readingParts(s: StandardRuleSlotReading): string[] {
  const parts: string[] = [];
  for (const [k, v] of Object.entries(s.values ?? {})) parts.push(`${k} = ${v}`);
  for (const [k, by] of Object.entries(s.instances ?? {})) {
    for (const [inst, v] of Object.entries(by)) parts.push(`${k}[${inst}] = ${v}`);
  }
  if (s.expected_input) parts.push(`expected_input = ${s.expected_input}`);
  if (s.route_instance) parts.push(`route_instance = ${s.route_instance}`);
  return parts;
}
