import { query } from "@solidjs/router";
import { api } from "../api/client";
import type {
  AlarmCorrelationOutputBody,
  CorrelationEventBody,
  CorrelationRelatedBody,
  CorrelationOutcomeBody,
  CorrelationRuleBody,
  CreateCorrelationRuleInputBody,
  PreviewCorrelationRuleInputBody,
  PreviewCorrelationRuleOutputBody,
  UpdateCorrelationRuleInputBody,
} from "../api/api.gen";
import type { CatalogNameRef } from "./catalog_key";
import { PROTOCOL_ENDS, PROTOCOL_LABELS } from "./connections.gen";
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
export type EventEntry = CorrelationEventBody;
export type RelatedEntry = CorrelationRelatedBody;
type Sides = Pick<CorrelationRuleBody, "event" | "related_event" | "relationship">;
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

// A value no alarm rule reads is named by its property.
export function eventChoices(rules: readonly EventRule[], properties: readonly { name: string; label?: string }[] = []): EventChoice[] {
  const by = new Map<string, EventRule[]>();
  for (const r of rules) {
    if (!r.severity) continue; // no severity, no alarm to link
    by.set(r.sample_key, [...(by.get(r.sample_key) ?? []), r]);
  }
  const rest = properties.filter((p) => p.label && !by.has(p.name)).map((p) => ({ key: p.name, name: p.label! }));
  return [...by]
    .map(([key, rs]) => ({
      key,
      name: [...new Set([...rs].sort((a, b) => Number(b.official) - Number(a.official) || entityLabel(a).localeCompare(entityLabel(b))).map(entityLabel))].join(", "),
    }))
    .concat(rest)
    .sort((a, b) => a.name.localeCompare(b.name));
}

export const eventName = (choices: readonly EventChoice[], key: string): string => choices.find((c) => c.key === key)?.name ?? key;

// What a rule says of its two events.
export type CorrelationType = "caused_by" | "related_to";
export const TYPES: { type: CorrelationType; label: string; means: string }[] = [
  { type: "caused_by", label: "Causes", means: "the alarms it causes roll up under it" },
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

// The draft is the picture: an upstream box and a downstream box, each holding
// events, joined by a connection. Which of the two the API calls related_event
// follows from where the root alarm is, so it is worked out only here.
export type Box = "upper" | "lower";

// A line of a box: an event, named by the value its event rule reads or as
// "type:<name>" for an event type, and what is set about that one event.
export type Line = {
  value: string;
  // "outage" or "degraded" narrows the root alarm to that effect, "" to none.
  effect: string;
  // Only on the outlet or port the connection comes from. Left out, it is on for
  // an event about such a port.
  samePort?: boolean;
  // Kept as a Related to rule was written: the console offers no way to set it.
  caused?: boolean;
};

export type CorrelationDraft = {
  name: string;
  label: string;
  description: string;
  type: CorrelationType;
  upper: Line[];
  lower: Line[];
  // The box that is related_event: the root alarm's, for Caused by.
  root: Box;
  // Related to only: no connection, one component or two in one system.
  sameSystem: boolean;
  protocols: string[];
  // One number and its unit: 10m, 2h.
  timeLimit: string;
  when: string;
  // The shipped rule this is copied from, "" for none. Fixed at create.
  copyOf: string;
};

export function emptyCorrelationDraft(): CorrelationDraft {
  return { name: "", label: "", description: "", type: "caused_by", upper: [], lower: [], root: "upper", sameSystem: false, protocols: [], timeLimit: "10m", when: "", copyOf: "" };
}

const TYPED = "type:";
export const typedValue = (type: string): string => TYPED + type;
export const eventTypeOf = (value: string): string => (value.startsWith(TYPED) ? value.slice(TYPED.length) : "");
const valueOf = (e: EventEntry): string => (e.event_type ? typedValue(e.event_type) : (e.sample_key ?? ""));

export const factKeyOf = (p: string): string | undefined => PROTOCOL_ENDS[p]?.factKey;
export const aboutPort = (key: string, protocols: readonly string[]): boolean => protocols.some((p) => factKeyOf(p) === key);

// A Caused by rule whose root alarm is downstream explains a port's alarm by
// what is plugged into it: it needs the port, and a cause of the root's own.
export const portRoot = (d: CorrelationDraft): boolean => d.type === "caused_by" && !d.sameSystem && d.root === "lower";

// linePort is whether an upstream line is about the port alone.
export const linePort = (d: CorrelationDraft, l: Line): boolean => !d.sameSystem && (portRoot(d) || (l.samePort ?? aboutPort(l.value, d.protocols)));

export const secondsOf = (limit: string): number =>
  [...limit.matchAll(/(\d+)([hms])/g)].reduce((sum, [, n, u]) => sum + Number(n) * (u === "h" ? 3600 : u === "m" ? 60 : 1), 0);

// A saved limit as one number and its unit, which the form's two fields hold.
export function oneUnit(limit: string): string {
  const s = secondsOf(limit);
  if (s === 0) return limit;
  if (s % 3600 === 0) return `${s / 3600}h`;
  return s % 60 === 0 ? `${s / 60}m` : `${s}s`;
}

export function correlationDraftFrom(r: CorrelationRule): CorrelationDraft {
  const side = sideOf(r.relationship.side).side;
  const root: Box = side === "downstream" ? "lower" : "upper";
  const related = r.related_event.map((e): Line => ({ value: valueOf(e), effect: e.alarm_effect ?? "", ...(e.caused ? { caused: true } : {}), ...(root === "upper" && side !== "same_system" ? { samePort: e.same_port ?? false } : {}) }));
  const event = r.event.map((e): Line => ({ value: valueOf(e), effect: "", ...(root === "lower" ? { samePort: e.same_port ?? false } : {}) }));
  return {
    name: r.name,
    label: r.label ?? "",
    description: r.description ?? "",
    type: typeOf(r.type).type,
    upper: root === "upper" ? related : event,
    lower: root === "upper" ? event : related,
    root,
    sameSystem: side === "same_system",
    protocols: [...(r.relationship.protocols ?? [])],
    timeLimit: oneUnit(r.time_limit),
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

export type CorrelationDraftErrors = Partial<Record<"name" | "upper" | "lower" | "protocols" | "timeLimit", string>>;

export function correlationDraftErrors(d: CorrelationDraft, editing = false): CorrelationDraftErrors {
  const out: CorrelationDraftErrors = {};
  if (!editing) {
    const name = d.name.trim();
    const bad = name ? entityNameError(name) : "Name it: the API and CLI address a rule by its name.";
    if (bad) out.name = bad;
  }
  if (d.upper.length === 0) out.upper = "Add an event.";
  if (d.lower.length === 0) out.lower = "Add an event.";
  if (!d.sameSystem && d.protocols.length === 0) out.protocols = "Pick a relationship.";
  if (readDuration(d.timeLimit) || !d.timeLimit.trim()) out.timeLimit = "A number, such as 10.";
  return out;
}

// The parts the server replaces whole.
function parts(d: CorrelationDraft): Sides {
  const root: Box = d.sameSystem ? "upper" : d.root;
  const entry = (l: Line, box: Box): RelatedEntry => {
    const type = eventTypeOf(l.value);
    const out: RelatedEntry = type ? { event_type: type } : { sample_key: l.value };
    if (box === root) {
      if (l.effect && !type) out.alarm_effect = l.effect;
      if (portRoot(d) || (d.type === "related_to" && l.caused)) out.caused = true;
    }
    if (box === "upper" && linePort(d, l)) out.same_port = true;
    return out;
  };
  const other: Box = root === "upper" ? "lower" : "upper";
  return {
    event: d[other].map((l) => entry(l, other)),
    related_event: d[root].map((l) => entry(l, root)),
    relationship: d.sameSystem ? { side: "same_system" } : { side: root === "upper" ? "upstream" : "downstream", protocols: d.protocols },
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
  if (secondsOf(d.timeLimit) !== secondsOf(was.time_limit)) body.time_limit = d.timeLimit.trim();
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
