import { api } from "../api/client";
import type { RelationshipBody, UpstreamComponentBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";
import type { FreshnessState } from "../components/Freshness";

// The relationships a component or a system is in (#3632, #3633, Epic #3624):
// thin typed wrappers over the generated client, and the pure code that turns
// them into the rows of the one Relationships panel.
//
// A relationship joins an upstream (a component that manages or schedules) to
// a downstream (what is managed or scheduled), on one of the upstream's
// records. The card reads each one from this page's side, in the type's own
// words: a "managed by" badge on the codec's row for UCC Platform, a "manages"
// badge on the platform's row for the codec.

export type Relationship = RelationshipBody;
export type SubjectKind = "component" | "system";

// What the card shows: the types that place a record on a system or a
// component. A later phase's types belong to the Dependencies panel until
// phase 2 merges the two, so a row of another type is left out here.
const PANEL_TYPES = new Set(["manages", "schedules"]);

// The types whose relationship carries data: a managing component reports
// values, events and log lines through it, under an ID it knows the thing by.
// A type outside this set (power, connection, host, signal) only joins two
// things, so its row has no "what it reports" to open and no ID to show.
const DATA_TYPES = new Set(["manages", "schedules"]);
export const carriesData = (r: Relationship) => DATA_TYPES.has(r.type);

// A relationship whose other end the caller cannot read is not in the list at
// all: the server leaves it out and says nothing of it, not even a count.
export type SubjectRelationships = {
  relationships: Relationship[];
};

export const subjectRelationshipsQuery = query(listSubjectRelationships, "subject-relationships");

export async function listSubjectRelationships(kind: SubjectKind, id: string): Promise<SubjectRelationships> {
  if (kind === "system") {
    const { data, error } = await api.GET("/systems/{name}/relationships", { params: { path: { name: id } } });
    if (error) throw error;
    return { relationships: (data?.relationships ?? []).filter((r) => PANEL_TYPES.has(r.type)) };
  }
  const { data, error } = await api.GET("/components/{name}/relationships", { params: { path: { name: id } } });
  if (error) throw error;
  return { relationships: (data?.relationships ?? []).filter((r) => PANEL_TYPES.has(r.type)) };
}

// carried is what comes through a row's relationships, in a person's words,
// from what the server says each passes on (comes_through): "Values and
// commands" for a manages row, "Values" for a schedules row. Empty for a type
// that passes on neither.
export function carried(rels: Relationship[]): string {
  const all = new Set(rels.flatMap((r) => r.comes_through ?? []));
  const words = (["values", "commands"] as const).filter((w) => all.has(w)).join(" and ");
  return words ? words[0]!.toUpperCase() + words.slice(1) : "";
}

// What a value, an event or a log line says about the component it came
// through: the API names it under managed_by or scheduled_by, by the
// relationship it came through, and never both.
export type UpstreamRefs = { managed_by?: UpstreamComponentBody | null; scheduled_by?: UpstreamComponentBody | null };
export type Upstream = { verb: "managed by" | "scheduled by"; by: UpstreamComponentBody };

// upstreamOf is that component with the words for it, or undefined for
// something its owner reported itself.
export function upstreamOf(x: UpstreamRefs | null | undefined): Upstream | undefined {
  if (x?.managed_by) return { verb: "managed by", by: x.managed_by };
  if (x?.scheduled_by) return { verb: "scheduled by", by: x.scheduled_by };
  return undefined;
}

// The other end's own page.
export const endHref = (kind: string, id: string) => (kind === "system" ? `/systems/${id}` : `/components/${id}`);

// The same page where it lists what it is linked to (#4036): a component's
// Relationships tab. A link that is there because of a relationship or a
// dependency opens it, so its reader lands on the other side of that one.
export const RELATIONSHIPS_TAB = "relationships";
export const relationshipsHref = (kind: string, id: string) => (kind === "system" ? endHref(kind, id) : `${endHref(kind, id)}?tab=${RELATIONSHIPS_TAB}`);

// managedCounts is how many systems and components a component manages or
// schedules, each counted once however many records it is known by.
export function managedCounts(rels: Relationship[] | undefined, componentId: string): { systems: number; components: number } {
  const ends = (rels ?? []).filter((r) => PANEL_TYPES.has(r.type) && r.upstream_id === componentId);
  const count = (kind: string) => new Set(ends.filter((r) => r.downstream_kind === kind).map((r) => r.downstream_id)).size;
  return { systems: count("system"), components: count("component") };
}

// A PanelRow is one relationship seen from this page.
export type PanelRow = {
  rel: Relationship;
  // downstream: this page is what is managed or scheduled (the verb is
  // "managed by"). upstream: this page is the managing component ("manages").
  side: "downstream" | "upstream";
  verb: string;
  other: { kind: string; id: string; name: string; label?: string };
  // The record the relationship is on: the ID the managing component knows
  // the thing by. Empty for a type that carries no data.
  instance: string;
};

// A type that carries data is always on the managing component's own ID for
// the thing; one that carries none has no ID.
const instanceOf = (r: Relationship) => (carriesData(r) ? (r.value ?? r.upstream_instance ?? "") : "");

export function panelRow(r: Relationship, kind: SubjectKind, subjectId: string): PanelRow {
  // A system is never an upstream, so it is always the downstream.
  const down = kind === "system" || r.downstream_id === subjectId;
  return down
    ? {
        rel: r,
        side: "downstream",
        verb: r.downstream_verb,
        other: { kind: r.upstream_kind, id: r.upstream_id, name: r.upstream, label: r.upstream_label },
        instance: instanceOf(r),
      }
    : {
        rel: r,
        side: "upstream",
        verb: r.upstream_verb,
        other: { kind: r.downstream_kind, id: r.downstream_id, name: r.downstream, label: r.downstream_label },
        instance: instanceOf(r),
      };
}

export const otherLabel = (row: PanelRow) => entityLabel({ label: row.other.label, name: row.other.name });

// The lists the panel draws its rows in, in order: what this page relies on
// (always a component, so it needs no heading), then the systems and the
// components it is the upstream of, which a name alone does not tell apart.
export type RowGroup = "upstream" | "systems" | "components";
export const ROW_GROUPS: { key: RowGroup; label?: string }[] = [
  { key: "upstream" },
  { key: "systems", label: "Systems" },
  { key: "components", label: "Components" },
];
export const rowGroup = (row: PanelRow): RowGroup =>
  row.side === "downstream" ? "upstream" : row.other.kind === "system" ? "systems" : "components";

const TYPE_ORDER: Record<string, number> = { manages: 0, schedules: 1 };
const byText = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

// panelRows lists what this page is the downstream of first (what manages or
// schedules it), then what it is the upstream of. Within each, rows sort by
// the other end: its label, then the system or location it is in once those
// are read, so five Conferencing Bars read Huddle 1, Huddle 2 in order. Two
// records about one thing sit next to each other.
export function panelRows(rels: Relationship[] | undefined, kind: SubjectKind, subjectId: string, address?: (row: PanelRow) => string | undefined): PanelRow[] {
  return (rels ?? [])
    .map((r) => panelRow(r, kind, subjectId))
    .map((row) => ({ row, at: address?.(row) ?? "" }))
    .sort(
      ({ row: a, at: aAt }, { row: b, at: bAt }) =>
        (a.side === b.side ? 0 : a.side === "downstream" ? -1 : 1) ||
        byText.compare(otherLabel(a), otherLabel(b)) ||
        byText.compare(aAt, bAt) ||
        byText.compare(a.other.name, b.other.name) ||
        byText.compare(a.instance, b.instance) ||
        (TYPE_ORDER[a.rel.type] ?? 9) - (TYPE_ORDER[b.rel.type] ?? 9),
    )
    .map(({ row }) => row);
}

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

// sentence is a row in words, for a button's name and a confirm: "Manages
// Codec", "Scheduled by Booking Calendar". The detail is endDetails' for it.
export const sentence = (row: PanelRow, detail?: string) => `${capital(row.verb)} ${otherLabel(row)}${detail ? ` (${detail})` : ""}`;

// instanceTip says the ID the service knows the thing by, for a person who has
// to find it in the service's own console.
export function instanceTip(row: PanelRow): { label: string; id: string } | undefined {
  if (!carriesData(row.rel) || !row.instance) return undefined;
  const service = entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream });
  return { label: `ID in ${service}:`, id: row.instance };
}

// endDetails tells apart the rows that would read the same, by the row's key:
// the other end's name, where two things share a label and an address. It is
// worked out for each thing, never for each relationship, and it is never an ID:
// the record is a column of its own. Every other row needs nothing.
export function endDetails(ends: PanelEnd[], address: (row: PanelRow) => string | undefined): Map<string, string> {
  const alike = new Map<string, PanelEnd[]>();
  for (const e of ends) {
    const text = [e.side, endSentence(e), address(e.rows[0]!) ?? ""].join("\u0000");
    alike.set(text, [...(alike.get(text) ?? []), e]);
  }
  const out = new Map<string, string>();
  for (const group of alike.values()) {
    if (group.length < 2) continue;
    for (const e of group) out.set(e.key, e.other.name);
  }
  return out;
}

// matches is the filter: the text is looked for in the other end's name, label
// and address (the location or system beside its name), and in the ID.
export function matches(row: PanelRow, text: string, address?: string): boolean {
  const t = text.trim().toLowerCase();
  if (!t) return true;
  return [row.other.name, row.other.label ?? "", address ?? "", row.instance].some((s) => s.toLowerCase().includes(t));
}

// One row of the card is one thing, not one relationship: a codec a managing
// component knows by two records is one row holding both (#3739). It is made for any type
// of relationship, since a phase's new types join the same rows.
export type PanelEnd = {
  // side and the other end's kind and id: what makes two rows one.
  key: string;
  side: PanelRow["side"];
  other: PanelRow["other"];
  rows: PanelRow[];
};

// endCarriesData: whether any relationship of the row carries data, so there is
// something a managing component reports on the thing to open. A row of types that do not
// (power, connection, host, signal) opens nothing.
export const endCarriesData = (end: PanelEnd) => end.rows.some((r) => carriesData(r.rel));

// dataEnd is the end as the side panel frames it, "what this component reports
// on this thing": only the relationships that carry data. Undefined when none do.
export function dataEnd(end: PanelEnd): PanelEnd | undefined {
  const rows = end.rows.filter((r) => carriesData(r.rel));
  return rows.length === 0 ? undefined : rows.length === end.rows.length ? end : { ...end, rows };
}

export const endKey = (row: PanelRow) => `${row.side}:${row.other.kind}:${row.other.id}`;

// groupByEnd folds the rows into one per thing, keeping the order they come in
// (the first row of a thing places it).
export function groupByEnd(rows: PanelRow[]): PanelEnd[] {
  const out = new Map<string, PanelEnd>();
  for (const r of rows) {
    const key = endKey(r);
    const at = out.get(key);
    if (at) at.rows.push(r);
    else out.set(key, { key, side: r.side, other: r.other, rows: [r] });
  }
  return [...out.values()];
}

// joinVerbs says several of the catalog's verbs as one phrase: "manages and
// schedules", and "managed and scheduled by" where each ends in " by", which is
// then said once. It adds no word of its own beyond "and".
export function joinVerbs(verbs: string[]): string {
  const all = [...new Set(verbs)];
  const list = (xs: string[]) => (xs.length < 2 ? xs.join("") : `${xs.slice(0, -1).join(", ")} and ${xs[xs.length - 1]}`);
  if (all.length > 1 && all.every((v) => v.endsWith(" by"))) return `${list(all.map((v) => v.slice(0, -3)))} by`;
  return list(all);
}

// endSentence is a row in words, for a screen reader and a panel's title:
// "Managed by UCC Platform".
export function endSentence(end: PanelEnd): string {
  return `${capital(joinVerbs(end.rows.map((r) => r.verb)))} ${otherLabel(end.rows[0]!)}`;
}

// endRecords is the record column of a row: each ID the managing component
// knows the thing by, once.
export const endRecords = (end: PanelEnd): string[] => [...new Set(end.rows.map((r) => r.instance).filter(Boolean))];

const WORST: Record<FreshnessState, number> = { fresh: 0, never: 1, late: 2, missing: 3 };

// worstFreshness is the one state a row wears for the relationships it holds.
export const worstFreshness = (states: FreshnessState[]): FreshnessState =>
  states.reduce<FreshnessState>((a, b) => (WORST[b] > WORST[a] ? b : a), "fresh");

// A thing as the Location column sees it: its label, its own name (the last way to
// tell two apart), and the steps from the top down to where it is.
export type WhereThing = { key: string; label: string; name: string; path: string[] };

// wherePaths is the Location column, for each thing, by key: the whole path, root
// first, joined with " / ", the way the page's breadcrumb reads. A thing in no
// place is blank. Only two things with one label and one path still read alike,
// so those, and only those, add their name.
export function wherePaths(things: WhereThing[]): Map<string, string> {
  const text = (t: WhereThing) => t.path.join(" / ");
  const seen = new Map<string, number>();
  for (const t of things) seen.set(`${t.label.toLowerCase()}\u0000${text(t)}`, (seen.get(`${t.label.toLowerCase()}\u0000${text(t)}`) ?? 0) + 1);
  return new Map(
    things.map((t) => {
      const alike = seen.get(`${t.label.toLowerCase()}\u0000${text(t)}`)! > 1;
      return [t.key, alike ? (text(t) ? `${text(t)} (${t.name})` : t.name) : text(t)];
    }),
  );
}

// matchTip says what made a matched link: the driver's match, and the property
// it looks things up by.
export function matchTip(r: Relationship): string {
  const field = r.match?.matched_on.field;
  return `Linked by the driver's match${field ? `, on ${inSentence(field)}` : ""}`;
}

// inSentence lowers a label's first letter inside a sentence, and leaves one
// that starts with an abbreviation: "serial number", "MAC address".
export const inSentence = (label: string) => (label.slice(0, 2).toUpperCase() === label.slice(0, 2) ? label : label[0]!.toLowerCase() + label.slice(1));
