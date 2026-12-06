import { api } from "../api/client";
import type { PreviewSystemEventOwnerBody, PreviewSystemEventRuleOutputBody, SystemEventRuleBody } from "../api/api.gen";
import type { CatalogNameRef } from "./catalog_key";
import { drawerHref } from "./drawer_address";
import { wireOf, type StandardRuleSpec } from "./standard_rules";

// The system event rule catalog (#3329): the evaluations over a standard's
// slots together, each a catalog rule bound to standards and systems, with
// its own page beside the event and calc rules. A thin typed layer over
// /system-event-rules: the list, a rule's writes in the shape every rule kind
// takes (an {expr} criterion, a duration sustain), and the preview every kind
// shares (a point, else the rule's bindings).

export type SystemEventRule = SystemEventRuleBody;
export type SystemEventPreview = Omit<PreviewSystemEventRuleOutputBody, "owners"> & { owners: PreviewSystemEventOwnerBody[] };

export const SYSTEM_EVENT_RULES_KEY = ["system_event_rules"] as const;

// systemEventRuleHref is where a system event rule opens: its page, its blade
// open. The ref is the rule's name or uuid (or namespace/name).
export const systemEventRuleHref = (ref: string) => drawerHref("system_event_rule", ref);

export async function listSystemEventRules(): Promise<SystemEventRule[]> {
  const { data, error } = await api.GET("/system-event-rules");
  if (error) throw error;
  return data?.system_event_rules ?? [];
}

// createSystemEventRule writes a rule into the catalog with the generic event
// pair, bound nowhere: a binding says where it evaluates.
export async function createSystemEventRule(name: string, spec: StandardRuleSpec): Promise<SystemEventRule> {
  const body = { name, fire_event_type: "rule-fired", clear_event_type: "rule-cleared", ...wireOf(spec, false) };
  const { data, error } = await api.POST("/system-event-rules", { body: body as { name: string } });
  if (error) throw error;
  return data as SystemEventRule;
}

export async function updateSystemEventRule(ref: CatalogNameRef, spec: StandardRuleSpec): Promise<SystemEventRule> {
  const { data, error } = await api.PATCH("/system-event-rules/{namespace}/{name}", {
    params: { path: { namespace: ref.namespace, name: ref.name } },
    body: wireOf(spec, true) as Record<string, never>,
  });
  if (error) throw error;
  return data as SystemEventRule;
}

export async function deleteSystemEventRule(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/system-event-rules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

// A point a system rule's preview evaluates at: a standard (every system built
// to it) or one system, by uuid or name.
export type SystemPreviewPoint = { kind: "standard" | "system"; ref: string };

// previewSystemEventRule evaluates a saved rule at the point given, else where
// its bindings reach (#3329), writing nothing: one row per system.
export async function previewSystemEventRule(rule: string, at: SystemPreviewPoint | null): Promise<SystemEventPreview> {
  const body = { name: rule, ...(at ? { [at.kind]: at.ref } : {}) };
  const { data, error } = await api.POST("/system-event-rules:preview", { body });
  if (error) throw error;
  const d = data as PreviewSystemEventRuleOutputBody;
  return { ...d, owners: d.owners ?? [] };
}

// readsSummary is the keys a rule reads, slot by slot, in one line.
export function readsSummary(r: Pick<SystemEventRule, "reads">): string {
  const by = new Map<string, string[]>();
  for (const x of r.reads ?? []) by.set(x.slot, [...(by.get(x.slot) ?? []), x.key]);
  return [...by.entries()].map(([slot, keys]) => `${slot}: ${keys.join(", ")}`).join("; ");
}
