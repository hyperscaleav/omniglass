import { api } from "../api/client";
import type { PreviewSystemEventOwnerBody, PreviewSystemEventRuleOutputBody, SystemEventRuleBody, SystemEventRuleStateOutputBody, SystemRuleFiringBody, SystemRuleOpenAlarmBody, SystemRuleStreakBody } from "../api/api.gen";
import { catalogAddress, type CatalogNameRef } from "./catalog_key";
import { DRAWER_ADDRESS_PREFIX, drawerHref } from "./drawer_address";
import { wireOf, type StandardRuleSpec } from "./standard_rules";
import { query } from "@solidjs/router";

// The system event rule catalog (#3329): the evaluations over a standard's
// slots together, each a catalog rule bound to standards and systems, listed
// on the Event rules page beside the component tier. A thin typed layer over
// /system-event-rules: the list, a rule's writes in the shape every rule kind
// takes (an {expr} criterion, a duration sustain), and the preview every kind
// shares (a point, else the rule's bindings).

export type SystemEventRule = SystemEventRuleBody;
export type SystemEventPreview = Omit<PreviewSystemEventRuleOutputBody, "owners"> & { owners: PreviewSystemEventOwnerBody[] };

export const SYSTEM_EVENT_RULES_KEY = "system_event_rules";
export const systemEventRulesQuery = query(listSystemEventRules, SYSTEM_EVENT_RULES_KEY);

// systemEventRuleHref is where a system event rule opens: the Event rules
// page, which lists both tiers (#3329), its blade open. The ref is the rule's
// name or uuid (or namespace/name); the address carries the tier's prefix
// (system:), so a component rule of the same name never answers it.
export const systemEventRuleHref = (ref: string) => drawerHref("system_event_rule", ref);

const PREFIX = DRAWER_ADDRESS_PREFIX.system_event_rule!;

// systemEventRuleRowId is a system rule's row address on the Event rules page.
export const systemEventRuleRowId = (r: CatalogNameRef) => PREFIX + catalogAddress(r);

// systemAddressOf strips the tier's prefix from a row address.
export const systemAddressOf = (id: string) => (id.startsWith(PREFIX) ? id.slice(PREFIX.length) : id);

// isSystemAddress is whether a row address names the system tier.
export const isSystemAddress = (id: string) => id.startsWith(PREFIX);

export async function listSystemEventRules(): Promise<SystemEventRule[]> {
  const { data, error } = await api.GET("/system-event-rules");
  if (error) throw error;
  return data?.system_event_rules ?? [];
}

// createSystemEventRule writes a rule into the catalog, with the generic event
// pair unless the spec names its own, bound nowhere: a binding says where it
// evaluates.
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

// renameSystemEventRule moves a rule's name: its own custom method, as every
// rule kind's (#977); its firings, alarms and events hold its uuid.
export async function renameSystemEventRule(ref: CatalogNameRef, to: string): Promise<SystemEventRule> {
  const { data, error } = await api.POST("/system-event-rules/{namespace}/{name}:rename", {
    params: { path: { namespace: ref.namespace, name: ref.name } },
    body: { name: to },
  });
  if (error) throw error;
  return data as SystemEventRule;
}

// A rule's live state on the systems it reaches, as a component rule's
// (#3333): each entry a system and the fill it evaluated, a member the caller
// may not read counted (members_hidden), not named.
export type SystemRuleFiring = Omit<SystemRuleFiringBody, "members"> & { members: NonNullable<SystemRuleFiringBody["members"]> };
export type SystemRuleOpenAlarm = Omit<SystemRuleOpenAlarmBody, "members"> & { members: NonNullable<SystemRuleOpenAlarmBody["members"]> };
export type SystemRuleStreak = Omit<SystemRuleStreakBody, "members"> & { members: NonNullable<SystemRuleStreakBody["members"]> };
export type SystemRuleState = { firings: SystemRuleFiring[]; open: SystemRuleOpenAlarm[]; pending: SystemRuleStreak[]; criteria_error?: SystemEventRuleStateOutputBody["criteria_error"] };

// The row's counts ride in the key (firing, open alarms, pending streaks,
// version), so a read follows the list's own changes.
export const systemRuleStateQuery = query(
  (namespace: string, name: string, _firing: number, _open: number, _pending: number, _version: number) => getSystemRuleState({ namespace, name }),
  `${SYSTEM_EVENT_RULES_KEY}/state`,
);

export async function getSystemRuleState(ref: CatalogNameRef): Promise<SystemRuleState> {
  const { data, error } = await api.GET("/system-event-rules/{namespace}/{name}/state", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
  const m = <T extends { members?: unknown[] | null }>(xs: T[] | null | undefined) => (xs ?? []).map((x) => ({ ...x, members: x.members ?? [] }));
  return { firings: m(data?.firings) as SystemRuleFiring[], open: m(data?.open) as SystemRuleOpenAlarm[], pending: m(data?.pending) as SystemRuleStreak[], criteria_error: data?.criteria_error };
}

export async function deleteSystemEventRule(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/system-event-rules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

// A point a system rule's preview evaluates at: a standard (every system built
// to it) or one system, by uuid or name.
export type SystemPreviewPoint = { kind: "standard" | "system"; ref: string };

// systemPreviewBody is a preview's request: the saved rule, the point, and
// the draft's criteria. `rule` is the rule as the server has it now, and `base` the criteria
// the form is compared with when it saves. A side the person changed is sent.
// A side they left alone is not, so it is read on each system as its bindings
// make it there, overrides included (#3333), except when a save would write it
// over what the server has now: a save sends both criteria together. An empty
// clear over a saved one rides as clear_negates (the negation of fire). For a
// system that overrides a sent side the answer can differ from a save: a sent
// side stands in place of the override, which a save leaves in force.
export function systemPreviewBody(rule: SystemEventRule | undefined, at: SystemPreviewPoint | null, draft?: { fire: string; clear: string }, base?: { fire: string; clear: string }) {
  const point = at ? { [at.kind]: at.ref } : {};
  if (!draft) return { ...(rule ? { name: rule.name } : {}), ...point };
  const fireNow = rule?.fire_criteria.expr ?? "";
  const clearNow = rule?.clear_criteria?.expr ?? "";
  const was = base ?? { fire: fireNow, clear: clearNow };
  const fireTyped = draft.fire.trim() !== was.fire.trim();
  const clearTyped = draft.clear.trim() !== was.clear.trim();
  const saves = !rule || fireTyped || clearTyped;
  const fire = saves && (!rule || fireTyped || draft.fire.trim() !== fireNow.trim());
  const clearSent = saves && (!rule || clearTyped || draft.clear.trim() !== clearNow.trim());
  const clear = clearSent && draft.clear.trim() !== "";
  const negates = clearSent && draft.clear.trim() === "" && !!(was.clear || clearNow);
  return {
    ...(rule ? { name: rule.name } : {}),
    ...point,
    ...(fire ? { fire_criteria: { expr: draft.fire } } : {}),
    ...(clear ? { clear_criteria: { expr: draft.clear } } : {}),
    ...(negates && rule ? { clear_negates: true } : {}),
  };
}

// previewSystemEventRule evaluates a saved rule at the point given, else where
// its bindings reach (#3329), writing nothing: one row per system. A draft's
// criteria stand in for the rule's own; with no rule they are a new one's.
export async function previewSystemEventRule(rule: SystemEventRule | undefined, at: SystemPreviewPoint | null, draft?: { fire: string; clear: string }, base?: { fire: string; clear: string }): Promise<SystemEventPreview> {
  const body = systemPreviewBody(rule, at, draft, base);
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
