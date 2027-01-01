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
// connection joins.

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

export type Side = "upstream" | "downstream";
export const SIDES: { side: Side; label: string; means: string }[] = [
  { side: "upstream", label: "Upstream", means: "something it depends on" },
  { side: "downstream", label: "Downstream", means: "something that depends on it" },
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
  eventKey: string;
  relatedKey: string;
  effect: string;
  side: Side;
  protocols: string[];
  samePort: boolean;
  timeLimit: string;
  when: string;
  // The shipped rule this is copied from, "" for none. Fixed at create.
  copyOf: string;
};

export function emptyCorrelationDraft(): CorrelationDraft {
  return { name: "", label: "", description: "", eventKey: "", relatedKey: "", effect: "outage", side: "upstream", protocols: [], samePort: false, timeLimit: "10m", when: "", copyOf: "" };
}

export function correlationDraftFrom(r: CorrelationRule): CorrelationDraft {
  return {
    name: r.name,
    label: r.label ?? "",
    description: r.description ?? "",
    eventKey: r.event.sample_key ?? "",
    relatedKey: r.related_event.sample_key ?? "",
    effect: r.related_event.alarm_effect ?? "",
    side: sideOf(r.relationship.side).side,
    protocols: [...(r.relationship.protocols ?? [])],
    samePort: r.relationship.same_port ?? false,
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
  if (!d.eventKey) out.eventKey = "Pick the event.";
  if (!d.relatedKey) out.relatedKey = "Pick what causes it.";
  if (d.protocols.length === 0) out.protocols = "Pick at least one.";
  if (!d.timeLimit.trim() || readDuration(d.timeLimit)) out.timeLimit = "A duration like 10m or 1h.";
  return out;
}

// The parts the server replaces whole. Downstream explains an alarm about a
// port by what is plugged into it, which is only a cause when something else
// caused its alarm, so it says both (the server refuses it without them).
function parts(d: CorrelationDraft) {
  const down = d.side === "downstream";
  return {
    event: { sample_key: d.eventKey },
    related_event: { sample_key: d.relatedKey, ...(d.effect ? { alarm_effect: d.effect } : {}), ...(down ? { caused: true } : {}) },
    relationship: { side: d.side, protocols: d.protocols, ...(down || d.samePort ? { same_port: true } : {}) },
  };
}

export function createCorrelationBody(d: CorrelationDraft): CreateCorrelationRuleInputBody {
  return {
    name: d.name.trim(),
    ...(d.label.trim() ? { label: d.label.trim() } : {}),
    ...(d.description.trim() ? { description: d.description.trim() } : {}),
    ...parts(d),
    time_limit: d.timeLimit.trim(),
    type: "caused_by",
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
  for (const k of ["event", "related_event", "relationship"] as const) {
    if (JSON.stringify(now[k]) !== JSON.stringify(before[k])) Object.assign(body, { [k]: now[k] });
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
