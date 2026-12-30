import { createMemo } from "solid-js";
import type { CatalogNameRef } from "./catalog_key";
import { query } from "@solidjs/router";
import { api } from "../api/client";
import { useRead } from "./read";
import type { CreateSeverityLevelInputBody, SeverityLevelBody, UpdateSeverityLevelInputBody } from "../api/api.gen";
import { entityLabel } from "./entities";
import { entityNameError } from "./names";
import { TOO_LARGE, tooLarge } from "./whole_number";

// The severity catalog (#917): how bad an alarm is, as a list of named levels the
// server owns rather than a fixed set the console hardcodes. Each level carries a
// rank (higher is worse), a color token, and the health effect it declares (#2558):
// none, degraded or outage, what an open alarm at it does to its own component. Every console surface that colors, orders or explains
// a severity reads it through this file, so an operator-defined level ("major",
// orange, between average and high) renders, sorts and gates exactly like a
// shipped one with no console change.
//
// The pure core (severityScale, compareSeverity, severityBadge) takes the level
// list as an argument, so the alarm sorters stay unit-testable; the hook is the
// one place that reads it off the wire.

export type SeverityLevel = SeverityLevelBody;
export type SeverityColor = SeverityLevel["color"];
export type HealthEffect = SeverityLevel["health_effect"];

// The three declared effects, mildest first: the order the form's picker offers.
export const HEALTH_EFFECTS: HealthEffect[] = ["none", "degraded", "outage"];

// effectOf reads a level's declared effect. The deprecated outage flag stands in
// only for a payload from a server that predates the declaration.
export function effectOf(l: Pick<SeverityLevel, "health_effect" | "outage">): HealthEffect {
  return l.health_effect ?? (l.outage ? "outage" : "degraded");
}

// deriveEffect mirrors the server's default for a custom level created without
// one (below warning none, below high degraded, else outage), so the form can
// preselect what the server would.
export function deriveEffect(rank: number): HealthEffect {
  return rank < 20 ? "none" : rank < 40 ? "degraded" : "outage";
}

export async function listSeverityLevels(): Promise<SeverityLevel[]> {
  const { data, error } = await api.GET("/severity-levels");
  if (error) throw error;
  return (data?.severity_levels ?? []) as SeverityLevel[];
}

export const severityLevelsQuery = query(listSeverityLevels, "severity-levels");

// One color token -> badge class map, honoring the design system's status pills:
// grey is the app's neutral chip (badge-ghost, per the status-pill recipe), the daisyUI
// semantics carry the hues they have, and the two hues daisyUI has no slot for
// (orange and dark red) wear the domain variants app.css defines for them.
export const SEVERITY_BADGE: Record<SeverityColor, string> = {
  gray: "badge-ghost",
  blue: "badge-soft badge-info",
  green: "badge-soft badge-success",
  yellow: "badge-soft badge-warning",
  orange: "badge-average",
  red: "badge-soft badge-error",
  darkred: "badge-disaster",
};

// The look for a name the catalog does not (yet) know: while the levels load, or
// for a level deleted since the alarm was raised. The raw name in a neutral chip,
// never a throw and never a guessed hue.
const NEUTRAL = "badge-ghost";

export type SeverityLook = {
  name: string;
  label: string;
  badge: string;
  // null when the catalog does not know the name.
  rank: number | null;
  outage: boolean;
  // What an open alarm at the level does to its component; "degraded" for a name
  // the catalog does not know (an unknown alarm is never silently harmless).
  effect: HealthEffect;
  known: boolean;
};

export function severityBadge(color: string | undefined): string {
  return (color && SEVERITY_BADGE[color as SeverityColor]) || NEUTRAL;
}

export type SeverityScale = {
  // Least to most severe, the catalog's own order.
  levels: SeverityLevel[];
  look: (name: string) => SeverityLook;
  // Higher is worse; -Infinity for an unknown name, so it sorts last.
  rank: (name: string) => number;
  outage: (name: string) => boolean;
  effect: (name: string) => HealthEffect;
};

export function severityScale(levels?: SeverityLevel[] | null): SeverityScale {
  const sorted = [...(levels ?? [])].sort((a, b) => a.rank - b.rank);
  const byName = new Map(sorted.map((l) => [l.name, l]));
  const look = (name: string): SeverityLook => {
    const l = byName.get(name);
    if (!l) return { name, label: name, badge: NEUTRAL, rank: null, outage: false, effect: "degraded", known: false };
    const effect = effectOf(l);
    return { name, label: entityLabel(l), badge: severityBadge(l.color), rank: l.rank, outage: effect === "outage", effect, known: true };
  };
  return {
    levels: sorted,
    look,
    rank: (name) => byName.get(name)?.rank ?? -Infinity,
    outage: (name) => (byName.has(name) ? effectOf(byName.get(name)!) === "outage" : false),
    effect: (name) => (byName.has(name) ? effectOf(byName.get(name)!) : "degraded"),
  };
}

// compareSeverity orders two level names worst first; unknown names sort after
// every known one and tie among themselves.
export function compareSeverity(levels?: SeverityLevel[] | null): (a: string, b: string) => number {
  const s = severityScale(levels);
  return (a, b) => {
    const ra = s.rank(a);
    const rb = s.rank(b);
    if (ra === rb) return 0;
    return ra < rb ? 1 : -1;
  };
}

// useSeverity reads the catalog once per session-ish (levels change rarely and
// only by an admin) and hands back the scale. Before the read lands the scale is
// empty, so every name falls back to the neutral look.
export function useSeverity(): () => SeverityScale {
  const q = useRead(severityLevelsQuery, undefined, { refetchOnFocus: false });
  return createMemo(() => severityScale(q.data));
}

// ---- authoring (#930) ---------------------------------------------------------
//
// An operator level is created, renamed, relabelled, recolored, re-ranked and
// deleted from the console as from the CLI; official levels stay read-only. The
// server judges every write (a name or rank taken is a 409, a level an alarm or
// rule names cannot be deleted); the draft below is checked here first, so the
// form can say why before it sends.

export type CreateSeverityLevel = CreateSeverityLevelInputBody;
export type UpdateSeverityLevel = UpdateSeverityLevelInputBody;

// The palette, mildest hue first: the order the color picker offers.
export const SEVERITY_COLORS: SeverityColor[] = ["gray", "blue", "green", "yellow", "orange", "red", "darkred"];

export async function createSeverityLevel(body: CreateSeverityLevel): Promise<SeverityLevel> {
  const { data, error } = await api.POST("/severity-levels", { body });
  if (error) throw error;
  return data as SeverityLevel;
}

export async function updateSeverityLevel(ref: CatalogNameRef, body: UpdateSeverityLevel): Promise<SeverityLevel> {
  const { data, error } = await api.PATCH("/severity-levels/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
  return data as SeverityLevel;
}

export async function deleteSeverityLevel(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/severity-levels/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

export type LevelDraft = { name: string; label: string; color: SeverityColor | ""; rank: string; effect: HealthEffect };
export type LevelErrors = Partial<Record<"name" | "color" | "rank", string>>;

export function emptyLevelDraft(): LevelDraft {
  return { name: "", label: "", color: "", rank: "", effect: "degraded" };
}

export function draftFromLevel(l: SeverityLevel): LevelDraft {
  return { name: l.name, label: l.label ?? "", color: l.color, rank: String(l.rank), effect: effectOf(l) };
}

const WHOLE = /^\d+$/;

// readRank reads the rank field: a whole number above zero, or null.
export function readRank(raw: string): number | null {
  const t = raw.trim();
  if (!WHOLE.test(t)) return null;
  const n = Number(t);
  return n > 0 && Number.isSafeInteger(n) ? n : null;
}

// The other levels: every level but the one being edited.
const others = (levels: SeverityLevel[], editing?: string) => levels.filter((l) => l.name !== editing);

// validateLevelDraft is the form's one judgement, on create and edit alike
// (editing names the level being edited, which may keep its own name and rank).
export function validateLevelDraft(d: LevelDraft, levels: SeverityLevel[], editing?: string): LevelErrors {
  const e: LevelErrors = {};
  const rest = others(levels, editing);
  const name = d.name.trim();
  // On edit an unchanged name is the stored one: the server judges only a new name.
  if (!name) e.name = "A name for the level.";
  else if (name !== editing && entityNameError(name)) e.name = entityNameError(name)!;
  else if (rest.some((l) => l.name === name)) e.name = `A level is already named ${name}.`;
  if (!d.color) e.color = "The hue its alarms wear.";
  const rank = readRank(d.rank);
  if (d.rank.trim() === "") e.rank = "Its position among the levels.";
  else if (tooLarge(d.rank)) e.rank = TOO_LARGE;
  else if (rank === null) e.rank = "A whole number above zero.";
  else {
    const taken = rest.find((l) => l.rank === rank);
    if (taken) e.rank = `${entityLabel(taken)} already holds rank ${rank}; each level has its own.`;
  }
  return e;
}

// rankPlace says where a rank sits among the other levels, the sentence the
// form teaches the gap with: between two, above the worst, or below the mildest.
export function rankPlace(rank: number, levels: SeverityLevel[], editing?: string): string {
  const rest = [...others(levels, editing)].sort((a, b) => a.rank - b.rank);
  const below = [...rest].reverse().find((l) => l.rank < rank);
  const above = rest.find((l) => l.rank > rank);
  const at = (l: SeverityLevel) => `${entityLabel(l)} (${l.rank})`;
  if (below && above) return `Between ${at(below)} and ${at(above)}.`;
  if (below) return `Above ${at(below)}, the worst level.`;
  if (above) return `Below ${at(above)}, the mildest level.`;
  return "The only level.";
}

// levelCreateBody is the POST a valid draft sends; a blank label is left off.
export function levelCreateBody(d: LevelDraft): CreateSeverityLevel {
  const body: CreateSeverityLevel = { name: d.name.trim(), color: d.color, rank: readRank(d.rank) ?? 0, health_effect: d.effect };
  if (d.label.trim()) body.label = d.label.trim();
  return body;
}

// levelUpdateBody is the PATCH an edit sends: only what changed (absent is
// unchanged on the server), so a relabel never re-ranks.
export function levelUpdateBody(d: LevelDraft, l: SeverityLevel): UpdateSeverityLevel {
  const body: UpdateSeverityLevel = {};
  if (d.name.trim() !== l.name) body.name = d.name.trim();
  if (d.label.trim() !== (l.label ?? "")) body.label = d.label.trim();
  if (d.color && d.color !== l.color) body.color = d.color;
  const rank = readRank(d.rank);
  if (rank !== null && rank !== l.rank) body.rank = rank;
  if (d.effect !== effectOf(l)) body.health_effect = d.effect;
  return body;
}
