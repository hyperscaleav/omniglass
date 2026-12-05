import { api } from "../api/client";
import type {
  PreviewStandardRulesOutputBody,
  StandardRuleBindingBody,
  StandardRuleBody,
  StandardRulePreviewBody,
  StandardRuleSlotReadingBody,
} from "../api/api.gen";
import type { CatalogIdRef } from "./catalog_key";
import { entityLabel } from "./entities";

// Standard rules (#3200, #3211): a standard's evaluations over its slots
// together. A rule reads the members filling its slots (slot.<name>["<key>"])
// and, evaluated on every conforming system, raises its alarm on the system,
// naming the slots and members it evaluated. Read at standard:read, authored at
// standard:update; the preview evaluates them against one conforming system as it
// reads now, writing nothing.

export type StandardRule = StandardRuleBody;
export type StandardRulePreview = StandardRulePreviewBody;
export type StandardRuleBinding = StandardRuleBindingBody;
export type StandardRuleSlotReading = StandardRuleSlotReadingBody;

export const STANDARD_RULES_PREFIX = ["standard-rules"] as const;
export const standardRulesKey = (ref: CatalogIdRef) => [...STANDARD_RULES_PREFIX, ref.namespace, ref.id] as const;

const path = (ref: CatalogIdRef) => ({ namespace: ref.namespace, id: ref.id });

export async function listStandardRules(ref: CatalogIdRef): Promise<StandardRule[]> {
  const { data, error } = await api.GET("/standards/{namespace}/{id}/rules", { params: { path: path(ref) } });
  if (error) throw error;
  return (data?.rules ?? []) as StandardRule[];
}

// The fields an author writes. The route's body takes every one of them (the
// handler's spec), wider than the generated input type, which carries the name
// alone; the body is sent as written.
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

export async function createStandardRule(ref: CatalogIdRef, name: string, spec: StandardRuleSpec): Promise<StandardRule> {
  const { data, error } = await api.POST("/standards/{namespace}/{id}/rules", { params: { path: path(ref) }, body: { name, ...spec } as { name: string } });
  if (error) throw error;
  return data as StandardRule;
}

export async function updateStandardRule(ref: CatalogIdRef, rule: string, spec: StandardRuleSpec): Promise<StandardRule> {
  const { data, error } = await api.PATCH("/standards/{namespace}/{id}/rules/{rule}", { params: { path: { ...path(ref), rule } }, body: spec as Record<string, never> });
  if (error) throw error;
  return data as StandardRule;
}

export async function deleteStandardRule(ref: CatalogIdRef, rule: string): Promise<void> {
  const { error } = await api.DELETE("/standards/{namespace}/{id}/rules/{rule}", { params: { path: { ...path(ref), rule } } });
  if (error) throw error;
}

export async function previewStandardRules(ref: CatalogIdRef, system: string, rule?: string): Promise<PreviewStandardRulesOutputBody> {
  const { data, error } = await api.POST("/standards/{namespace}/{id}/rules:preview", { params: { path: path(ref) }, body: { system, ...(rule ? { rule } : {}) } });
  if (error) throw error;
  return data as PreviewStandardRulesOutputBody;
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

// bindingOutcome is what a preview binding says the rule would do: fire,
// clear or hold, or "not applicable: <why>" when the rule does not apply.
export function bindingOutcome(b: Pick<StandardRuleBinding, "applies" | "missing" | "would" | "error">): string {
  if (b.error) return `error: ${b.error}`;
  if (!b.applies) return b.missing ? `not applicable: ${b.missing}` : "not applicable";
  return `would ${b.would}`;
}

// readingWords is one slot's reading in a preview binding: the member (or
// that the slot has none the reader may see), and each value read, an
// instanced key one value per instance.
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
