import { PROTOCOL_ENDS } from "./connections.gen";
import { PROTOCOLS, protocolWord, type Box, type CorrelationDraft, type CorrelationOutcome, type CorrelationPreview, type CorrelationType, type Line } from "./correlation_rules";
import { addLine, eventLabel, removeLine, type EventOption } from "./correlation_form";
import { deriveName, entityLabel } from "./entities";

// The correlation rule form is told from the event that sets things off
// (#3759): the trigger, then what follows it. This is the pure half of that
// view. The draft underneath keeps the API's own shape, an upstream box and a
// downstream box, so which box is the trigger is worked out here and nowhere
// else. The trigger is the API's related_event.
export type Part = "trigger" | "follow";

export const triggerBox = (d: CorrelationDraft): Box => (d.sameSystem ? "upper" : d.root);
const boxOf = (d: CorrelationDraft, part: Part): Box => {
  const t = triggerBox(d);
  return part === "trigger" ? t : t === "upper" ? "lower" : "upper";
};
export const linesOf = (d: CorrelationDraft, part: Part): Line[] => d[boxOf(d, part)];
export const addEvent = (d: CorrelationDraft, part: Part, value: string): CorrelationDraft => addLine(d, boxOf(d, part), value);
export const removeEvent = (d: CorrelationDraft, part: Part, value: string): CorrelationDraft => removeLine(d, boxOf(d, part), value);

// ---- the relationship ------------------------------------------------------

// A relationship as the form offers it. Its words are the connection catalog's.
// reaches says where what follows is. A port one starts at the component and
// ends at the port it is plugged into, so it runs the other way underneath.
export type Relation = { key: string; protocol: string; port: boolean; label: string; source: string; reaches: string };

const ends = (p: string) => PROTOCOL_ENDS[p] ?? { source: protocolWord(p), reaches: protocolWord(p) };
const PORT = "port:";
// Power is one pick for the outlet and for PoE, as .power is in an expression.
// A rule that holds only one of the two keeps that one's word.
const POWER = ["ac_power", "poe"];
const power = (): Relation => ({ ...cable("ac_power"), key: "power", label: "Power" });
const protocolsOf = (key: string): string[] => (key === "power" ? POWER : [key]);
const bothPower = (protocols: readonly string[]) => POWER.every((p) => protocols.includes(p));
const cables = (protocols: readonly string[]): Relation[] =>
  bothPower(protocols) ? [...new Set(protocols.map((p) => (POWER.includes(p) ? "power" : p)))].map((k) => (k === "power" ? power() : cable(k))) : protocols.map(cable);
export const relationshipLabels = (protocols: readonly string[]): string[] => cables(protocols).map((r) => r.label);
const cable = (p: string): Relation => ({ key: p, protocol: p, port: false, label: protocolWord(p), source: ends(p).source, reaches: ends(p).reaches });
const portOf = (p: string): Relation => ({ key: PORT + p, protocol: p, port: true, label: protocolWord(p), source: "a component", reaches: ends(p).pluggedInto! });
// A host link is no cable, and the server takes it with anything; the form
// keeps it to itself.
const ALONE = new Set(["host"]);
const SAME: Relation = { key: "same", protocol: "", port: false, label: "Same system", source: "a component or system", reaches: "anything in the same system" };

function all(type: CorrelationType): Relation[] {
  const joined = PROTOCOLS.filter((p) => p.name !== "poe").map((p) => (p.name === "ac_power" ? power() : cable(p.name)));
  if (type === "related_to") return [...joined, SAME];
  return [...joined, ...PROTOCOLS.filter((p) => ends(p.name).pluggedInto && ends(p.name).factKey === "link-state").map((p) => portOf(p.name))];
}

const isPort = (d: CorrelationDraft): boolean => d.type === "caused_by" && !d.sameSystem && d.root === "lower";

export function chosen(d: CorrelationDraft): Relation[] {
  if (d.sameSystem) return [SAME];
  return isPort(d) ? d.protocols.map(portOf) : cables(d.protocols);
}

// offered is what can still be added: the cables go together, the rest alone.
export function offered(d: CorrelationDraft): Relation[] {
  const held = chosen(d);
  if (held.some((r) => r.port || r.key === "same" || ALONE.has(r.key))) return [];
  const keys = new Set(held.map((r) => r.key));
  return all(d.type).filter((r) => !keys.has(r.key) && (held.length === 0 || (!r.port && r.key !== "same" && !ALONE.has(r.key))));
}

// turned puts the trigger in box, the events following it.
function turned(d: CorrelationDraft, box: Box): CorrelationDraft {
  if (box === triggerBox(d)) return { ...d, root: box };
  return { ...d, root: box, upper: d.lower, lower: d.upper };
}

export function pickRelation(d: CorrelationDraft, key: string): CorrelationDraft {
  // What was typed about a port goes with the port.
  const bare = (x: CorrelationDraft): CorrelationDraft => ({ ...x, upper: x.upper.map(({ samePort: _, ...l }) => l), lower: x.lower.map(({ samePort: _, ...l }) => l) });
  if (key === SAME.key) return { ...bare(turned(d, "upper")), sameSystem: true, protocols: [] };
  if (key.startsWith(PORT)) return { ...bare(turned(d, "lower")), sameSystem: false, protocols: [key.slice(PORT.length)] };
  const held = chosen(d);
  const keys = protocolsOf(key);
  const alone = ALONE.has(key) || held.some((r) => r.port || r.key === SAME.key || ALONE.has(r.key));
  if (held.length === 0 || alone) {
    const next = turned(d, "upper");
    return { ...(isPort(d) || d.sameSystem ? bare(next) : next), sameSystem: false, protocols: keys };
  }
  return { ...d, protocols: [...d.protocols.filter((p) => !keys.includes(p)), ...keys] };
}

export function dropRelation(d: CorrelationDraft, key: string): CorrelationDraft {
  const gone = protocolsOf(key.startsWith(PORT) ? key.slice(PORT.length) : key);
  const rest = d.protocols.filter((p) => !gone.includes(p));
  if (key === SAME.key) return { ...d, sameSystem: false };
  return rest.length ? { ...d, protocols: rest } : { ...turned(d, "upper"), protocols: [] };
}

// retype changes the type, and drops a relationship the new one does not take.
export function retype(d: CorrelationDraft, type: CorrelationType): CorrelationDraft {
  const drop = (type === "caused_by" && d.sameSystem) || (type === "related_to" && isPort(d));
  const next = drop ? { ...turned(d, "upper"), sameSystem: false, protocols: [] } : d;
  return { ...next, type };
}

const anyOf = (words: string) => words.replace(/^an? /, "any ");
const either = (words: string[]) => [...new Set(words)].join(" or ");
// "any power source or network device": any is said once.
const joinAny = (words: string[]) => either(words.map((w, i) => (i === 0 ? anyOf(w) : w.replace(/^an? /, ""))));

// A Related to rule may be saved with its trigger on the reached end.
const reversed = (d: CorrelationDraft) => d.type === "related_to" && !d.sameSystem && d.root === "lower";

export function triggerWhere(d: CorrelationDraft): string {
  const held = chosen(d);
  if (held.length === 0) return "";
  if (d.sameSystem) return "any component or system";
  if (held[0]!.port) return "any component";
  return joinAny(held.map((r) => (reversed(d) ? r.reaches : r.source)));
}

export function followWhere(d: CorrelationDraft): string {
  const held = chosen(d);
  if (held.length === 0) return "";
  if (d.sameSystem) return SAME.reaches;
  if (held[0]!.port) return held[0]!.reaches;
  return either(held.map((r) => anyOf(reversed(d) ? r.source : r.reaches)));
}

// ---- the name --------------------------------------------------------------

const lower = (t: string) => (/^[A-Z]{2}/.test(t) ? t : t.charAt(0).toLowerCase() + t.slice(1));

export function autoName(d: CorrelationDraft, events: readonly EventOption[]): string {
  const names = (part: Part) => linesOf(d, part).map((l) => eventLabel(events, l.value));
  const held = chosen(d);
  if (!names("trigger").length || !held.length) return "";
  if (d.type === "related_to") return names("follow").length ? `${either(names("trigger"))} and ${either(names("follow").map(lower))}` : "";
  const where = d.sameSystem || held[0]!.port ? "a component" : either(held.map((r) => (reversed(d) ? r.reaches : r.source)));
  return `${either(names("trigger"))} on ${where}`;
}

export function freeName(label: string, taken: readonly string[]): string {
  const base = deriveName(label);
  let name = base;
  for (let n = 2; taken.includes(name); n++) name = `${base}-${n}`;
  return name;
}

// ---- the picture -----------------------------------------------------------

// An open alarm as the form reads it: its component, the value it is about and
// whether it is already under another.
export type OpenAlarm = { component: string; key: string; rolledUp?: boolean };
// A move the server's preview made: the alarm on component goes under the
// alarm underAlarm, on under.
export type Move = { component: string; name: string; label: string; message: string; under: string; underName: string; underLabel: string; underAlarm: string };

export type ExampleKid = { id: string; name: string; label: string; events: string[] };
export type Example = { id: string; name: string; label: string; alarm: string; kids: ExampleKid[] };

// pictureExamples is the rule's ends as the fleet has them, taken from the
// server's preview alone: the API lists no connections fleet-wide, so nothing
// else says which two things are joined. Every box is in alarm. Those with most
// under them come first.
export function pictureExamples(moves: readonly Move[]): Example[] {
  const by = new Map<string, Example>();
  for (const m of moves) {
    const ex = by.get(m.under) ?? { id: m.under, name: m.underName, label: m.underLabel, alarm: m.underAlarm, kids: [] };
    let kid = ex.kids.find((k) => k.id === m.component);
    if (!kid) ex.kids.push((kid = { id: m.component, name: m.name, label: m.label, events: [] }));
    if (!kid.events.includes(m.message)) kid.events.push(m.message);
    by.set(m.under, ex);
  }
  const out = [...by.values()];
  for (const x of out) x.kids.sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));
  return out.sort((a, b) => b.kids.length - a.kids.length || a.name.localeCompare(b.name));
}

// ---- the preview -----------------------------------------------------------

type Moved = NonNullable<CorrelationOutcome["alarms"]>[number];
export type PreviewFacts = { rollUp: number; apart: number; up: Moved[]; leftOut: Moved[]; week: number };

// without is the same rule asked with no expression: what it would take in and
// the expression leaves out.
export function previewFacts(answer: CorrelationPreview, without?: CorrelationPreview): PreviewFacts {
  const o = answer.open_alarms;
  const up = (o.alarms ?? []).filter((m) => m.to);
  const taken = new Set(up.map((m) => m.alarm_id));
  const week = answer.closed_alarms;
  return {
    rollUp: o.grouped + o.moved + o.relinked,
    apart: o.apart,
    up,
    leftOut: (without?.open_alarms.alarms ?? []).filter((m) => m.to && !taken.has(m.alarm_id)),
    week: week.grouped + week.moved + week.relinked,
  };
}

// whyNothing is the first reason that is certain. open is undefined where not
// every open alarm was read, and then nothing is said about which exist.
export function whyNothing(p: { draft: CorrelationDraft; events: readonly EventOption[]; answer: CorrelationPreview; open?: readonly OpenAlarm[] }): string {
  const n = p.answer.open_alarms.not_saved;
  if (n > 0) return `${n} ${n === 1 ? "alarm was" : "alarms were"} not checked: a value the expression reads wasn't saved when ${n === 1 ? "it" : "they"} opened.`;
  if (!p.open) return "No open alarm would move.";
  const keys = (part: Part) => new Set(linesOf(p.draft, part).map((l) => l.value));
  const name = (part: Part) => either(linesOf(p.draft, part).map((l) => eventLabel(p.events, l.value)));
  const of = (part: Part) => p.open!.filter((a) => keys(part).has(a.key));
  if (of("trigger").length === 0) return `No open ${name("trigger")} alarm.`;
  const follow = of("follow");
  if (follow.length === 0) return `No open ${name("follow")} alarm.`;
  const rel = either(chosen(p.draft).map((r) => r.label));
  const held = follow.filter((a) => a.rolledUp).length;
  if (held === follow.length) return `The open ${name("follow")} alarms are already rolled up.`;
  if (held > 0) return `${held} open ${name("follow")} ${held === 1 ? "alarm is" : "alarms are"} already rolled up. No other would move.`;
  if (chosen(p.draft)[0]?.port) return "No two of them fit: the device must be taken down by something else first.";
  const limit = /^(\d+)([hms])$/.exec(p.draft.timeLimit);
  const unit = { h: "hour", m: "minute", s: "second" }[limit?.[2] ?? "m"];
  return `No two of them are joined by ${rel} and ${limit?.[1] ?? "?"} ${unit}${limit?.[1] === "1" ? "" : "s"} apart or less${p.draft.when.trim() ? ", with the expression true" : ""}.`;
}
