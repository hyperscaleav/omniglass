import { query } from "@solidjs/router";
import { api } from "../api/client";
import type {
  AlarmCorrelationOutputBody,
  CorrelationOutcomeBody,
  CorrelationRuleBody,
  CreateCorrelationRuleInputBody,
  PreviewCorrelationRuleInputBody,
  PreviewCorrelationRuleOutputBody,
  UpdateCorrelationRuleInputBody,
} from "../api/api.gen";
import type { CatalogNameRef } from "./catalog_key";
import { PROTOCOL_LABELS } from "./connections.gen";
import { entityLabel } from "./entities";
import { readDuration, sustainWords, type EventRule } from "./event_rules";
import { entityNameError } from "./names";

// The correlation rules data layer (#3759, the console half of #4174 and #4197):
// thin typed wrappers over /correlation-rules, its :preview, and an alarm's
// :correlation read, plus the words and the draft the page and its form use. A
// correlation rule says one event caused another, on two components a
// connection joins, or (type related_to, #4198) only shows two events on each
// other.

export type CorrelationRule = CorrelationRuleBody;
export type CorrelationPreview = PreviewCorrelationRuleOutputBody;
export type CorrelationOutcome = CorrelationOutcomeBody;
export type CorrelationChange = Omit<UpdateCorrelationRuleInputBody, "include_open_alarms" | "preview">;
export type AlarmCorrelation = AlarmCorrelationOutputBody;

export const correlationRulesQuery = query(listCorrelationRules, "correlation_rules");

export async function listCorrelationRules(): Promise<CorrelationRule[]> {
  const { data, error } = await api.GET("/correlation-rules");
  if (error) throw error;
  return (data?.correlation_rules ?? []) as CorrelationRule[];
}

export async function createCorrelationRule(body: CreateCorrelationRuleInputBody): Promise<CorrelationRule> {
  const { data, error } = await api.POST("/correlation-rules", { body });
  if (error) throw error;
  return data as CorrelationRule;
}

export async function updateCorrelationRule(ref: CatalogNameRef, body: UpdateCorrelationRuleInputBody): Promise<CorrelationRule> {
  const { data, error } = await api.PATCH("/correlation-rules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
  return data as CorrelationRule;
}

export async function deleteCorrelationRule(ref: CatalogNameRef, include: { include_open_alarms?: boolean; preview?: string } = {}): Promise<void> {
  const { error } = await api.DELETE("/correlation-rules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name }, query: include } });
  if (error) throw error;
}

export async function previewCorrelationRule(body: PreviewCorrelationRuleInputBody): Promise<CorrelationPreview> {
  const { data, error } = await api.POST("/correlation-rules:preview", { body });
  if (error) throw error;
  return data as CorrelationPreview;
}

export async function alarmCorrelation(component: string, id: string): Promise<AlarmCorrelation> {
  const { data, error } = await api.GET("/components/{name}/alarms/{id}:correlation", { params: { path: { name: component, id } } });
  if (error) throw error;
  return data as AlarmCorrelation;
}

export const alarmCorrelationQuery = query((component: string, id: string) => alarmCorrelation(component, id), "alarm_correlation");

// ---- the words -----------------------------------------------------------

// An event is named by the event rule that raises its alarm. A rule matches on
// the value that event rule reads, so two event rules on one value are one
// event here, and a value no event rule reads is shown as itself.
export type EventChoice = { key: string; name: string };

export function eventChoices(rules: readonly EventRule[]): EventChoice[] {
  const by = new Map<string, EventRule[]>();
  for (const r of rules) {
    if (!r.severity) continue; // no severity, no alarm to link
    by.set(r.sample_key, [...(by.get(r.sample_key) ?? []), r]);
  }
  return [...by]
    .map(([key, rs]) => ({
      key,
      name: [...new Set([...rs].sort((a, b) => Number(b.official) - Number(a.official) || entityLabel(a).localeCompare(entityLabel(b))).map(entityLabel))].join(", "),
    }))
    .sort((a, b) => a.name.localeCompare(b.name));
}

export const eventName = (choices: readonly EventChoice[], key: string): string => choices.find((c) => c.key === key)?.name ?? key;

// What a rule says of its two events.
export type CorrelationType = "caused_by" | "related_to";
export const TYPES: { type: CorrelationType; label: string; means: string }[] = [
  { type: "caused_by", label: "Caused by", means: "the alarm is grouped under its cause" },
  { type: "related_to", label: "Related to", means: "each is shown on the other" },
];
export const typeOf = (t: string) => TYPES.find((x) => x.type === t) ?? TYPES[0]!;

// eventWords is one side of a rule as a person knows it: the event rule's name
// over the value it reads, or an event type's name.
export function eventWords(choices: readonly EventChoice[], ref: { sample_key?: string; event_type?: string }): { name: string; under: string } {
  if (ref.event_type) return { name: ref.event_type, under: "event type" };
  const key = ref.sample_key ?? "";
  const name = eventName(choices, key);
  return { name, under: name === key ? "" : key };
}

export type Side = "upstream" | "downstream" | "same_system";
export const SIDES: { side: Side; label: string; means: string }[] = [
  { side: "upstream", label: "Upstream", means: "something it depends on" },
  { side: "downstream", label: "Downstream", means: "something that depends on it" },
  { side: "same_system", label: "Same system", means: "on one component, or two in one system" },
];
export const sideOf = (s: string) => SIDES.find((x) => x.side === s) ?? SIDES[0]!;

// The connection catalog's protocols, and the host link, which is no
// connection's protocol until #3635.
export const PROTOCOLS: { name: string; label: string }[] = [
  ...Object.entries(PROTOCOL_LABELS).map(([name, label]) => ({ name, label })),
  ...("host" in PROTOCOL_LABELS ? [] : [{ name: "host", label: "Host" }]),
];
export function protocolWord(p: string): string {
  const known = PROTOCOLS.find((x) => x.name === p);
  return known ? known.label : p;
}

export const EFFECT_WORDS: Record<string, string> = { outage: "Outage", degraded: "Degraded" };
export const EFFECTS = [
  { value: "", label: "Any" },
  { value: "outage", label: "Outage" },
  { value: "degraded", label: "Degraded" },
] as const;

export const withinWords = (limit: string): string => sustainWords(limit) || limit;

// ---- the draft -----------------------------------------------------------

export type CorrelationDraft = {
  name: string;
  label: string;
  description: string;
  type: CorrelationType;
  // Each side is named by the value its event rule reads, or, for a Related to
  // rule, by an event type: one of the two.
  eventKey: string;
  eventType: string;
  relatedKey: string;
  relatedType: string;
  effect: string;
  side: Side;
  protocols: string[];
  // Whether the cause must have a cause of its own. A caused_by rule's
  // downstream needs it; otherwise it is kept as the rule was written.
  caused?: boolean;
  samePort: boolean;
  timeLimit: string;
  when: string;
  // The shipped rule this is copied from, "" for none. Fixed at create.
  copyOf: string;
};

export function emptyCorrelationDraft(): CorrelationDraft {
  return { name: "", label: "", description: "", type: "caused_by", eventKey: "", eventType: "", relatedKey: "", relatedType: "", effect: "outage", side: "upstream", protocols: [], samePort: false, timeLimit: "10m", when: "", copyOf: "" };
}

export function correlationDraftFrom(r: CorrelationRule): CorrelationDraft {
  return {
    name: r.name,
    label: r.label ?? "",
    description: r.description ?? "",
    type: typeOf(r.type).type,
    eventKey: r.event.sample_key ?? "",
    eventType: r.event.event_type ?? "",
    relatedKey: r.related_event.sample_key ?? "",
    relatedType: r.related_event.event_type ?? "",
    effect: r.related_event.alarm_effect ?? "",
    side: sideOf(r.relationship.side).side,
    protocols: [...(r.relationship.protocols ?? [])],
    samePort: r.relationship.same_port ?? false,
    ...(r.related_event.caused ? { caused: true } : {}),
    timeLimit: withinWords(r.time_limit),
    when: r.when ?? "",
    copyOf: r.copy_of ?? "",
  };
}

// A copy starts as the shipped rule says, under a name of its own.
export function copyDraft(r: CorrelationRule, taken: readonly string[]): CorrelationDraft {
  let name = `${r.name}-copy`;
  for (let n = 2; taken.includes(name); n++) name = `${r.name}-copy-${n}`;
  return { ...correlationDraftFrom(r), name, label: `${entityLabel(r)} (copy)`, copyOf: r.name };
}

export type CorrelationDraftErrors = Partial<Record<"name" | "eventKey" | "relatedKey" | "protocols" | "timeLimit", string>>;

export function correlationDraftErrors(d: CorrelationDraft, editing = false): CorrelationDraftErrors {
  const out: CorrelationDraftErrors = {};
  if (!editing) {
    const name = d.name.trim();
    const bad = name ? entityNameError(name) : "Name it: the API and CLI address a rule by its name.";
    if (bad) out.name = bad;
  }
  if (!d.eventKey && !d.eventType) out.eventKey = "Pick the event.";
  if (!d.relatedKey && !d.relatedType) out.relatedKey = d.type === "related_to" ? "Pick the other event." : "Pick what causes it.";
  if (d.side !== "same_system" && d.protocols.length === 0) out.protocols = "Pick at least one.";
  if (!d.timeLimit.trim() || readDuration(d.timeLimit)) out.timeLimit = "A duration like 10m or 1h.";
  return out;
}

// The parts the server replaces whole. A downstream cause explains an alarm
// about a port by what is plugged into it, which is only a cause when something
// else caused its alarm, so it says both (the server refuses it without them).
// Same system joins nothing, so it names no protocol.
function parts(d: CorrelationDraft) {
  const cause = d.type === "caused_by" && d.side === "downstream";
  const caused = cause ? true : d.caused;
  const side = (key: string, type: string) => (type ? { event_type: type } : { sample_key: key });
  return {
    event: side(d.eventKey, d.eventType),
    related_event: { ...side(d.relatedKey, d.relatedType), ...(d.effect && !d.relatedType ? { alarm_effect: d.effect } : {}), ...(caused ? { caused: true } : {}) },
    relationship: d.side === "same_system" ? { side: d.side } : { side: d.side, protocols: d.protocols, ...(cause || d.samePort ? { same_port: true } : {}) },
  };
}

export function createCorrelationBody(d: CorrelationDraft): CreateCorrelationRuleInputBody {
  return {
    name: d.name.trim(),
    ...(d.label.trim() ? { label: d.label.trim() } : {}),
    ...(d.description.trim() ? { description: d.description.trim() } : {}),
    ...parts(d),
    time_limit: d.timeLimit.trim(),
    type: d.type,
    ...(d.when.trim() ? { when: d.when.trim() } : {}),
    ...(d.copyOf ? { copy_of: d.copyOf } : {}),
  };
}

// previewNewBody asks about a rule not saved yet, which the preview takes as on.
export function previewNewBody(d: CorrelationDraft): PreviewCorrelationRuleInputBody {
  const { name: _name, label: _label, description: _description, ...rest } = createCorrelationBody(d);
  return rest;
}

// updateCorrelationBody is the PATCH: only what changed.
export function updateCorrelationBody(d: CorrelationDraft, was: CorrelationRule): CorrelationChange {
  const body: CorrelationChange = {};
  const before = parts(correlationDraftFrom(was));
  const now = parts(d);
  if (d.label.trim() !== (was.label ?? "")) body.label = d.label.trim();
  if (d.description.trim() !== (was.description ?? "")) body.description = d.description.trim();
  const retyped = d.type !== was.type;
  if (retyped) body.type = d.type;
  for (const k of ["event", "related_event", "relationship"] as const) {
    if (retyped || JSON.stringify(now[k]) !== JSON.stringify(before[k])) Object.assign(body, { [k]: now[k] });
  }
  if (d.timeLimit.trim() !== withinWords(was.time_limit)) body.time_limit = d.timeLimit.trim();
  if (d.when.trim() !== (was.when ?? "")) body.when = d.when.trim();
  return body;
}

// originalOf is the shipped rule a copy would switch off: the one it was copied
// from, while that is still on.
export function originalOf(r: Pick<CorrelationRule, "copy_of">, all: readonly CorrelationRule[]): CorrelationRule | undefined {
  return r.copy_of ? all.find((x) => x.official && x.name === r.copy_of && x.enabled) : undefined;
}

// linksOnly is a change whose rule only links events, before and after: it moves
// no alarm, and the preview says nothing of links (#4579), so none is asked.
export const linksOnly = (r: Pick<CorrelationRule, "type">, change: { type?: string }): boolean => r.type === "related_to" && (change.type ?? r.type) === "related_to";

// ---- why an alarm is not grouped -----------------------------------------

export const FAILED_WORDS: Record<string, string> = {
  off: "switched off",
  newer: "changed after this alarm opened",
  event: "about another event",
  relationship: "no such connection",
  related_event: "no such alarm there",
  alarm_effect: "that alarm does less",
  caused: "that alarm has no cause of its own",
  same_port: "another port, or port not known",
  time_limit: "too far apart in time",
  loop: "this alarm caused that one",
  when: "its expression is not true",
};
