import { PROTOCOL_ENDS } from "./connections.gen";
import { PROTOCOLS, correlationDraftFrom, protocolWord, type CorrelationDraft, type CorrelationRule, type Side } from "./correlation_rules";
import { entityLabel } from "./entities";
import type { EventRule } from "./event_rules";
import type { EventTypeRow } from "./event_types";
import { effectOf, type HealthEffect, type SeverityLevel } from "./severity";

// The pure half of the questions a correlation rule is written from (#3759):
// what happens first, then what happens and where, and what people should hear.
// The first event is the rule's related_event (the cause), the second its event.
//
// Nothing here is a phrase about an event. An event's words are its stored
// label and description, and a connection's are the connection catalog's.

export type EventOption = { value: string; label: string; description: string; alarm: boolean };

const TYPED = "type:";

// An event is the alarm event rules raise on one value, or an event type.
export function eventOptions(rules: readonly EventRule[], types: readonly Pick<EventTypeRow, "name" | "label" | "description">[]): EventOption[] {
  const by = new Map<string, EventRule[]>();
  for (const r of rules) {
    if (!r.severity) continue; // no severity, no alarm
    by.set(r.sample_key, [...(by.get(r.sample_key) ?? []), r]);
  }
  const alarms = [...by].map(([key, rs]) => {
    const ordered = [...rs].sort((a, b) => Number(b.official) - Number(a.official) || entityLabel(a).localeCompare(entityLabel(b)));
    return {
      value: key,
      label: [...new Set(ordered.map(entityLabel))].join(", "),
      // One of several rules' words would not describe the rest.
      description: ordered.every((r) => r.description === ordered[0]!.description) ? (ordered[0]!.description ?? "") : "",
      alarm: true,
    };
  });
  const typed = types.map((t) => ({ value: TYPED + t.name, label: entityLabel(t), description: t.description ?? "", alarm: false }));
  return [...alarms, ...typed].sort((a, b) => a.label.localeCompare(b.label));
}

export type Which = "first" | "second";

// eventValue is what a side of the draft holds, as an option names it.
export function eventValue(d: CorrelationDraft, which: Which): string {
  const [key, type] = which === "first" ? [d.relatedKey, d.relatedType] : [d.eventKey, d.eventType];
  return type ? TYPED + type : key;
}

export function eventPatch(which: Which, value: string): Partial<CorrelationDraft> {
  const type = value.startsWith(TYPED) ? value.slice(TYPED.length) : "";
  const key = type ? "" : value;
  return which === "first" ? { relatedKey: key, relatedType: type } : { eventKey: key, eventType: type };
}

// A value the draft holds that nothing raises is named by itself.
function nameOf(events: readonly EventOption[], value: string): string {
  const known = events.find((e) => e.value === value);
  return known ? known.label : value.replace(TYPED, "");
}

// ---- where ---------------------------------------------------------------

export type Connection = { value: string; label: string; side: Side; protocol?: string };

export const SAME_SYSTEM = "same_system";
const ends = (p: string) => PROTOCOL_ENDS[p] ?? { source: protocolWord(p), reaches: protocolWord(p) };
const aboutPort = (key: string, protocols: readonly string[]) => protocols.some((p) => ends(p).factKey === key);

const up = (p: string): Connection => ({ value: `up:${p}`, label: ends(p).reaches, side: "upstream", protocol: p });
const down = (p: string): Connection => ({ value: `down:${p}`, label: ends(p).pluggedInto ?? "a device it depends on", side: "downstream", protocol: p });

// The places the second event can be. The port a device is plugged into is
// offered only for an event about such a port; what a saved rule already holds
// is always offered.
export function connectionChoices(d: CorrelationDraft): Connection[] {
  const names = PROTOCOLS.map((p) => p.name);
  const held = d.side === "same_system" ? [] : d.protocols;
  const upstream = [...names, ...held.filter((p) => !names.includes(p))].map(up);
  const ports = names.filter((p) => ends(p).factKey && ends(p).factKey === d.eventKey);
  const downstream = [...new Set([...ports, ...(d.side === "downstream" ? held : [])])].map(down);
  return [...upstream, ...downstream, { value: SAME_SYSTEM, label: "one in the same system", side: "same_system" }];
}

export const connectionPicked = (d: CorrelationDraft, c: Connection): boolean =>
  c.side === "same_system" ? d.side === "same_system" : d.side === c.side && d.protocols.includes(c.protocol!);

// pickConnection ticks or unticks one place. A rule has one side, so a place on
// another side starts the list again.
export function pickConnection(d: CorrelationDraft, c: Connection, on: boolean): Partial<CorrelationDraft> {
  if (c.side === "same_system") return { side: on ? "same_system" : "upstream", protocols: [] };
  const held = d.side === c.side ? d.protocols : [];
  return { side: c.side, protocols: on ? [...held, c.protocol!] : held.filter((p) => p !== c.protocol) };
}

export const whereAnswered = (d: CorrelationDraft): boolean => d.side === "same_system" || d.protocols.length > 0;

// A caused_by rule needs an alarm on both sides and a connection between them.
export const canCause = (d: CorrelationDraft): boolean => !d.relatedType && !d.eventType && d.side !== "same_system";

// ---- what a pick sets ----------------------------------------------------

export type Known = { events: readonly EventOption[]; rules: readonly EventRule[]; levels: readonly SeverityLevel[] };

// What the event rules on a value can do to a component.
function effectsOf(key: string, k: Known): Set<HealthEffect> {
  const out = new Set<HealthEffect>();
  for (const r of k.rules) {
    const level = r.sample_key === key && k.levels.find((l) => l.name === r.severity);
    if (level) out.add(effectOf(level));
  }
  return out;
}

// autoPicks is what the questions set for the reader: the cause's effect, the
// same port and, for the port a device is plugged into, that the cause has a
// cause of its own. The shipped rules are written the same way.
export function autoPicks(d: CorrelationDraft, k: Known): Pick<CorrelationDraft, "effect" | "samePort" | "caused"> {
  const downstream = d.side === "downstream";
  const firstIsPort = d.side === "upstream" && aboutPort(d.relatedKey, d.protocols);
  let effect = "";
  if (d.type === "caused_by" && !firstIsPort) {
    const [only, ...more] = [...effectsOf(d.relatedKey, k)];
    if (only && only !== "none" && more.length === 0) effect = only;
  }
  return { effect, samePort: downstream || firstIsPort, caused: downstream && d.type === "caused_by" ? true : undefined };
}

// ---- a rule that could never match ---------------------------------------

export type Problem = { message: string; fix?: { label: string; patch: Partial<CorrelationDraft> } };

const AN: Record<string, string> = { outage: "an outage", degraded: "a degradation" };

export function neverMatches(d: CorrelationDraft, k: Known): Problem[] {
  const out: Problem[] = [];
  for (const key of [d.relatedKey, d.eventKey]) {
    if (key && k.rules.length > 0 && !k.rules.some((r) => r.sample_key === key && r.severity)) {
      out.push({ message: `No event rule raises ${key} yet, so the rule does nothing yet.` });
    }
  }
  const first = nameOf(k.events, eventValue(d, "first"));
  const effects = effectsOf(d.relatedKey, k);
  if (d.effect && effects.size > 0 && !effects.has(d.effect as HealthEffect)) {
    out.push({ message: `${first} never causes ${AN[d.effect]}, so this would never match.`, fix: { label: "Allow any effect", patch: { effect: "" } } });
  }
  if (d.samePort && d.side === "upstream" && d.relatedKey && !aboutPort(d.relatedKey, d.protocols)) {
    out.push({ message: `${first} is not about a port, so Same port would never match.`, fix: { label: "Turn off Same port", patch: { samePort: false } } });
  }
  return out;
}

// ---- the sentence --------------------------------------------------------

export type Part = { text: string; event?: boolean };

const either = (words: string[]) => words.join(" or ");

// Where each of the two is, in the catalog's words.
function places(d: CorrelationDraft): { first: string; second: string; source: string } {
  if (d.side === "same_system") return { first: "a device", second: "it or on another device in the same system", source: "the same device or system" };
  if (d.side === "downstream") return { first: "a device", second: either(d.protocols.map((p) => down(p).label)), source: "that device" };
  return {
    first: either(d.protocols.map((p) => ends(p).source)),
    second: either(d.protocols.map((p) => ends(p).reaches)),
    source: either(d.protocols.map((p) => ends(p).source.replace(/^an? /, "its "))),
  };
}

// spoken is a duration as a person says it: 1h30m is 1 hour 30 minutes. One
// still being typed is shown as it is.
const UNITS: Record<string, string> = { h: "hour", m: "minute", s: "second" };
export function spoken(limit: string): string {
  if (!/^(\d+[hms])+$/.test(limit)) return limit || "…";
  return [...limit.matchAll(/(\d+)([hms])/g)]
    .filter(([, n]) => Number(n) > 0)
    .map(([, n, u]) => `${n} ${UNITS[u!]}${n === "1" ? "" : "s"}`)
    .join(" ");
}

// sentence says what the rule does so far. typed is whether the third question
// has been answered.
export function sentence(d: CorrelationDraft, events: readonly EventOption[], typed: boolean): Part[] {
  const first = eventValue(d, "first");
  const second = eventValue(d, "second");
  if (!first) return [];
  const named = (v: string): Part => ({ text: nameOf(events, v), event: true });
  if (!second) return [named(first), { text: ", then …" }];
  if (!whereAnswered(d)) return [named(first), { text: ", then " }, named(second), { text: " …" }];
  const at = places(d);
  const out: Part[] = [named(first), { text: ` on ${at.first}, then ` }, named(second), { text: ` on ${at.second}, within ${spoken(d.timeLimit)}.` }];
  if (typed) out.push({ text: d.type === "caused_by" ? " The first caused the second." : " Both are shown together." });
  return out;
}

export const sentenceText = (parts: readonly Part[]): string => parts.map((p) => p.text).join("");

// catches is what the rule would take and what it would not, said from its picks.
export function catches(d: CorrelationDraft, events: readonly EventOption[]): { yes: string[]; no: string[] } {
  const first = nameOf(events, eventValue(d, "first"));
  const second = nameOf(events, eventValue(d, "second"));
  const at = places(d);
  const within = spoken(d.timeLimit);
  const yes = d.side === "same_system"
    ? `${second} on ${at.second}, within ${within} of ${first}`
    : `${second} on ${at.second}, within ${within} of ${first} on ${at.source}`;
  const no = [`The two more than ${within} apart`, d.side === "same_system" ? "Two devices in no system together" : "Two devices not joined that way"];
  if (d.effect === "outage") no.push(`${first} on ${d.side === "upstream" ? "the " + either(d.protocols.map((p) => ends(p).source.replace(/^an? /, ""))) : "that device"} that only degrades it`);
  if (d.samePort && d.side === "upstream") no.push(`${first} on another ${either(d.protocols.map((p) => (ends(p).factKey === "outlet-state" ? "outlet" : "port")))}`);
  return { yes: [yes], no };
}

// ---- a rule that already says this ---------------------------------------

const seconds = (limit: string): number =>
  [...limit.matchAll(/(\d+)([hms])/g)].reduce((sum, [, n, u]) => sum + Number(n) * (u === "h" ? 3600 : u === "m" ? 60 : 1), 0);

const says = (d: CorrelationDraft) =>
  JSON.stringify([d.type, eventValue(d, "first"), eventValue(d, "second"), d.side, [...d.protocols].sort(), d.samePort, d.effect, seconds(d.timeLimit), d.when.trim()]);

// sameAs is a saved rule that does exactly what the draft would.
export const sameAs = (d: CorrelationDraft, rules: readonly CorrelationRule[]): CorrelationRule | undefined =>
  rules.find((r) => says(correlationDraftFrom(r)) === says(d));
