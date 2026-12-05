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

// A standard's rules (#3200, #3211, #3253): the system event rules bound to
// a standard, each a catalog rule over the slots it reads. A rule reads the
// members filling its slots (slot.<name>["<key>"]) and, evaluated on every
// system built to the standard, writes its events on the system and, with a
// severity, opens the system's alarm, naming the slots and members it
// evaluated. The standard's list is its effective rules (each as its standard
// binding makes it); adding a rule writes it into the catalog and binds it to
// the standard in one write; editing one edits the catalog rule (only the
// fields changed, from the rule as the catalog holds it); switching one on or
// off overrides it on this standard alone; removing one unbinds it here. The preview evaluates them against one system as it
// reads now, writing nothing.

export type StandardRule = EffectiveSystemEventRuleBody & { name: string };
export type StandardRulePreview = { rule: string; error?: string; fills: SystemEventRuleFillBody[] };
export type StandardRuleFill = SystemEventRuleFillBody;
export type StandardRuleSlotReading = SystemEventRuleSlotReadingBody;

export const STANDARD_RULES_PREFIX = ["standard-rules"] as const;
export const standardRulesKey = (ref: CatalogIdRef) => [...STANDARD_RULES_PREFIX, ref.namespace, ref.id] as const;
export const systemRulesKey = (systemId: string) => ["system-rules", systemId] as const;

const withName = (r: EffectiveSystemEventRuleBody): StandardRule => ({ ...r, name: r.rule });

export async function listStandardRules(ref: CatalogIdRef): Promise<StandardRule[]> {
  const { data, error } = await api.GET("/standards/{namespace}/{id}/system-event-rules", { params: { path: { namespace: ref.namespace, id: ref.id } } });
  if (error) throw error;
  return (data?.system_event_rules ?? []).map(withName);
}

// listSystemRules is the rules bound to one system, through its standard or
// its own binding.
export async function listSystemRules(system: string): Promise<StandardRule[]> {
  const { data, error } = await api.GET("/systems/{name}/system-event-rules", { params: { path: { name: system } } });
  if (error) throw error;
  return (data?.system_event_rules ?? []).map(withName);
}

// The fields an author writes.
export type StandardRuleSpec = {
  label?: string;
  description?: string;
  fire_criteria?: string;
  clear_criteria?: string;
  fire_sustain_seconds?: number;
  clear_sustain_seconds?: number;
  severity?: string;
  message?: string;
  enabled?: boolean;
};

// createStandardRule writes a rule into the catalog, with the generic event
// pair, bound to the standard in the same write: a bind the standard refuses
// leaves no rule behind.
export async function createStandardRule(ref: CatalogIdRef, name: string, spec: StandardRuleSpec): Promise<void> {
  const { error } = await api.POST("/system-event-rules", {
    body: { name, standard: ref.id, fire_event_type: "rule-fired", clear_event_type: "rule-cleared", ...spec } as { name: string },
  });
  if (error) throw error;
}

export type CatalogRule = SystemEventRuleBody;
export const catalogRuleKey = (namespace: string, name: string) => ["system-event-rule", namespace, name] as const;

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
    label: from.label ?? "", description: from.description ?? "", fire_criteria: from.fire_criteria, clear_criteria: from.clear_criteria ?? "",
    fire_sustain_seconds: from.fire_sustain_seconds, clear_sustain_seconds: from.clear_sustain_seconds, severity: from.severity ?? "",
    message: from.message ?? "", enabled: from.enabled,
  };
  for (const [k, v] of Object.entries(spec)) if (v !== undefined && v !== was[k]) out[k] = v;
  return out as StandardRuleSpec;
}

// updateStandardRule edits the catalog rule: every standard and system it is
// bound to reads the change.
export async function updateStandardRule(rule: Pick<StandardRule, "name" | "rule_namespace">, spec: StandardRuleSpec): Promise<void> {
  const { error } = await api.PATCH("/system-event-rules/{namespace}/{name}", {
    params: { path: { namespace: rule.rule_namespace, name: rule.name } },
    body: spec as Record<string, never>,
  });
  if (error) throw error;
}

// setEnabledHere switches a rule on or off on this standard alone, through
// the standard binding's enabled override: off overrides it, on lifts the
// override (the rule's own switch then decides).
export async function setEnabledHere(ref: CatalogIdRef, rule: Pick<StandardRule, "name" | "rule_namespace">, enabled: boolean): Promise<void> {
  const { error } = await api.PATCH("/system-event-rules/{namespace}/{name}/bindings/{binding}", {
    params: { path: { namespace: rule.rule_namespace, name: rule.name, binding: `standard:${ref.id}` } },
    body: { enabled: enabled ? null : false },
  });
  if (error) throw error;
}

// unbindStandardRule removes a rule from the standard; the catalog rule stays.
export async function unbindStandardRule(ref: CatalogIdRef, rule: Pick<StandardRule, "name" | "rule_namespace">): Promise<void> {
  const { error } = await api.DELETE("/system-event-rules/{namespace}/{name}/bindings/{binding}", {
    params: { path: { namespace: rule.rule_namespace, name: rule.name, binding: `standard:${ref.id}` } },
  });
  if (error) throw error;
}

// previewStandardRules previews each rule against a system, writing nothing.
export async function previewStandardRules(rules: Pick<StandardRule, "name" | "rule_namespace">[], system: string): Promise<StandardRulePreview[]> {
  return Promise.all(
    rules.map(async (r) => {
      const { data, error } = await api.POST("/system-event-rules/{namespace}/{name}:preview", {
        params: { path: { namespace: r.rule_namespace, name: r.name } },
        body: { system },
      });
      if (error) throw error;
      const d = data as PreviewSystemEventRuleOutputBody;
      return { rule: r.name, error: d.error, fills: d.fills ?? [] };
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
  const parts: string[] = [];
  for (const [k, v] of Object.entries(s.values ?? {})) parts.push(`${k} = ${v}`);
  for (const [k, by] of Object.entries(s.instances ?? {})) {
    for (const [inst, v] of Object.entries(by)) parts.push(`${k}[${inst}] = ${v}`);
  }
  if (s.expected_input) parts.push(`expected_input = ${s.expected_input}`);
  if (s.route_instance) parts.push(`route_instance = ${s.route_instance}`);
  return parts.join(", ");
}
