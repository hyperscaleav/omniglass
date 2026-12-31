import type { PreviewEventRuleOutputBody, PreviewSystemEventRuleOutputBody } from "../api/api.gen";
import type { CalcPreview } from "./calc_rules";
import { hiddenWords } from "./calc_rules";
import { sustainWords } from "./event_rules";
import { fmtCount } from "./format";
import { fillOutcome, readingParts } from "./standard_rules";

// What a rule preview says (#2432, #3329): every rule kind's preview answers
// in one shape, owner rows under one envelope (evaluated of total, the cap,
// truncated), and the console renders that one shape (components/RulePreview).
// Each kind's answer is read into it here, by a pure function: an event rule's
// transitions over the last day, a system event rule's fills as the systems read
// now, a calc rule's value on each owner.

// The hue a row or a line reads in: fire and clear an event's transitions, write a
// calc's changed value, warn what could not evaluate, quiet nothing happening.
export type PreviewTone = "fire" | "clear" | "hold" | "write" | "warn" | "quiet";

// A line under an owner: a transition, a series in force, a fill, a note; badge is
// its short verdict and at when it happened, both optional.
// stacked puts a long text under its badge rather than beside it. family names
// a note many rows can share: liftShared says those once, under the totals.
// parts are the line's readings, each kept whole, so a long line wraps
// between them, never inside one.
export type PreviewLine = { text: string; badge?: string; tone?: PreviewTone; at?: string; stacked?: boolean; family?: NoteFamily; parts?: string[] };

// The notes a preview can say once for every row that carries one, each with
// the line that says it for n of them.
export type NoteFamily = "unknown-start";
const FAMILY_WORDS: Record<NoteFamily, (n: number) => string> = {
  "unknown-start": (n) => `${n} series had no sample before the window, so their first reading set their state.`,
};

export type PreviewOwner = {
  owner: string;
  href: string;
  // What the rule would do there, in a few words, and its hue.
  outcome: string;
  tone: PreviewTone;
  // Whether a binding reaches it, when the kind says ("bound here").
  note?: string;
  // Why it could not evaluate there.
  error?: string;
  // Where it sits, when the caller knows.
  where?: string;
  // A cap stopped the preview partway through the owner.
  partial?: boolean;
  lines: PreviewLine[];
};

export type PreviewAnswer = {
  // One line on what was evaluated, or why nothing was.
  summary: string;
  // The cap's effect; null when it did not bite.
  cap: string | null;
  // What the preview could not apply that the draft asked for.
  notes: string[];
  // The notes many rows share, each said once under the totals; a row
  // carries only the notes particular to it.
  shared: string[];
  owners: PreviewOwner[];
};

// liftShared takes a note family off every row when more than one row
// carries it, and says it once instead; a family on one row stays there.
export function liftShared(owners: PreviewOwner[]): { owners: PreviewOwner[]; shared: string[] } {
  const shared: string[] = [];
  let out = owners;
  for (const family of Object.keys(FAMILY_WORDS) as NoteFamily[]) {
    const carrying = out.filter((o) => o.lines.some((l) => l.family === family));
    if (carrying.length < 2) continue;
    const n = carrying.reduce((sum, o) => sum + o.lines.filter((l) => l.family === family).length, 0);
    shared.push(FAMILY_WORDS[family](n));
    out = out.map((o) => ({ ...o, lines: o.lines.filter((l) => l.family !== family) }));
  }
  return { owners: out, shared };
}

// PREVIEW_WINDOW is how far back an event rule's preview reads: the last day.
export const PREVIEW_WINDOW = "24h";

// windowWords: "24h0m0s" is 24h, as the rest of the console says a Go duration.
export function windowWords(w: string | undefined): string {
  return w ? sustainWords(w) || w : "the window";
}

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
const times = (n: number) => (n === 1 ? "once" : `${n} times`);

function capWords(r: { truncated: boolean; owners_judged: number; owners_total: number; owner_cap: number }, noun: string, also = ""): string | null {
  return r.truncated
    ? `Evaluated ${r.owners_judged} of ${plural(r.owners_total, noun)}: the rest are past the preview's cap of ${fmtCount(r.owner_cap)} ${noun}s${also}.`
    : null;
}

export type EventPreviewContext = {
  // The metric or property the rule reads, as the operator sees it.
  reads: string;
  // The sustains as typed ("30s"); blank or zero says nothing.
  fireSustain?: string;
  clearSustain?: string;
  // Where a component sits, when the caller knows.
  where?: (componentId: string) => string;
  // Whether the reader may read every component and system, so an empty answer
  // may speak for all of them (#4137).
  all: boolean;
};

// sustainNote: the server evaluates each sample alone and never applies a
// sustain, so a sustain the operator typed is named as not applied rather than
// left to contradict the form.
function sustainNote(c: EventPreviewContext): string[] {
  const fs = sustainWords(c.fireSustain);
  const cs = sustainWords(c.clearSustain);
  if (!fs && !cs) return [];
  const held = [fs && `hold for at least ${fs} before firing`, cs && `hold for at least ${cs} before clearing`].filter(Boolean).join(" and ");
  const worth = fs ? `a reading that passed within ${fs} would still show here as a firing` : `a reading that came back within ${cs} would still show here as a clearing`;
  return [`You asked for it to ${held}. The preview cannot apply that: it evaluates each sample alone, so ${worth}. Read the counts as the most it would have done.`];
}

// fromEventPreview reads POST /event-rules:preview: each component, what the
// rule would have done there over the last day, its transitions and the series it
// would hold in force now.
export function fromEventPreview(r: PreviewEventRuleOutputBody, c: EventPreviewContext): PreviewAnswer {
  const series = (instance?: string) => (instance ? `${c.reads} ${instance}` : c.reads);
  const owners = (r.owners ?? []).map((o): PreviewOwner => {
    const transitions = o.transitions ?? [];
    const inForce = o.in_force ?? [];
    const fires = transitions.filter((e) => e.kind === "fire").length;
    const clears = transitions.length - fires;
    let outcome: string;
    if (fires > 0) outcome = [`would have fired ${times(fires)}`, clears > 0 && `cleared ${times(clears)}`, inForce.length > 0 && "in force now"].filter(Boolean).join(", ");
    else if (inForce.length > 0) outcome = "in force since before the window";
    else outcome = "would not have fired";
    const lines: PreviewLine[] = [
      ...inForce.map((s): PreviewLine => (s.since
        ? { badge: "in force", tone: "fire", text: series(s.instance), at: s.since }
        : { badge: "in force", tone: "fire", text: `${series(s.instance)}, since before the window` })),
      ...transitions.map((e): PreviewLine => ({ badge: e.kind, tone: e.kind === "fire" ? "fire" : "clear", text: series(e.instance), at: e.at })),
      ...(o.state_unknown ?? []).map((s): PreviewLine => ({ tone: "quiet", family: "unknown-start", text: `${series(s.instance)} started unknown: no sample in the week before the window, so its first reading set its state and counted no firing` })),
    ];
    return {
      owner: o.owner, href: `/components/${o.owner_id}`, outcome, tone: fires > 0 || inForce.length > 0 ? "fire" : "quiet",
      where: c.where?.(o.owner_id) || undefined, partial: !o.evaluated || undefined, lines,
    };
  });
  const active = owners.filter((o) => o.tone === "fire").length;
  // The summary counts the rows where it would act, so the quiet outcome many
  // rows share is not badged on each of them.
  if (owners.length - active > 1) for (const o of owners) if (o.tone === "quiet") o.outcome = "";
  const lifted = liftShared(owners);
  return {
    summary: r.owners_total === 0
      ? `No component ${c.all ? "" : "you can see that "}it reaches holds ${c.reads}, so there is nothing to evaluate it against.`
      : `Evaluated ${plural(r.owners_total, "component")} over the last ${PREVIEW_WINDOW}: ${active === 0 ? "it would not have fired on any" : `it would have fired or be in force on ${active}`}.`,
    cap: capWords(r, "component", " or the samples it reads"),
    notes: sustainNote(c),
    shared: lifted.shared,
    owners: activeFirst(lifted.owners),
  };
}

// activeFirst puts the owners where the rule would act (or could not
// evaluate) before the quiet ones, each group in the server's order.
const RANK: Record<PreviewTone, number> = { fire: 0, clear: 1, write: 1, warn: 2, hold: 3, quiet: 4 };
function activeFirst(owners: PreviewOwner[]): PreviewOwner[] {
  return owners.map((o, i) => [o, i] as const).sort((a, b) => RANK[a[0].tone] - RANK[b[0].tone] || a[1] - b[1]).map(([o]) => o);
}

const VERDICT_TONE: Record<string, PreviewTone> = { fire: "fire", clear: "clear", hold: "hold" };
const UNBOUND = "not bound here: the rule's own fields";

// fromSystemEventPreview reads POST /system-event-rules:preview: each system,
// whether a binding reaches it, and for each way its slots are filled what
// each member reports and whether the rule would fire, clear or hold.
export function fromSystemEventPreview(r: PreviewSystemEventRuleOutputBody, c: { atPoint: boolean; all: boolean }): PreviewAnswer {
  const owners = (r.owners ?? []).map((o): PreviewOwner => {
    const fills = o.fills ?? [];
    const lines = fills.map((b): PreviewLine => {
      const slots = b.slots ?? [];
      // With more than one slot, each reading names the slot it is on.
      const parts = slots.flatMap((s) => readingParts(s).map((w) => (slots.length > 1 ? `${s.slot}.${w}` : w)));
      return {
        badge: fillOutcome(b),
        tone: b.error ? "warn" : b.applies ? VERDICT_TONE[b.would] ?? "quiet" : "quiet",
        stacked: true,
        text: slots.map((s) => `${s.slot}: ${s.system || s.component || "no member in reach"}`).join("; "),
        ...(parts.length > 0 ? { parts } : {}),
      };
    });
    const applying = fills.filter((b) => b.applies && !b.error);
    const would = applying.some((b) => b.would === "fire") ? "fire" : applying.some((b) => b.would === "clear") ? "clear" : applying.length > 0 ? "hold" : "";
    // One fill says what the row's outcome already says: its badge goes.
    if (lines.length === 1 && lines[0].badge === `would ${would}`) delete lines[0].badge;
    return {
      owner: o.owner, href: `/systems/${o.owner_id}`,
      note: o.bound ? "bound here" : UNBOUND,
      error: o.error,
      outcome: o.error ? "does not evaluate here" : would ? `would ${would}` : "not applicable",
      tone: o.error ? "warn" : VERDICT_TONE[would] ?? "quiet",
      lines,
    };
  });
  // Whether a binding reaches each row is said once when every row agrees;
  // among bound rows only an unbound one says so.
  const bound = owners.filter((o) => o.note === "bound here").length;
  let shared: string[] = [];
  if (owners.length > 1 && (bound === owners.length || bound === 0)) {
    shared = [bound === 0 ? "Bound on none of them: each reads the rule's own fields." : "Bound on each system shown."];
    for (const o of owners) delete o.note;
  } else if (owners.length > 1) {
    for (const o of owners) if (o.note === "bound here") delete o.note;
  }
  return {
    summary: r.owners_total === 0
      ? c.atPoint ? "No system there you can read is built to a standard." : `It is bound nowhere you can read${c.all ? ", so it evaluates nothing" : ""}. Pick a standard or system to preview it there.`
      : `Evaluated ${plural(r.owners_total, "system")} as they read now.`,
    cap: capWords(r, "system"),
    notes: [],
    shared,
    owners: activeFirst(owners),
  };
}

// The most skipped members a calc row names; the rest are counted.
const SKIPPED_NAMES = 4;

function valueText(v: unknown): string {
  return v === undefined || v === null ? "" : typeof v === "string" ? v : JSON.stringify(v);
}

// fromCalcPreview reads POST /calc-rules:preview (or the system tier's): the
// value the rule would write on each owner, whether that differs from what it
// holds, and what it found no value of or skipped.
// whereBound says the saved rule was asked about where it is bound (no point):
// reaching nothing then means it is bound nowhere the caller reads.
export function fromCalcPreview(r: CalcPreview, kind: "component" | "system", all: boolean, whereBound = false): PreviewAnswer {
  const owners = r.owners.map((o): PreviewOwner => {
    const has = o.value !== undefined && o.value !== null;
    const lines: PreviewLine[] = [];
    if (has && o.differs && o.current !== undefined && o.current !== null) lines.push({ text: `now ${valueText(o.current)}` });
    if (o.skipped.length + o.skipped_hidden > 0) {
      // A few named, the rest counted, as the rule's State rows say them;
      // each its own part, so a long list wraps between names.
      const more = o.skipped.length - SKIPPED_NAMES;
      const parts = [
        ...o.skipped.slice(0, SKIPPED_NAMES).map((m) => m.component),
        ...(more > 0 ? [`and ${more} more`] : []),
        ...(o.skipped_hidden > 0 ? [hiddenWords(o.skipped_hidden, "member")] : []),
      ];
      lines.push({ tone: "quiet", text: "skipped", parts });
    }
    return {
      owner: o.owner, href: `/${kind === "system" ? "systems" : "components"}/${o.owner_id}`,
      outcome: has ? (o.differs ? `would write ${valueText(o.value)}` : `unchanged at ${valueText(o.value)}`)
        : o.no_members ? "no members: writes nothing" : o.error ? o.error : `no value of ${o.missing.join(", ")}`,
      tone: has ? (o.differs ? "write" : "quiet") : "warn",
      lines,
    };
  });
  return {
    summary: r.owners_total === 0
      ? whereBound
        ? `It is bound nowhere you can read${all ? ", so it computes nothing" : ""}. Pick ${kind === "system" ? "a standard or system" : "a product or component"} to preview it there.`
        : `It reaches no ${kind} you can read.`
      : `Computed on ${plural(r.owners_total, kind)} as they read now.`,
    cap: capWords(r, kind),
    notes: [],
    shared: [],
    owners,
  };
}

// What of a saved rule a preview's answer is about. A new label or description
// leaves an answer right, so it is not here (#4459).
const EVALUATED = ["sample_key", "fire_criteria", "clear_criteria", "fire_sustain", "clear_sustain", "severity"] as const;
export const evaluatedAs = (rule: object): string => JSON.stringify(EVALUATED.map((k) => (rule as Record<string, unknown>)[k]));
