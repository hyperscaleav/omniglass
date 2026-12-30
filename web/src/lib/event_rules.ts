import { changedKeys, untouched, type Units } from "./follow_server";
import { api } from "../api/client";
import type { CatalogNameRef } from "./catalog_key";
import type { CreateEventRuleInputBody, CriteriaBody, CriteriaInput, EventRuleBody, EventRuleStateOutputBody, RuleFiringBody, RuleOpenAlarmBody, RuleStreakBody, UpdateEventRuleInputBody } from "../api/api.gen";
import type { SeverityLevel } from "./severity";
import type { PreviewEventRule } from "./expressions";
import { rel } from "./format";
import { entityNameError } from "./names";
import { query } from "@solidjs/router";
import { TOO_LARGE, tooLarge } from "./whole_number";

// The event rules data layer (#918, #921; ADR-0144): thin typed wrappers over
// /event-rules plus the pure core the Rules page reads a rule through. A rule
// reads one sample key (a property or a metric, whose lane the server derives
// from the catalogs), opens an alarm at its severity when a sample meets its
// fire criteria for the fire sustain, and clears it on its clear criteria (or,
// absent one, the opposite of the fire criteria) held for the clear sustain.
// Rules read like a catalog: any rule:read lists them all, with live counts
// over the components the caller may read; writing one takes an all-scope
// grant. Official rules ship with the platform and are read-only.
//
// The pure half (the words a criterion reads as, the ops a lane allows, the
// draft a form edits and the bodies it sends) takes plain values, so the form's
// rules are unit-tested without a component.

export type EventRule = EventRuleBody;
// A stored criterion is an expression (#957); a body may still send the short
// form {op, value}, which the server lowers (eq "down" is value == "down").
export type RuleCriteria = CriteriaBody;
export type RuleCriteriaInput = CriteriaInput;
export type RuleOp = NonNullable<RuleCriteriaInput["op"]>;
export type ShortForm = { op: RuleOp; value: string | number };
export type RuleLane = EventRule["sample_lane"];
export type RuleState = EventRuleStateOutputBody;
export type RuleOpenAlarm = RuleOpenAlarmBody;
export type RuleStreak = RuleStreakBody;
export type RuleFiring = RuleFiringBody;
export type CreateEventRule = CreateEventRuleInputBody;
export type UpdateEventRule = UpdateEventRuleInputBody;

export const EVENT_RULES_KEY = "event_rules";
export const eventRulesQuery = query(listEventRules, EVENT_RULES_KEY);
// Keyed by the rule's namespace and name (ADR-0318), so builtin/x and local/x keep apart.
export const ruleStateQuery = query((namespace: string, name: string) => getRuleState({ namespace, name }), `${EVENT_RULES_KEY}/state`);

export async function listEventRules(): Promise<EventRule[]> {
  const { data, error } = await api.GET("/event-rules");
  if (error) throw error;
  return (data?.event_rules ?? []) as EventRule[];
}

export async function getRuleState(ref: CatalogNameRef): Promise<{ firings: RuleFiring[]; open: RuleOpenAlarm[]; pending: RuleStreak[]; last_judged_at?: string }> {
  const { data, error } = await api.GET("/event-rules/{namespace}/{name}/state", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
  return { firings: data?.firings ?? [], open: data?.open ?? [], pending: data?.pending ?? [], last_judged_at: data?.last_judged_at };
}

// judgedWords says when a rule last evaluated a sample (#929). The time moves
// only when the rule evaluates: a changed value, or a streak, window, age or
// variable. It is not when the key last arrived. The server stamps it at most
// once per rule every 5s, so the words carry that bound. A rule that has
// evaluated nothing says so.
export function judgedWords(at: string | undefined): string {
  return at ? `Last evaluated a sample ${rel(at)} (to within 5s)` : "Has not evaluated a sample yet";
}

export async function createEventRule(body: CreateEventRule): Promise<EventRule> {
  const { data, error } = await api.POST("/event-rules", { body });
  if (error) throw error;
  return data as EventRule;
}

export async function updateEventRule(ref: CatalogNameRef, body: UpdateEventRule): Promise<EventRule> {
  const { data, error } = await api.PATCH("/event-rules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
  return data as EventRule;
}

// renameEventRule moves an operator rule's name (#977). Its own custom method,
// not a PATCH field: the name is the address an operator types, and every
// reference inside the platform holds the rule's uuid, so nothing there moves
// with it. The answer carries the uuid.
export async function renameEventRule(ref: CatalogNameRef, to: string): Promise<EventRule> {
  const { data, error } = await api.POST("/event-rules/{namespace}/{name}:rename", { params: { path: { namespace: ref.namespace, name: ref.name } }, body: { name: to } });
  if (error) throw error;
  return data as EventRule;
}

export async function deleteEventRule(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/event-rules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

// ---- the lane and its comparisons ------------------------------------------

// A property compares text, so only equality means anything; a metric compares
// numbers with all six. The server refuses the rest with a 422; the form never
// offers them.
export const OPS_BY_LANE: Record<RuleLane, RuleOp[]> = {
  property: ["eq", "ne"],
  metric: ["eq", "ne", "gt", "ge", "lt", "le"],
};

// The words each op reads as in a select, lane-aware: "is" for text, a
// comparison for numbers.
export function opLabel(op: RuleOp, lane: RuleLane): string {
  if (lane === "property") return op === "eq" ? "is" : "is not";
  return { eq: "equals", ne: "does not equal", gt: "above", ge: "at or above", lt: "below", le: "at or below" }[op];
}

// ---- reading a rule in words -----------------------------------------------

// sustainWords renders a Go duration the way an operator says it: "5m0s" is
// 5m and "1h0m0s" is 1h, and a zero sustain is no sustain at all (""), since
// "for 0s" says nothing.
export function sustainWords(d: string | undefined): string {
  const s = (d ?? "").trim();
  if (s === "" || /^0+(\.0+)?(ns|us|µs|ms|s|m|h)?$/.test(s)) return "";
  return s.replace(/(\d)m0s$/, "$1m").replace(/(\d)h0m$/, "$1h");
}

// A number is written as a plain decimal, the form a number box accepts back:
// JavaScript would write 0.0000001 as 1e-7 (#4450).
function valueText(v: unknown): string {
  if (typeof v === "number") return plainDecimal(JSON.stringify(v));
  return typeof v === "string" ? v : JSON.stringify(v);
}

// shortForm reads a stored expression back as the builder's {op, value}
// when it is one the server's lowering writes: value, a comparison, and a
// JSON string, a number, or true or false. Anything else (an expression an
// author wrote) has no short form: the console shows it as written and never
// overwrites it (editing it arrives with the expression field, #960).
const SYMBOL_OP: Record<string, RuleOp> = { "==": "eq", "!=": "ne", ">": "gt", ">=": "ge", "<": "lt", "<=": "le" };
const LOWERED = /^value (==|!=|>=|<=|>|<) (.+)$/;

export function shortForm(c: RuleCriteria | null | undefined): ShortForm | null {
  const m = c ? LOWERED.exec(c.expr) : null;
  if (!m) return null;
  const lit = m[2];
  if (lit === "true" || lit === "false") return { op: SYMBOL_OP[m[1]], value: lit };
  // A plain decimal only: the lowering writes numbers as Postgres does, with
  // no exponent, so a literal with one is an author's expression.
  if (!/^("(?:[^"\\]|\\.)*"|-?\d+(\.\d+)?)$/.test(lit)) return null;
  try {
    const v: unknown = JSON.parse(lit);
    // A number the browser cannot hold exactly stays an expression: read into
    // the builder it would be written back as a different one.
    if (typeof v === "number" && tooLarge(lit)) return null;
    return typeof v === "string" || typeof v === "number" ? { op: SYMBOL_OP[m[1]], value: v } : null;
  } catch {
    return null;
  }
}

// plainSpelling rewrites the spellings that cannot change what a comparison
// means into the one the server writes: spaces around it and its operator,
// brackets around all of it, and a number written another way (40, 40.0, 4e1).
// Anything else is left as it is, for shortForm to refuse.
const SPELLED = /^value\s*(==|!=|>=|<=|>|<)\s*(.+)$/s;
const NUMBER = /^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/;

function plainSpelling(expr: string): string {
  let e = expr.trim();
  while (e.startsWith("(") && e.endsWith(")") && balanced(e.slice(1, -1))) e = e.slice(1, -1).trim();
  const m = SPELLED.exec(e);
  if (!m) return expr;
  const [, op, lit] = m;
  if (!NUMBER.test(lit)) return `value ${op} ${lit}`;
  return tooLarge(lit) ? expr : `value ${op} ${plainDecimal(JSON.stringify(Number(lit)))}`;
}

// boxes is a comparison as the builder's op and value box hold it, null when
// they cannot say what it means: not a comparison, an op the lane does not
// offer, the other lane's kind of value, or a value the box would refuse
// (empty text, text with a space at an end).
function boxes(expr: string, lane: RuleLane): { op: RuleOp; value: string } | null {
  const plain = plainSpelling(expr);
  const sf = shortForm({ expr: plain });
  if (!sf || !OPS_BY_LANE[lane].includes(sf.op)) return null;
  const value = valueText(sf.value);
  // A property compares text (or true and false), never a number, and text
  // with an escape of its own stays as written.
  if (lane === "property" && (typeof sf.value !== "string" || !(plain.endsWith(` ${value}`) || plain.endsWith(` ${JSON.stringify(value)}`)))) return null;
  if (lane === "metric" && typeof sf.value !== "number") return null;
  return readValue(value, lane).error ? null : { op: sf.op, value };
}

// A comparison whose stored text is not the one the builder would write, with
// what the boxes showed for it.
export type Stored = { op: RuleOp; value: string; expr: string };

function storedAs(expr: string, lane: RuleLane): Stored | null {
  const b = boxes(expr, lane);
  return b && lowerShort(b.op, readValue(b.value, lane).value, lane) !== expr ? { ...b, expr } : null;
}

// asStoredText is a side's stored text while its boxes still say the same
// comparison, null once they say another: the builder's spelling is then used.
function asStoredText(stored: Stored | null, op: RuleOp, raw: string, lane: RuleLane): string | null {
  return stored && stored.op === op && readValue(raw, lane).value === readValue(stored.value, lane).value ? stored.expr : null;
}

// keptText is asStoredText while the rule still reads the key the text was
// stored for: another key's comparison is its own.
function keptText(d: Pick<RuleDraft, "sampleKey" | "loadedKey" | "lane">, stored: Stored | null, op: RuleOp, raw: string): string | null {
  return d.sampleKey === d.loadedKey ? asStoredText(stored, op, raw, d.lane) : null;
}

// writtenAs is the expression a side's boxes are saved as, inside its instance.
export function writtenAs(d: Pick<RuleDraft, "sampleKey" | "loadedKey" | "fireOp" | "fireValue" | "fireStored" | "clearOp" | "clearValue" | "clearStored" | "lane">, side: Side, dataType?: string): string | null {
  const [op, raw, stored] = side === "fire" ? [d.fireOp, d.fireValue, d.fireStored] : [d.clearOp, d.clearValue, d.clearStored];
  return keptText(d, stored, op, raw) ?? lowerShort(op, readValue(raw, d.lane).value, d.lane, dataType);
}

// criteriaErrorWords says where a rule's criteria failed to compile: "fire
// criteria, line 1, column 7", the position only when it has one.
export function criteriaErrorWords(e: NonNullable<EventRule["criteria_error"]>): string {
  const where = e.field === "clear_criteria" ? "clear criteria" : "fire criteria";
  return e.line ? `${where}, line ${e.line}, column ${e.column}` : where;
}

// criteriaPhrase is the value half of a criterion: "down", "anything but up",
// "above 40". A metric's unit rides after its number when the catalog names
// one; an expression with no short form reads as itself.
export function criteriaPhrase(c: RuleCriteria, lane: RuleLane, unit?: string): string {
  const sf = shortForm(c);
  if (!sf) return c.expr;
  const v = valueText(sf.value);
  if (lane === "property") return sf.op === "ne" ? `anything but ${v}` : v;
  const n = unit ? `${v} ${unit}` : v;
  switch (sf.op) {
    case "gt": return `above ${n}`;
    case "ge": return `at or above ${n}`;
    case "lt": return `below ${n}`;
    case "le": return `at or below ${n}`;
    case "ne": return `anything but ${n}`;
    default: return n;
  }
}

// fireWords: "reads down for 15s", or "reads above 40" when it fires at once.
export function fireWords(r: Pick<EventRule, "fire_criteria" | "fire_sustain" | "sample_lane">, unit?: string): string {
  const s = sustainWords(r.fire_sustain);
  return `reads ${criteriaPhrase(r.fire_criteria, r.sample_lane, unit)}${s ? ` for ${s}` : ""}`;
}

// clearWords: "clears on up", "clears on the opposite", either with "after 30s"
// when the clear holds a sustain of its own.
export function clearWords(r: Pick<EventRule, "clear_criteria" | "clear_sustain" | "sample_lane">, unit?: string): string {
  const s = sustainWords(r.clear_sustain);
  const what = r.clear_criteria ? criteriaPhrase(r.clear_criteria, r.sample_lane, unit) : "the opposite";
  return `clears on ${what}${s ? ` after ${s}` : ""}`;
}

// ---- the form draft --------------------------------------------------------

export type ClearMode = "opposite" | "custom";

export type RuleDraft = {
  name: string;
  label: string;
  description: string;
  sampleKey: string;
  lane: RuleLane;
  fireOp: RuleOp;
  fireValue: string;
  // fireExpr is a stored fire expression the builder cannot say (no short
  // form), kept as written; null when the builder's op and value are it.
  fireExpr: string | null;
  clearMode: ClearMode;
  clearOp: RuleOp;
  clearValue: string;
  clearExpr: string | null;
  // clearWhole marks a clear that is not about the fire side's instance
  // (#4449): clearExpr is then the whole stored text, never wrapped.
  clearWhole: boolean;
  // clearInside marks a clear shown without its instance wrapper that names
  // instance in the inner text too: the wrapper stays around what is typed.
  clearInside: boolean;
  // clearElsewhere marks a stored clear that named instances of its own, other
  // than fire's.
  clearElsewhere: boolean;
  // away holds the sides while the draft reads another key than the stored
  // rule's, to bring them back with it (see withLane).
  away: Away | null;
  // The stored text of a comparison the boxes hold but would spell another
  // way, sent in their place while they are unchanged.
  fireStored: Stored | null;
  clearStored: Stored | null;
  // The key the stored text was read for.
  loadedKey: string;
  // A side whose stored criteria do not compile (criteria_error): it opens as
  // an expression and is always sent, so a save repairs it or is judged anew.
  fireBroken: boolean;
  clearBroken: boolean;
  // The last expression on a side that the builder could not say, kept when
  // switching to the builder and restored when switching back.
  fireKept: string | null;
  clearKept: string | null;
  fireSustain: string;
  clearSustain: string;
  severity: string;
  fireEventType: string;
  clearEventType: string;
  message: string;
  enabled: boolean;
  // previewAt is where the preview evaluates the draft (#3329): a product's
  // components or one component, by uuid; null evaluates a saved rule where it
  // is bound and a new one on every component. It binds nothing.
  previewAt: PreviewPoint | null;
  // instance names the one value of the key the rule watches (an outlet, a
  // port; #2889, ADR-2877), "" for every instance. Its criteria are then
  // stored wrapped, `instance == "3" && (...)`, and the form holds the
  // comparison inside.
  instance: string;
};

// defaultSeverity is the most severe level that does NOT take its component
// out: a new rule degrades until its author decides it is an outage. Judged on
// the catalog's own rank and outage flag, never on a level's name.
export function defaultSeverity(levels: SeverityLevel[] | undefined): string {
  const sorted = [...(levels ?? [])].sort((a, b) => a.rank - b.rank);
  const degrading = sorted.filter((l) => !l.outage);
  return (degrading[degrading.length - 1] ?? sorted[0])?.name ?? "";
}

// The official generic event types a rule writes when it needs no semantic
// type of its own (#948): a new rule starts on them until the form offers the
// catalog (#951).
export const GENERIC_FIRE_EVENT_TYPE = "rule-fired";
export const GENERIC_CLEAR_EVENT_TYPE = "rule-cleared";

export function emptyDraft(severity = ""): RuleDraft {
  return {
    name: "", label: "", description: "", sampleKey: "", lane: "property",
    fireOp: "eq", fireValue: "", fireExpr: null, clearMode: "opposite", clearOp: "eq", clearValue: "", clearExpr: null, clearWhole: false, clearInside: false, clearElsewhere: false, away: null, fireStored: null, clearStored: null, loadedKey: "",
    fireBroken: false, clearBroken: false, fireKept: null, clearKept: null,
    fireSustain: "", clearSustain: "", severity, fireEventType: GENERIC_FIRE_EVENT_TYPE,
    clearEventType: GENERIC_CLEAR_EVENT_TYPE, message: "", enabled: true,
    previewAt: null, instance: "",
  };
}

// A point a preview evaluates at: a product (every component built from it) or
// one component, by uuid.
export type PreviewPoint = { kind: "product" | "component"; id: string };

// A criterion on one instance is stored as `instance == "N" && (<criterion>)`
// (the spelling the outlet migration, 20261129154749, writes). splitInstance
// reads that shape back into its instance and the criterion inside, null for
// any other expression; wrapInstance writes it.
const INSTANCE_WRAP = /^instance == ("(?:[^"\\]|\\.)*") && \((.*)\)$/s;

export function splitInstance(expr: string): { instance: string; inner: string } | null {
  const m = INSTANCE_WRAP.exec(expr);
  if (!m || !balanced(m[2])) return null;
  try {
    const instance: unknown = JSON.parse(m[1]);
    // Only the spelling wrapInstance writes, so wrapping it again is no change.
    return typeof instance === "string" && instance !== "" && wrapInstance(instance, m[2]) === expr ? { instance, inner: m[2] } : null;
  } catch {
    return null;
  }
}

// namesInstance is whether an expression reads instance, outside its quoted
// text: a criterion that does so says for itself which instances it is about.
const namesInstance = (expr: string): boolean => /\binstance\b/.test(expr.replace(/"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'/g, ""));

// balanced is whether an expression's parentheses close as they open outside
// its string literals, so `(a) || (b)` is not read as one wrapped `a) || (b`.
function balanced(expr: string): boolean {
  let depth = 0;
  for (let i = 0; i < expr.length; i++) {
    const c = expr[i];
    if (c === '"') {
      for (i++; i < expr.length && expr[i] !== '"'; i++) if (expr[i] === "\\") i++;
    } else if (c === "(") depth++;
    else if (c === ")" && --depth < 0) return false;
  }
  return depth === 0;
}

export function wrapInstance(instance: string, expr: string): string {
  return `instance == ${JSON.stringify(instance)} && (${expr})`;
}

export function draftFromRule(r: EventRule): RuleDraft {
  const fireBroken = r.criteria_error?.field === "fire_criteria";
  const clearBroken = r.criteria_error?.field === "clear_criteria";
  // A broken side opens as the expression it is stored as, whether or not
  // the builder could parse it: the builder would hide what is wrong.
  // A criterion on one instance opens as the instance and the criterion
  // inside it. A clear that is not about that same instance keeps its whole
  // text: taking or adding a wrapper would change what it says (#4449).
  const fireSplit = fireBroken ? null : splitInstance(r.fire_criteria.expr);
  const instance = fireSplit?.instance ?? "";
  const fireInner = fireSplit ? fireSplit.inner : r.fire_criteria.expr;
  // A broken clear is split too, so one on fire's instance still moves with it.
  const clearSplit = r.clear_criteria ? splitInstance(r.clear_criteria.expr) : null;
  const clearWhole = !!r.clear_criteria && ((clearSplit?.instance ?? "") !== instance || (!clearSplit && namesInstance(r.clear_criteria.expr)));
  const clearInner = clearSplit && !clearWhole ? clearSplit.inner : r.clear_criteria?.expr ?? "";
  const fire = fireBroken ? null : boxes(fireInner, r.sample_lane);
  const clear = r.clear_criteria && !clearBroken && !clearWhole ? boxes(clearInner, r.sample_lane) : null;
  return {
    name: r.name,
    label: r.label ?? "",
    description: r.description ?? "",
    sampleKey: r.sample_key,
    lane: r.sample_lane,
    fireOp: fire?.op ?? "eq",
    fireValue: fire?.value ?? "",
    // An empty expression is no expression: the builder owns it.
    fireExpr: fire ? null : fireInner || null,
    clearMode: r.clear_criteria ? "custom" : "opposite",
    clearOp: clear?.op ?? "eq",
    clearValue: clear?.value ?? "",
    clearExpr: r.clear_criteria && !clear ? clearInner || null : null,
    clearWhole,
    clearInside: !clearWhole && !!clearSplit && namesInstance(clearSplit.inner),
    clearElsewhere: clearWhole && (!!clearSplit || namesInstance(r.clear_criteria!.expr)),
    fireStored: fire ? storedAs(fireInner, r.sample_lane) : null,
    // Also for a clear that opens as an expression: the switch can show it.
    clearStored: r.clear_criteria && !clearBroken ? storedAs(clearInner, r.sample_lane) : null,
    loadedKey: r.sample_key,
    away: null,
    fireBroken,
    clearBroken,
    fireKept: null,
    clearKept: null,
    fireSustain: sustainWords(r.fire_sustain),
    clearSustain: sustainWords(r.clear_sustain),
    severity: r.severity ?? "",
    fireEventType: r.fire_event_type,
    clearEventType: r.clear_event_type ?? "",
    message: r.message ?? "",
    enabled: r.enabled,
    // A rule applies where it is bound (#3252): a stored rule's preview
    // evaluates it there until a point is picked.
    previewAt: null,
    instance,
  };
}

// SideFields is what the form shows for one side.
type SideFields = { op: RuleOp; value: string; expr: string | null; kept: string | null };

// Away is what the draft held when it left the stored rule's key: the instance,
// and for each side how it was (before), and how the form showed it on arriving at the key it is on now
// (left), null once changed by hand.
export type Away = { lane: RuleLane; instance: string; fire: { before: SideFields; left: SideFields | null }; clear: { before: SideFields; left: SideFields | null } };

const sideFields = (d: RuleDraft, side: Side): SideFields =>
  side === "fire"
    ? { op: d.fireOp, value: d.fireValue, expr: d.fireExpr, kept: d.fireKept }
    : { op: d.clearOp, value: d.clearValue, expr: d.clearExpr, kept: d.clearKept };

// unchanged is whether two views of a side say the same: a press of the
// expression switch, and the spelling it writes, change nothing.
function unchanged(a: SideFields, b: SideFields, lane: RuleLane): boolean {
  const said = (s: SideFields) => {
    const text = s.expr || s.kept;
    const c = text ? boxes(text, "metric") ?? boxes(text, "property") : s;
    // Text is compared exactly: "2.10" is not "2.1".
    return c ? `${c.op} ${lane === "metric" && DECIMAL.test(c.value) ? Number(c.value) : c.value}` : text;
  };
  // Boxes typed in over an expression they could not hold are a change too.
  const typed = b.kept !== null && (a.op !== b.op || a.value !== b.value);
  // On a yes or no key the switch writes a constant for a value that is neither,
  // which the boxes cannot read back.
  const written = lane === "property" && !a.expr && !a.kept ? lowerShort(a.op, a.value, lane, "bool") : null;
  return !typed && (said(a) === said(b) || (written !== null && (b.expr || b.kept) === written));
}

// withLane moves a draft to a new sample key's lane, pulling any op the new
// lane cannot evaluate back to eq (a metric's "above" means nothing to text).
// Another key's instances are its own, so a change of key names none. Coming
// back to the stored rule's key brings the instance back, and each side as it
// was left, unless that side was changed by hand on the way.
export function withLane(d: RuleDraft, sampleKey: string, lane: RuleLane): RuleDraft {
  const ok = OPS_BY_LANE[lane];
  const next: RuleDraft = {
    ...d,
    sampleKey,
    lane,
    instance: sampleKey === d.sampleKey ? d.instance : "",
    fireOp: ok.includes(d.fireOp) ? d.fireOp : "eq",
    clearOp: ok.includes(d.clearOp) ? d.clearOp : "eq",
  };
  if (sampleKey === d.sampleKey || !d.loadedKey) return next;
  const leaving = d.sampleKey === d.loadedKey;
  const trip = (side: Side) => {
    const was = leaving ? { before: sideFields(d, side), left: sideFields(d, side) } : d.away?.[side];
    const same = !!was?.left && unchanged(was.left, sideFields(d, side), d.lane);
    return was && { before: was.before, left: same ? sideFields(next, side) : null };
  };
  const fire = trip("fire");
  const clear = trip("clear");
  if (!fire || !clear) return next;
  const from = leaving ? d : d.away!;
  if (sampleKey !== d.loadedKey) return { ...next, away: { lane: from.lane, instance: from.instance, fire, clear } };
  const f = fire.left && fire.before;
  const c = clear.left && clear.before;
  return {
    ...next,
    instance: from.instance,
    away: null,
    ...(f ? { fireOp: f.op, fireValue: f.value, fireExpr: f.expr, fireKept: f.kept } : {}),
    ...(c ? { clearOp: c.op, clearValue: c.value, clearExpr: c.expr, clearKept: c.kept } : {}),
  };
}

// opWas is the comparison a side's boxes held on the stored rule's key, when
// the key being read cannot make it: the boxes then show another one.
export function opWas(d: Pick<RuleDraft, "away" | "lane" | "fireExpr" | "clearExpr">, side: Side): string | null {
  const before = d.away?.[side].before;
  const expr = side === "fire" ? d.fireExpr : d.clearExpr;
  if (!before || before.expr !== null || expr !== null || OPS_BY_LANE[d.lane].includes(before.op)) return null;
  return opLabel(before.op, d.away!.lane);
}

// A Go duration, as time.ParseDuration reads one: one or more number-unit
// pairs (30s, 5m, 1h30m, 1.5s). Blank is 0s.
const GO_DURATION = /^(\d+(\.\d+)?(ns|us|µs|ms|s|m|h))+$/;

export function readDuration(raw: string): string | null {
  const s = raw.trim();
  if (s === "" || s === "0") return null;
  return GO_DURATION.test(s) ? null : "A duration like 30s, 5m or 1h30m; blank holds for no time.";
}

// readValue types a criterion's value by lane: text for a property, a number
// for a metric. The error is the inline verdict; the value is what is sent.
// Nothing is trimmed: a property compares text exactly, so " down" would never
// match "down", and the form refuses edge spaces with a reason rather than
// sending something other than what was typed. A metric is a plain decimal
// (40, -2.5): Number() would also take hex, exponents and blanks, which read
// as something else to a person.
const DECIMAL = /^-?\d+(\.\d+)?$/;

export function readValue(raw: string, lane: RuleLane): { value?: string | number; error: string | null } {
  if (raw.trim() === "") return { error: `${lane === "metric" ? "A number" : "A value"} is required: the one to compare against.` };
  if (raw !== raw.trim()) return { error: "No leading or trailing spaces: the value is compared exactly as written." };
  if (lane === "property") return { value: raw, error: null };
  if (!DECIMAL.test(raw)) return { error: "A metric compares numbers; this is not one. Write a plain decimal, like 40 or -2.5." };
  if (tooLarge(raw)) return { error: TOO_LARGE };
  return { value: Number(raw), error: null };
}

export type DraftErrors = Partial<Record<"name" | "sampleKey" | "fireValue" | "clearValue" | "fireExpr" | "clearExpr" | "fireSustain" | "clearSustain" | "fireEventType", string>>;

// validateDraft is the form's one judgement, shared by create and edit.
// editing names the rule being edited: an edit may rename it (#977), and its
// name is judged only when it changed, by the shared entity name rule the
// server applies (names.ts), so a stored name stays saveable as it is. No
// severity is a choice, not a gap: "Informational (no alarm)" makes a rule that
// records its events and raises no alarm (#951). The fire event type is
// required; the clear one is optional.
export function validateDraft(d: RuleDraft, editing?: string): DraftErrors {
  const e: DraftErrors = {};
  const name = d.name.trim();
  if (!name) e.name = "A name is required.";
  else if (name !== editing && entityNameError(name)) e.name = entityNameError(name)!;
  if (!d.sampleKey) e.sampleKey = "Reads is required: choose a property or metric.";
  // The criteria are judged whether or not the key is chosen yet, so a submit
  // names every gap at once instead of one after another (#2432).
  const f = readValue(d.fireValue, d.lane);
  if (d.fireExpr !== null) {
    if (!d.fireExpr.trim()) e.fireExpr = "An expression is required: one that is true when the rule fires.";
  } else if (f.error) e.fireValue = f.error;
  if (d.clearMode === "custom" && d.clearExpr !== null) {
    if (!d.clearExpr.trim()) e.clearExpr = "An expression is required: one that is true when it clears.";
  } else if (d.clearMode === "custom") {
    const c = readValue(d.clearValue, d.lane);
    if (c.error) e.clearValue = c.error;
  }
  const fs = readDuration(d.fireSustain);
  if (fs) e.fireSustain = fs;
  const cs = readDuration(d.clearSustain);
  if (cs) e.clearSustain = cs;
  if (!d.fireEventType) e.fireEventType = "An event type is required: the one written when the rule fires.";
  return e;
}

const sustainOut = (s: string) => (s.trim() === "" || s.trim() === "0" ? "0s" : s.trim());

function criteria(op: RuleOp, raw: string, lane: RuleLane): RuleCriteriaInput {
  return { op, value: readValue(raw, lane).value };
}

// A side's criterion as sent: an expression as written, else the builder's
// short form, the server lowering it; on one instance, the expression or the
// comparison's lowering (dataType types a property's value, as the builder
// shows it) wrapped in the instance.
function sideOut(d: RuleDraft, expr: string | null, op: RuleOp, raw: string, stored: Stored | null, dataType?: string): RuleCriteriaInput {
  const written = expr ?? keptText(d, stored, op, raw);
  if (!d.instance) return written !== null ? { expr: written } : criteria(op, raw, d.lane);
  return { expr: wrapInstance(d.instance, written ?? lowerShort(op, readValue(raw, d.lane).value, d.lane, dataType) ?? "") };
}
const fireOut = (d: RuleDraft, dataType?: string) => sideOut(d, d.fireExpr, d.fireOp, d.fireValue, d.fireStored, dataType);
// wholeClear is the text of a clear sent unwrapped: an expression that names
// instance itself (not one shown inside its wrapper), or a clear that keeps its own instances, as its expression
// or what the builder's boxes are saved as. Null for a clear on fire's
// instance, for a comparison in the boxes about another key, and for one typed
// where the boxes could not hold a clear naming other instances: those are
// about the rule's instance.
const wholeClear = (d: Pick<RuleDraft, "clearWhole" | "clearInside" | "clearElsewhere" | "clearExpr" | "clearKept" | "clearStored" | "clearOp" | "clearValue" | "fireStored" | "fireOp" | "fireValue" | "lane" | "sampleKey" | "loadedKey">, dataType?: string): string | null => {
  // Another key's clear keeps no instances of its own, in either mode.
  const whole = d.clearWhole && d.sampleKey === d.loadedKey;
  if (d.clearExpr !== null) return whole || (!d.clearInside && namesInstance(d.clearExpr)) ? d.clearExpr : null;
  return whole && (!d.clearElsewhere || d.clearKept === null) ? writtenAs(d, "clear", dataType) : null;
};
const clearOut = (d: RuleDraft, dataType?: string): RuleCriteriaInput => {
  const whole = wholeClear(d, dataType);
  return whole !== null ? { expr: whole } : sideOut(d, d.clearExpr, d.clearOp, d.clearValue, d.clearStored, dataType);
};

// createBody: the POST a valid draft sends. Optional text is left off when blank;
// a clear criterion rides only when the author chose one (absent clears on the
// opposite).
export function createBody(d: RuleDraft, dataType?: string): CreateEventRule {
  const body: CreateEventRule = {
    name: d.name.trim(),
    sample_key: d.sampleKey,
    fire_criteria: fireOut(d, dataType),
    fire_sustain: sustainOut(d.fireSustain),
    clear_sustain: sustainOut(d.clearSustain),
    fire_event_type: d.fireEventType,
    enabled: d.enabled,
  };
  // No severity is an informational rule: it records its events, raises no alarm.
  if (d.severity) body.severity = d.severity;
  if (d.clearEventType) body.clear_event_type = d.clearEventType;
  if (d.label.trim()) body.label = d.label.trim();
  if (d.description.trim()) body.description = d.description.trim();
  if (d.message.trim()) body.message = d.message.trim();
  if (d.clearMode === "custom") body.clear_criteria = clearOut(d, dataType);
  return body;
}

const sustainSent = (s: string) => sustainWords(sustainOut(s));

// What a rule reads and both its criteria, as a write states them, and the
// draft's fields that make them: one field to a read and a save.
const CRITERIA_FIELDS: (keyof RuleDraft)[] = [
  "sampleKey", "loadedKey", "lane", "instance",
  "fireOp", "fireValue", "fireExpr", "fireStored", "fireKept", "fireBroken",
  "clearMode", "clearOp", "clearValue", "clearExpr", "clearWhole", "clearInside", "clearElsewhere", "away", "clearStored", "clearKept", "clearBroken",
];
const judged = (d: RuleDraft, dataType?: string) => ({
  sample_key: d.sampleKey,
  fire: fireOut(d, dataType),
  clear: d.clearMode === "custom" ? clearOut(d, dataType) : null,
});

// A criterion as the server stores it, a comparison as its expression, so
// looking at one as an expression is not a change. One with no value yet stays
// as it is.
const asStored = (c: RuleCriteriaInput | null, lane: RuleLane, dataType?: string) =>
  c && (c.expr ?? lowerShort(c.op as RuleOp, c.value as string | number | undefined, lane, dataType) ?? c);
const compared = (d: RuleDraft, dataType?: string) => {
  const j = judged(d, dataType);
  return { sample_key: j.sample_key, fire: asStored(j.fire, d.lane, dataType), clear: asStored(j.clear, d.lane, dataType) };
};

// ruleUnits is how a save makes the draft's fields (lib/follow_server).
export const ruleUnits = (dataType?: string): Units<RuleDraft> => [
  { keys: CRITERIA_FIELDS, sent: (d) => compared(d, dataType) },
  { keys: ["name"], sent: (d) => d.name.trim() },
  { keys: ["label"], sent: (d) => d.label.trim() },
  { keys: ["description"], sent: (d) => d.description.trim() },
  { keys: ["message"], sent: (d) => d.message.trim() },
  { keys: ["fireSustain"], sent: (d) => sustainSent(d.fireSustain) },
  { keys: ["clearSustain"], sent: (d) => sustainSent(d.clearSustain) },
  // Where the preview looks is never saved.
  { keys: ["previewAt"], sent: () => null },
];

// changedBody: the PATCH an edit sends, carrying only the fields that differ
// from their base (lib/follow_server); absent is unchanged on the server.
// Restating an unchanged field is not harmless: the server evaluates what it is
// sent. A save sends what the rule reads and its criteria together when one
// differs; a preview sends only the side that does. Choosing "the opposite" says so
// with clear_negates, since an absent clear_criteria changes nothing.
export function changedBody(d: RuleDraft, base: RuleDraft, dataType?: string, how: "save" | "preview" = "preview"): UpdateEventRule {
  const changed = new Set(changedKeys(base, d, ruleUnits(dataType)));
  const body: UpdateEventRule = {};
  if (changed.has("label")) body.label = d.label.trim();
  if (changed.has("description")) body.description = d.description.trim();
  if (changed.has("message")) body.message = d.message.trim();
  const now = judged(d, dataType);
  const is = compared(d, dataType);
  const was = compared(base, dataType);
  const rides = (k: keyof typeof now) => (how === "save" ? changed.has("sampleKey") : !untouched(was[k], is[k]));
  if (rides("sample_key")) body.sample_key = now.sample_key;
  // A side whose stored criteria do not compile always rides.
  if (rides("fire") || d.fireBroken) body.fire_criteria = now.fire;
  if (rides("clear") || (d.clearBroken && now.clear)) {
    if (now.clear) body.clear_criteria = now.clear;
    // Also when the base had no clear: see the test of a grouped save.
    else body.clear_negates = true;
  }
  if (changed.has("fireSustain")) body.fire_sustain = sustainOut(d.fireSustain);
  if (changed.has("clearSustain")) body.clear_sustain = sustainOut(d.clearSustain);
  if (changed.has("severity")) body.severity = d.severity;
  if (changed.has("fireEventType")) body.fire_event_type = d.fireEventType;
  if (changed.has("clearEventType")) body.clear_event_type = d.clearEventType;
  if (changed.has("enabled")) body.enabled = d.enabled;
  return body;
}

// updateBody is changedBody against a stored rule.
export const updateBody = (d: RuleDraft, was: EventRule, dataType?: string): UpdateEventRule => changedBody(d, draftFromRule(was), dataType);

// ---- criteria as expressions (#960) ------------------------------------------

const OP_SYMBOL: Record<RuleOp, string> = { eq: "==", ne: "!=", gt: ">", ge: ">=", lt: "<", le: "<=" };

// lowerShort is the expression the server stores a comparison as (rules.Lower
// in internal/rules): text JSON-quoted, a number made a float literal, a bool
// property's threshold that is neither true nor false the constant it always
// meant. The builder shows it beneath the comparison, so the short form
// teaches the language. Null when the comparison has no value yet.
export function lowerShort(op: RuleOp, value: string | number | undefined, lane: RuleLane, dataType?: string): string | null {
  if (value === undefined || value === "") return null;
  const sym = OP_SYMBOL[op];
  if (lane === "metric") {
    if (typeof value !== "number" || !Number.isFinite(value)) return null;
    const n = plainDecimal(JSON.stringify(value));
    return `value ${sym} ${n.includes(".") ? n : `${n}.0`}`;
  }
  const text = String(value);
  if (dataType === "bool") {
    if (text === "true" || text === "false") return `value ${sym} ${text}`;
    return op === "eq" ? "false" : "true";
  }
  return `value ${sym} ${JSON.stringify(text)}`;
}

type Side = "fire" | "clear";

// plainDecimal writes a JSON number as the server's lowering does (rules
// decimal(), after Postgres's jsonb numbers): a plain decimal, no exponent,
// keeping the input's scale less its exponent, no sign on zero.
export function plainDecimal(num: string): string {
  let sign = "";
  if (num.startsWith("-")) [sign, num] = ["-", num.slice(1)];
  let exp = 0;
  const e = num.search(/[eE]/);
  if (e >= 0) {
    exp = parseInt(num.slice(e + 1).replace(/^\+/, ""), 10);
    num = num.slice(0, e);
  }
  const [intPart, frac = ""] = num.split(".");
  const digits = intPart + frac;
  const point = intPart.length + exp;
  const scale = Math.max(0, frac.length - exp);
  let whole: string;
  let fraction = "";
  if (point <= 0) [whole, fraction] = ["0", "0".repeat(-point) + digits];
  else if (point >= digits.length) whole = digits + "0".repeat(point - digits.length);
  else [whole, fraction] = [digits.slice(0, point), digits.slice(point)];
  fraction = fraction.slice(0, scale);
  whole = whole.replace(/^0+/, "") || "0";
  if (/^0*$/.test(whole + fraction)) sign = "";
  return fraction ? `${sign}${whole}.${fraction}` : `${sign}${whole}`;
}

// toExpression switches one criterion to an expression: the one kept from a
// switch the builder could not say, else what its boxes are saved as (or
// empty when they have no value yet).
export function toExpression(d: RuleDraft, side: Side, dataType?: string): RuleDraft {
  const kept = side === "fire" ? d.fireKept : d.clearKept;
  const expr = kept ?? writtenAs(d, side, dataType) ?? "";
  if (side === "fire") return { ...d, fireExpr: expr, fireKept: null };
  return { ...d, clearExpr: expr, clearKept: null };
}

// toBuilder switches one criterion back to the comparison builder: the
// expression's own comparison when the boxes can say it; else the boxes as they
// were, and the expression is kept to come back on the next switch. The stored
// text is not touched: boxes that say what it says send it.
export function toBuilder(d: RuleDraft, side: Side): RuleDraft {
  const expr = side === "fire" ? d.fireExpr : d.clearExpr;
  const b = expr === null ? null : boxes(expr, d.lane);
  const kept = b || !expr ? null : expr;
  if (side === "fire") return { ...d, fireExpr: null, fireKept: kept, ...(b ? { fireOp: b.op, fireValue: b.value } : {}) };
  return { ...d, clearExpr: null, clearKept: kept, ...(b ? { clearOp: b.op, clearValue: b.value } : {}) };
}

// instancesApart says which instance each side of a draft is about, when the
// two differ (#4449), and null when they do not. A side that names instances
// its own way is null: its text is all there is to say.
export function instancesApart(
  d: Pick<RuleDraft, "instance" | "fireExpr" | "fireStored" | "fireOp" | "fireValue" | "clearMode" | "clearExpr" | "clearWhole" | "clearInside" | "clearElsewhere" | "clearKept" | "clearStored" | "clearOp" | "clearValue" | "lane" | "sampleKey" | "loadedKey">,
  noun = "instance",
): { fire: string | null; clear: string | null } | null {
  if (d.clearMode !== "custom") return null;
  const named = (expr: string) => splitInstance(expr)?.instance ?? (namesInstance(expr) ? null : "");
  const fire = d.instance || named(d.fireExpr ?? "");
  // A clear with no text of its own is wrapped in the rule's instance.
  const whole = wholeClear(d);
  const clear = whole !== null ? named(whole) : fire === null ? "" : d.instance;
  if (fire === clear) return null;
  const words = (instance: string | null) => (instance === null ? null : instance ? `About ${noun} ${instance}` : `About every ${noun}`);
  return { fire: words(fire), clear: words(clear) };
}

// previewBody is the draft as a candidate rule for POST /event-rules:preview,
// the request every rule kind's preview takes (#3329): the saved rule it
// edits (evaluated where it is bound when no point is picked), the point, and
// what it reads and its criteria. `saved` is the rule as the server has it now, and `base` what the
// form is compared with when it saves.
//
// A side the person changed is sent. A side they left alone is not, so the
// server reads the saved one, except when a save would write it
// over what the server has now: a save sends what the rule reads and both
// criteria together, so another person's unread change to the other side is
// replaced, and the preview says so by sending it too. A clear set back to the
// opposite rides as clear_negates, as the save sends it.
//
// The server reads a sent side as the rule's own, so an owner who overrides
// that side keeps its override, as it does after a save (#4458).
export function previewBody(d: RuleDraft, dataType?: string, saved?: EventRule, base?: RuleDraft): PreviewEventRule {
  const fire = fireOut(d, dataType);
  const clear = d.clearMode === "custom" ? clearOut(d, dataType) : undefined;
  const point = d.previewAt ? { [d.previewAt.kind]: d.previewAt.id } : {};
  if (!saved) return { ...point, sample_key: d.sampleKey, fire_criteria: fire, clear_criteria: clear };
  const now = draftFromRule(saved);
  const was = base ?? now;
  const save = changedBody(d, was, dataType, "save");
  const typed = changedBody(d, was, dataType);
  const differs = changedBody(d, now, dataType);
  const sends = (k: "fire_criteria" | "clear_criteria" | "clear_negates") => k in save && (k in typed || k in differs);
  return {
    name: saved.name,
    ...point,
    sample_key: "sample_key" in save ? d.sampleKey : saved.sample_key,
    ...(sends("fire_criteria") ? { fire_criteria: fire } : {}),
    ...(sends("clear_criteria") ? { clear_criteria: clear } : {}),
    ...(sends("clear_negates") ? { clear_negates: true } : {}),
  };
}

// conditionWords is the draft's fire condition as one phrase the preview and the
// form read back: "Temperature above 40 °C", "Endpoint reachable is down". A
// metric's unit rides after its number; an expression the builder cannot say is
// quoted as written.
export function conditionWords(d: Pick<RuleDraft, "lane" | "fireOp" | "fireValue" | "fireExpr"> & { instance?: string }, reads: string, unit?: string, noun = ""): string {
  if (d.instance) reads = `${reads} on ${noun || "instance"} ${d.instance}`;
  if (d.fireExpr !== null) return `${reads} where ${d.fireExpr}`;
  if (d.lane === "property") return `${reads} ${d.fireOp === "ne" ? "is anything but" : "is"} ${d.fireValue}`;
  const n = unit ? `${d.fireValue} ${unit}` : d.fireValue;
  return `${reads} ${{ eq: "equals", ne: "does not equal", gt: "above", ge: "at or above", lt: "below", le: "at or below" }[d.fireOp]} ${n}`;
}
