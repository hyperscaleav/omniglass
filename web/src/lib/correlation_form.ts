import { PROTOCOL_ENDS } from "./connections.gen";
import {
  aboutPort,
  correlationDraftFrom,
  eventTypeOf,
  factKeyOf,
  linePort,
  portRoot,
  protocolWord,
  secondsOf,
  typedValue,
  type Box,
  type CorrelationDraft,
  type CorrelationRule,
  type CorrelationType,
  type Line,
} from "./correlation_rules";
import { entityLabel } from "./entities";
import type { EventRule } from "./event_rules";
import type { EventTypeRow } from "./event_types";
import { effectOf, type HealthEffect, type SeverityLevel } from "./severity";

// The pure half of the two-box form (#3759): the events offered, what each box
// and line says, and what could never match.
//
// Nothing here is a phrase about an event. An event's words are its stored
// label and description, and a connection's are the connection catalog's.

// rules are the event rules that raise an alarm on the value.
export type EventOption = { value: string; label: string; description: string; alarm: boolean; rules: { label: string; description: string }[] };

// An event is the alarm event rules raise on one value, or an event type. A
// correlation rule matches on the value, so a value several event rules read is
// one line here, named by each of them.
export function eventOptions(rules: readonly EventRule[], types: readonly Pick<EventTypeRow, "name" | "label" | "description">[]): EventOption[] {
  const by = new Map<string, EventRule[]>();
  for (const r of rules) {
    if (!r.severity) continue; // no severity, no alarm
    by.set(r.sample_key, [...(by.get(r.sample_key) ?? []), r]);
  }
  const alarms = [...by].map(([key, rs]): EventOption => {
    const each = rs.map((r) => ({ label: entityLabel(r), description: r.description ?? "" })).sort((a, b) => a.label.localeCompare(b.label));
    return {
      value: key,
      label: [...new Set(each.map((r) => r.label))].join(" or "),
      // One rule's words would not describe the rest.
      description: each.every((r) => r.description === each[0]!.description) ? each[0]!.description : "",
      alarm: true,
      rules: each,
    };
  });
  const typed = types.map((t): EventOption => ({ value: typedValue(t.name), label: entityLabel(t), description: t.description ?? "", alarm: false, rules: [] }));
  return [...alarms, ...typed].sort((a, b) => a.label.localeCompare(b.label));
}

// A value no event rule raises is named by itself.
export function eventLabel(events: readonly EventOption[], value: string): string {
  const known = events.find((e) => e.value === value);
  return known ? known.label : eventTypeOf(value) || value;
}

// withNames adds the property's label for a value a rule already holds that
// nothing here names, so it reads as words and not as a key.
export function withNames(events: readonly EventOption[], values: readonly string[], properties: readonly { name: string; label?: string; description?: string }[]): EventOption[] {
  const named = properties.filter((p) => values.includes(p.name) && !events.some((e) => e.value === p.name));
  return [...events, ...named.map((p): EventOption => ({ value: p.name, label: entityLabel(p), description: p.description ?? "", alarm: false, rules: [] }))];
}

// ---- changing the boxes --------------------------------------------------

export function addLine(d: CorrelationDraft, box: Box, value: string): CorrelationDraft {
  return d[box].some((l) => l.value === value) ? d : { ...d, [box]: [...d[box], { value, effect: "" }] };
}

export const removeLine = (d: CorrelationDraft, box: Box, value: string): CorrelationDraft => ({ ...d, [box]: d[box].filter((l) => l.value !== value) });

export const setLine = (d: CorrelationDraft, box: Box, value: string, patch: Partial<Line>): CorrelationDraft => ({
  ...d,
  [box]: d[box].map((l) => (l.value === value ? { ...l, ...patch } : l)),
});

// Only Related to may join two events with no connection.
export const setType = (d: CorrelationDraft, type: CorrelationType): CorrelationDraft => ({ ...d, type, sameSystem: type === "related_to" && d.sameSystem });

export const setRoot = (d: CorrelationDraft, root: Box): CorrelationDraft => ({ ...d, root });

// ---- a line --------------------------------------------------------------

// portWord is the connection's word for the port an event is about, "outlet" or
// "port", and "" for an event about none.
export function portWord(l: Line, d: CorrelationDraft): string {
  if (!aboutPort(l.value, d.protocols)) return "";
  return d.protocols.some((p) => factKeyOf(p) === l.value && factKeyOf(p) === "outlet-state") ? "outlet" : "port";
}

export type Known = { events: readonly EventOption[]; rules: readonly EventRule[]; levels: readonly SeverityLevel[] };

function effectsOf(key: string, k: Known): Set<HealthEffect> {
  const out = new Set<HealthEffect>();
  for (const r of k.rules) {
    const level = r.sample_key === key && k.levels.find((l) => l.name === r.severity);
    if (level) out.add(effectOf(level));
  }
  return out;
}

// Outage only is a choice where the event can also just degrade, and where a
// saved rule already holds one.
export function effectChoice(l: Line, k: Known): boolean {
  if (l.effect) return true;
  const effects = effectsOf(l.value, k);
  return effects.has("outage") && effects.has("degraded");
}

// never marks a line no alarm could ever fit.
export type Problem = { message: string; never?: true; fix?: { label: string; apply: (d: CorrelationDraft) => CorrelationDraft } };

const AN: Record<string, string> = { outage: "an outage", degraded: "a degradation" };

// lineProblem is why a line could never match, or does nothing yet.
export function lineProblem(d: CorrelationDraft, box: Box, l: Line, k: Known): Problem | undefined {
  const type = eventTypeOf(l.value);
  if (type) {
    if (d.type !== "caused_by") return undefined;
    return { message: "It raises no alarm, and Caused by needs one.", never: true, fix: { label: "Use Related to", apply: (was) => setType(was, "related_to") } };
  }
  if (k.rules.length > 0 && !k.rules.some((r) => r.sample_key === l.value && r.severity)) {
    return { message: "No event rule raises it yet, so this does nothing yet." };
  }
  const root = d.sameSystem ? "upper" : d.root;
  const effects = effectsOf(l.value, k);
  if (box === root && l.effect && effects.size > 0 && !effects.has(l.effect as HealthEffect)) {
    return { message: `It never causes ${AN[l.effect]}, so this would never match.`, never: true, fix: { label: "Allow any effect", apply: (was) => setLine(was, box, l.value, { effect: "" }) } };
  }
  if (box === "upper" && d.protocols.length > 0 && linePort(d, l) && !aboutPort(l.value, d.protocols)) {
    return portRoot(d)
      ? { message: "It is not about a port, so with the root alarm downstream this would never match.", never: true, fix: { label: "Put the root alarm upstream", apply: (was) => setRoot(was, "upper") } }
      : { message: "It is not about a port, so this would never match.", never: true, fix: { label: "Take any port", apply: (was) => setLine(was, box, l.value, { samePort: false }) } };
  }
  return undefined;
}

// A box takes any of its events, so a rule is dead only where a whole box is.
export const neverMatches = (d: CorrelationDraft, k: Known): boolean =>
  (["upper", "lower"] as const).some((box) => d[box].length > 0 && d[box].every((l) => lineProblem(d, box, l, k)?.never));

// ---- what the picture says ------------------------------------------------

const ends = (p: string) => PROTOCOL_ENDS[p] ?? { source: protocolWord(p), reaches: protocolWord(p) };
const either = (words: string[]) => words.join(" or ");

export type BoxWords = { title: string; under: string; role: "root alarm" | "caused alarm" | "" };

export function boxWords(d: CorrelationDraft, box: Box): BoxWords {
  const role = d.type !== "caused_by" ? "" : box === d.root ? "root alarm" : "caused alarm";
  if (d.sameSystem) {
    return box === "upper" ? { title: "One component", under: "any component", role } : { title: "Same system", under: "that component or another in it", role };
  }
  const words = d.protocols.map((p) => (box === "upper" ? ends(p).source : ends(p).reaches));
  return { title: box === "upper" ? "Upstream" : "Downstream", under: either(words), role };
}

// spoken is a duration as a person says it: 1m is 1 minute.
const UNITS: Record<string, string> = { h: "hour", m: "minute", s: "second" };
export function spoken(limit: string): string {
  const m = /^(\d+)([hms])$/.exec(limit);
  return m ? `${m[1]} ${UNITS[m[2]!]}${m[1] === "1" ? "" : "s"}` : "…";
}

export type Part = { text: string; event?: boolean };

// sentence says the whole rule, once both boxes and the connection are in.
export function sentence(d: CorrelationDraft, events: readonly EventOption[]): Part[] {
  if (!d.upper.length || !d.lower.length || (!d.sameSystem && !d.protocols.length)) return [];
  const named = (box: Box): Part => ({ text: either(d[box].map((l) => eventLabel(events, l.value))), event: true });
  const on = (box: Box): Part => ({ text: d.sameSystem ? "" : ` on ${boxWords(d, box).under}` });
  const root = d.sameSystem ? "upper" : d.root;
  const tail: string[] = [];
  const port = d.upper.map((l) => (linePort(d, l) ? portWord(l, d) : "")).find(Boolean);
  if (port) tail.push(`on the same ${port}`);
  let when = `when they are within ${spoken(d.timeLimit)}`;
  if (portRoot(d)) when += " and the downstream alarm has a root alarm of its own";
  if (d.when.trim()) when += " and the expression is true";
  tail.push(when);
  const outage = d.type === "caused_by" && d[root].some((l) => l.effect === "outage") ? ", for an outage" : "";
  const rest = { text: `, ${tail.join(", ")}.` };
  if (d.type === "caused_by") {
    // The upstream box is always said first: the downstream words say "it".
    const said =
      root === "upper"
        ? [named("upper"), on("upper"), { text: outage && `${outage},` }, { text: " is the root alarm. " }, named("lower"), on("lower"), { text: " is grouped under it" }, rest]
        : [named("upper"), on("upper"), { text: " is grouped under the root alarm, " }, named("lower"), on("lower"), { text: outage }, rest];
    return said.filter((p) => p.text);
  }
  const where = d.sameSystem ? ", on one component or two in one system" : "";
  return [named("upper"), on("upper"), { text: " and " }, named("lower"), on("lower"), { text: ` show each other${where}` }, rest].filter((p) => p.text);
}

export const sentenceText = (parts: readonly Part[]): string => parts.map((p) => p.text).join("");

// ---- a rule that already says this ----------------------------------------

const lines = (d: CorrelationDraft, box: Box) =>
  d[box].map((l) => JSON.stringify([l.value, box === (d.sameSystem ? "upper" : d.root) ? l.effect : "", box === "upper" && linePort(d, l)])).sort();

const says = (d: CorrelationDraft) =>
  JSON.stringify([d.type, lines(d, "upper"), lines(d, "lower"), d.sameSystem || d.root, [...d.protocols].sort(), secondsOf(d.timeLimit), d.when.trim()]);

// sameAs is a saved rule that does exactly what the draft would.
export const sameAs = (d: CorrelationDraft, rules: readonly CorrelationRule[]): CorrelationRule | undefined =>
  rules.find((r) => says(correlationDraftFrom(r)) === says(d));
