import { api } from "../api/client";
import type { RelationshipBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";
import type { FreshnessState } from "../components/Freshness";

// The relationships a component or a system is in (#3632, #3633, Epic #3624):
// thin typed wrappers over the generated client, and the pure code that turns
// them into the rows of the one Relationships panel.
//
// A relationship joins an upstream (a service, or a component that manages) to
// a downstream (what is observed or managed). The panel reads each one from
// this page's side, in the type's own words: "Observed by UCC Platform as
// dev-42" on the codec, "Observes Codec as dev-42" on the platform.

export type Relationship = RelationshipBody;
export type SubjectKind = "component" | "system";

// What the panel shows. Observation and management are the only types today;
// a later phase's types belong to the Dependencies panel until phase 2 merges
// the two, so a row of another type is left out here.
const PANEL_TYPES = new Set(["observation", "management"]);

// The types whose relationship carries data: a service reports values, events
// and log lines through it, under an ID it knows the thing by. A type outside
// this set (power, connection, host, signal) only joins two things, so its row
// has no "what it reports" to open and no ID to show.
const DATA_TYPES = new Set(["observation", "management"]);
export const carriesData = (r: Relationship) => DATA_TYPES.has(r.type);

export type SubjectRelationships = {
  relationships: Relationship[];
  // Live relationships at either end whose other end the caller cannot read:
  // counted, never named.
  hidden: number;
};

export const subjectRelationshipsQuery = query(listSubjectRelationships, "subject-relationships");

export async function listSubjectRelationships(kind: SubjectKind, id: string): Promise<SubjectRelationships> {
  if (kind === "system") {
    const { data, error } = await api.GET("/systems/{name}/relationships", { params: { path: { name: id } } });
    if (error) throw error;
    return { relationships: (data?.relationships ?? []).filter((r) => PANEL_TYPES.has(r.type)), hidden: data?.hidden ?? 0 };
  }
  // No type filter: the panel shows both types, and the two hidden counts
  // (one per end) are one number here.
  const { data, error } = await api.GET("/components/{name}/relationships", { params: { path: { name: id } } });
  if (error) throw error;
  return {
    relationships: (data?.relationships ?? []).filter((r) => PANEL_TYPES.has(r.type)),
    hidden: (data?.hidden_downstreams ?? 0) + (data?.hidden_upstreams ?? 0),
  };
}

// The other end's own page.
export const endHref = (kind: string, id: string) => (kind === "system" ? `/systems/${id}` : `/components/${id}`);

// A PanelRow is one relationship seen from this page.
export type PanelRow = {
  rel: Relationship;
  // downstream: this page is what is observed or managed (the verb is "observed
  // by"). upstream: this page is the service or the manager ("observes").
  side: "downstream" | "upstream";
  verb: string;
  other: { kind: string; id: string; name: string; label?: string };
  // The port a management relationship is on, which a person knows it by.
  port?: string;
  // The ID the service knows the thing by, or the port. Empty for a type that
  // carries no data. An ID is the service's own bookkeeping, so a line never
  // shows it: it is in the side panel.
  instance: string;
};

// An observation is always under the service's own ID for the thing. A
// management relationship is too, or it is on a port, and then has no key. A
// type that carries no data has neither an ID nor a port.
const port = (r: Relationship) => (r.type === "management" && !r.key && r.upstream_instance ? r.upstream_instance : undefined);
const instanceOf = (r: Relationship) => (carriesData(r) ? (r.value ?? r.upstream_instance ?? "") : "");

export function panelRow(r: Relationship, kind: SubjectKind, subjectId: string): PanelRow {
  // A system is only ever observed, so it is always the downstream.
  const down = kind === "system" || r.downstream_id === subjectId;
  return down
    ? {
        rel: r,
        side: "downstream",
        verb: r.downstream_verb,
        other: { kind: r.upstream_kind, id: r.upstream_id, name: r.upstream, label: r.upstream_label },
        port: port(r),
        instance: instanceOf(r),
      }
    : {
        rel: r,
        side: "upstream",
        verb: r.upstream_verb,
        other: { kind: r.downstream_kind, id: r.downstream_id, name: r.downstream, label: r.downstream_label },
        port: port(r),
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

const TYPE_ORDER: Record<string, number> = { observation: 0, management: 1 };
const byText = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

// panelRows lists what this page is the downstream of first (what observes or
// manages it), then what it is the upstream of. Within each, rows sort by the
// other end: its label, then the system or location it is in once those are
// read, so five Conferencing Bars read Huddle 1, Huddle 2 in order. The two
// facts about one thing (observed, managed) sit next to each other.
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

// sentence is a row in words, for a button's name and a confirm: "Observes
// Codec", "Managed by Switch 1 on port 3". The detail is rowDetails' for it.
export const sentence = (row: PanelRow, detail?: string) =>
  `${capital(row.verb)} ${otherLabel(row)}${row.port ? ` on port ${row.port}` : ""}${detail ? ` (${detail})` : ""}`;

// instanceTip says the ID the service knows the thing by, for a person who has
// to find it in the service's own console.
export function instanceTip(row: PanelRow): { label: string; id: string } | undefined {
  if (row.port !== undefined || !carriesData(row.rel) || !row.instance) return undefined;
  const service = entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream });
  return { label: `ID in ${service}:`, id: row.instance };
}

// endDetails tells apart the rows that would read the same, by the row's key:
// the other end's name, where two things share a label and an address. It is
// worked out for each thing, never for each relationship, and it is never an ID:
// a service's ID for a thing is in the side panel. Every other row needs nothing.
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

// One row of the panel is one thing, not one relationship: a codec a service
// observes and manages is one row holding both (#3739). It is made for any type
// of relationship, since a phase's new types join the same rows.
export type PanelEnd = {
  // side and the other end's kind and id: what makes two rows one.
  key: string;
  side: PanelRow["side"];
  other: PanelRow["other"];
  rows: PanelRow[];
};

// endCarriesData: whether any relationship of the row carries data, so there is
// something a service reports on the thing to open. A row of types that do not
// (power, connection, host, signal) opens nothing.
export const endCarriesData = (end: PanelEnd) => end.rows.some((r) => carriesData(r.rel));

// dataEnd is the end as the side panel frames it, "what this service reports on
// this thing": only the relationships that carry data. Undefined when none do.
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

// joinVerbs says several of the catalog's verbs as one phrase: "observes and
// manages", and "observed and managed by" where each ends in " by", which is then
// said once. It adds no word of its own beyond "and".
export function joinVerbs(verbs: string[]): string {
  const all = [...new Set(verbs)];
  const list = (xs: string[]) => (xs.length < 2 ? xs.join("") : `${xs.slice(0, -1).join(", ")} and ${xs[xs.length - 1]}`);
  if (all.length > 1 && all.every((v) => v.endsWith(" by"))) return `${list(all.map((v) => v.slice(0, -3)))} by`;
  return list(all);
}

// endSentence is a row in words: "Observed and managed by UCC Platform", with
// the port a management relationship is on, when there is one.
export const endPorts = (end: PanelEnd): string[] => [...new Set(end.rows.map((r) => r.port).filter((p): p is string => !!p))];

export function endSentence(end: PanelEnd): string {
  const ports = endPorts(end);
  const on = ports.length === 0 ? "" : ports.length === 1 ? ` on port ${ports[0]}` : ` on ports ${ports.join(", ")}`;
  return `${capital(joinVerbs(end.rows.map((r) => r.verb)))} ${otherLabel(end.rows[0]!)}${on}`;
}

const WORST: Record<FreshnessState, number> = { fresh: 0, never: 1, late: 2, missing: 3 };

// worstFreshness is the one state a row wears for the relationships it holds.
export const worstFreshness = (states: FreshnessState[]): FreshnessState =>
  states.reduce<FreshnessState>((a, b) => (WORST[b] > WORST[a] ? b : a), "fresh");

// A thing as the Place column sees it: its label, its own name (the last way to
// tell two apart), and the places it is in, nearest first ("Huddle 1", then the
// site that holds it, then the campus).
export type PlaceThing = { key: string; label: string; name: string; chain: string[] };

// placeWords is the Place column, for each thing, by key. It says the nearest
// place. Things that share a label and a nearest place say one more place up,
// and one more again, only until they differ: "Huddle 1, Regional 01". Where the
// whole chain is the same, the name is the last word, since a person must still
// tell two rows apart. A thing in no place is blank.
export function placeWords(things: PlaceThing[]): Map<string, string> {
  const at = (t: PlaceThing, depth: number) => t.chain.slice(0, depth).join(", ");
  const out = new Map<string, string>(things.map((t) => [t.key, at(t, 1)]));
  const alike = new Map<string, PlaceThing[]>();
  for (const t of things) {
    const k = t.label.toLowerCase();
    alike.set(k, [...(alike.get(k) ?? []), t]);
  }
  for (const group of alike.values()) {
    if (group.length < 2) continue;
    const longest = Math.max(...group.map((t) => t.chain.length), 1);
    let depth = 1;
    const distinct = (d: number) => new Set(group.map((t) => at(t, d))).size === group.length;
    while (depth < longest && !distinct(depth)) depth++;
    const counts = new Map<string, number>();
    for (const t of group) counts.set(at(t, depth), (counts.get(at(t, depth)) ?? 0) + 1);
    for (const t of group) {
      const text = at(t, depth);
      out.set(t.key, counts.get(text)! > 1 ? (text ? `${text} (${t.name})` : t.name) : text);
    }
  }
  return out;
}
