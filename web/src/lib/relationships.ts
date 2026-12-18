import { api } from "../api/client";
import { RelationshipBodyCarries, type RelationshipBody, type RelationshipTypeBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";
import type { Component } from "./components";
import type { FreshnessState } from "../components/Freshness";

// The relationships a component or a system is in (#3632, #3633, #3634, #3739,
// Epic #3624): thin typed wrappers over the generated client, and the pure code
// that turns them into the rows of the one Relationships card.
//
// A relationship joins an upstream (a PDU, a switch, a service) to a downstream
// (what is powered, connected, observed or managed). The card reads each one
// from this page's side, in the type's own words: "observed by" on the codec,
// "observes" on the platform, "powered by" on the display, with the outlet or
// port it is on. The words are the catalog's (GET /relationship-types) and the
// driver's, never a table of the console's own.

export type Relationship = RelationshipBody;
export type RelationshipType = RelationshipTypeBody;
export type Catalog = Map<string, RelationshipType>;
export type SubjectKind = "component" | "system";

export const catalogOf = (list: RelationshipType[] | undefined): Catalog => new Map((list ?? []).map((t) => [t.name, t]));

export async function listRelationshipTypes(): Promise<RelationshipType[]> {
  const { data, error } = await api.GET("/relationship-types");
  if (error) throw error;
  return data?.relationship_types ?? [];
}

export const relationshipTypesQuery = query(listRelationshipTypes, "relationship-types");

// singular is a catalog noun as one row of it: outlets is an outlet, supplies a
// supply, card-slots a card slot.
export function singular(plural: string): string {
  const spaced = plural.replace(/-/g, " ");
  if (spaced.endsWith("ies")) return `${spaced.slice(0, -3)}y`;
  return spaced.endsWith("s") ? spaced.slice(0, -1) : spaced;
}

// plural is the other way, for a line that names several rows of one kind:
// port is ports, supply supplies.
const plural = (noun: string) => (noun.endsWith("y") ? `${noun.slice(0, -1)}ies` : `${noun}s`);

// relies is whether a type is one the downstream relies on its upstream by: the
// upstream's own state explains the downstream going dark (the catalog's
// explains behavior, in its instance_state scope). That is power, connection,
// host and signal.
export const relies = (t: RelationshipType | undefined): boolean =>
  !!t?.behaviors?.some((b) => b.name === "explains" && b.scopes?.includes("instance_state"));

// The types whose relationship carries data: a service reports values, events
// and log lines through it, under an ID it knows the thing by. A type outside
// this set (power, connection, host, signal) only joins two things, so its row
// has no "what it reports" to show and no ID.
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
    return { relationships: data?.relationships ?? [], hidden: data?.hidden ?? 0 };
  }
  // No type filter: the card shows every type, and the two hidden counts (one
  // per end) are one number here.
  const { data, error } = await api.GET("/components/{name}/relationships", { params: { path: { name: id } } });
  if (error) throw error;
  return {
    relationships: data?.relationships ?? [],
    hidden: (data?.hidden_downstreams ?? 0) + (data?.hidden_upstreams ?? 0),
  };
}

// The other end's own page.
export const endHref = (kind: string, id: string) => (kind === "system" ? `/systems/${id}` : `/components/${id}`);

// A PanelRow is one relationship seen from this page.
export type PanelRow = {
  rel: Relationship;
  // downstream: this page is what is powered, observed or managed (the verb is
  // "powered by", "observed by"). upstream: this page is the PDU, the service or
  // the manager ("powers", "observes").
  side: "downstream" | "upstream";
  verb: string;
  other: { kind: string; id: string; name: string; label?: string };
  // The row of the upstream the relationship is on (an outlet, a port), which
  // a person knows it by, with the word for it. Not set for a record, which is
  // the service's own bookkeeping.
  onRow?: string;
  noun: string;
  // The row of the downstream it is on (a supply), with its word.
  intoRow?: string;
  intoNoun: string;
  // The ID the service knows the thing by, or the row. An ID is the service's
  // own bookkeeping, so a row never shows it: it is in the side panel.
  instance: string;
};

// An observation is always under the service's own ID for the thing. A
// management relationship is too, or it is on a port, and then has no key.
const onRow = (r: Relationship) => (r.key ? undefined : r.upstream_instance || undefined);

// nounOf is the word for the row a relationship is on: the one its upstream's
// driver counts such rows by, else the one the catalog gives its type when that
// is a single kind of row. A type that takes several (a PDU's outlet, a switch's
// PoE port) with a driver that says none has no word.
function nounOf(r: Relationship, catalog?: Catalog): string {
  if (r.upstream_row) return r.upstream_row;
  const kinds = (catalog?.get(r.type)?.upstream_instances ?? []).filter((k) => r.key || k !== "records");
  return kinds.length === 1 ? singular(kinds[0]!) : "";
}

export function panelRow(r: Relationship, kind: SubjectKind, subjectId: string, catalog?: Catalog): PanelRow {
  // A system is only ever observed, so it is always the downstream.
  const down = kind === "system" || r.downstream_id === subjectId;
  const common = {
    rel: r,
    onRow: onRow(r),
    noun: onRow(r) ? nounOf(r, catalog) : "",
    intoRow: r.downstream_instance || undefined,
    intoNoun: r.downstream_row ?? "",
    instance: r.value ?? r.upstream_instance ?? "",
  };
  return down
    ? { ...common, side: "downstream", verb: r.downstream_verb, other: { kind: r.upstream_kind, id: r.upstream_id, name: r.upstream, label: r.upstream_label } }
    : { ...common, side: "upstream", verb: r.upstream_verb, other: { kind: r.downstream_kind, id: r.downstream_id, name: r.downstream, label: r.downstream_label } };
}

// where is the rows a line is on, as words after the other end: "on outlet 3",
// "on port ge2", with the downstream's row after it: ", supply 2".
export function where(row: PanelRow): string {
  const up = row.onRow ? ` on ${row.noun ? `${row.noun} ` : ""}${row.onRow}` : "";
  const into = row.intoRow ? `, ${row.intoNoun ? `${row.intoNoun} ` : ""}${row.intoRow}` : "";
  return up + into;
}

// A mark on a row its upstream reports off: "port ge2 down", "outlet 3 off",
// which is what explains the component being dark.
export function rowMark(row: PanelRow): { text: string; tip: string } | undefined {
  const r = row.rel;
  if (!r.upstream_off || !r.upstream_state || !row.onRow) return undefined;
  const what = `${row.noun ? `${row.noun} ` : ""}${row.onRow}`;
  const upstream = entityLabel({ label: r.upstream_label, name: r.upstream });
  return {
    text: `${what} ${r.upstream_state}`,
    tip: `${upstream} reports ${what} ${r.upstream_state}. What it ${r.type === "connection" ? "connects" : "feeds"} is dark until it comes back.`,
  };
}

export const otherLabel = (row: PanelRow) => entityLabel({ label: row.other.label, name: row.other.name });

// The kinds of thing the other end can be, which a name alone does not tell
// apart: what this page relies on (always a component), and the systems and
// the components it is the upstream of.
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

// panelRows lists what this page relies on first (what powers, connects, hosts,
// observes or manages it), then what relies on it. Within each, the types the
// page relies on by come first, by type; a page's own rows (a PDU's outlets, a
// switch's ports) in the order of the row, and the rest by the other end: its
// label, then where it is (the address, once the system or location is read),
// so five Conferencing Bars read Huddle 1, Huddle 2 in order. Then the name,
// the ID and the type, so the two facts about one thing (observed, managed) sit
// next to each other.
export function panelRows(
  rels: Relationship[] | undefined,
  kind: SubjectKind,
  subjectId: string,
  catalog?: Catalog,
  address?: (row: PanelRow) => string | undefined,
): PanelRow[] {
  const relied = (row: PanelRow) => relies(catalog?.get(row.rel.type));
  return (rels ?? [])
    .map((r) => panelRow(r, kind, subjectId, catalog))
    .map((row) => ({ row, at: address?.(row) ?? "" }))
    .sort(({ row: a, at: aAt }, { row: b, at: bAt }) => {
      if (a.side !== b.side) return a.side === "downstream" ? -1 : 1;
      if (relied(a) !== relied(b)) return relied(a) ? -1 : 1;
      if (relied(a) && a.rel.type !== b.rel.type) return a.rel.type.localeCompare(b.rel.type);
      const ownRows = relied(a) && a.side === "upstream";
      return (
        (ownRows ? byText.compare(a.instance, b.instance) : 0) ||
        byText.compare(otherLabel(a), otherLabel(b)) ||
        byText.compare(aAt, bAt) ||
        byText.compare(a.other.name, b.other.name) ||
        byText.compare(a.instance, b.instance) ||
        (TYPE_ORDER[a.rel.type] ?? 9) - (TYPE_ORDER[b.rel.type] ?? 9)
      );
    })
    .map(({ row }) => row);
}

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

// sentence is a relationship in words, for a button's name, a confirm and the
// side panel: "Observes Codec", "Powered by pdu-1 on outlet 3". The detail is
// endDetails' for its thing.
export const sentence = (row: PanelRow, detail?: string) => `${capital(row.verb)} ${otherLabel(row)}${where(row)}${detail ? ` (${detail})` : ""}`;

// instanceTip says the ID the service knows the thing by, for a person who has
// to find it in the service's own console. A relationship with no record (on a
// port, an outlet, or on nothing) has none.
export function instanceTip(row: PanelRow): { label: string; id: string } | undefined {
  if (!row.rel.key || !row.instance) return undefined;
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

// matches is the search: the text is looked for in the other end's name, label
// and address (the location or system beside its name), and in the ID or the
// outlet or port it is on.
export function matches(row: PanelRow, text: string, address?: string): boolean {
  const t = text.trim().toLowerCase();
  if (!t) return true;
  return [row.other.name, row.other.label ?? "", address ?? "", row.instance].some((s) => s.toLowerCase().includes(t));
}

// One row of the card is one thing, not one relationship: a codec a service
// observes and manages is one row holding both, and so is a camera a switch both
// connects and powers on one port (#3739).
export type PanelEnd = {
  // side and the other end's kind and id: what makes two rows one.
  key: string;
  side: PanelRow["side"];
  other: PanelRow["other"];
  rows: PanelRow[];
};

// endCarriesData: whether any relationship of the row carries data, so there is
// something a service reports on the thing to show in its side panel.
export const endCarriesData = (end: PanelEnd) => end.rows.some((r) => carriesData(r.rel));

// dataEnd is the end as the side panel's reports frame it, "what this service
// reports on this thing": only the relationships that carry data. Undefined
// when none do.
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

// The rows of the upstream a thing's relationships are on, each once: a camera
// a switch connects and powers on ge2 is on one port.
const rowsOnUpstream = (end: PanelEnd) => {
  const seen = new Map<string, PanelRow>();
  for (const r of end.rows) if (r.onRow && !seen.has(`${r.noun}\u0000${r.onRow}`)) seen.set(`${r.noun}\u0000${r.onRow}`, r);
  return [...seen.values()];
};

// endSentence is a row in words: "Observed and managed by UCC Platform",
// "Connected through and powered by Core Switch on port ge2", with each row of
// the upstream it is on once.
export function endSentence(end: PanelEnd): string {
  const places = rowsOnUpstream(end);
  const nouns = new Set(places.map((r) => r.noun));
  const on =
    places.length === 0
      ? ""
      : places.length === 1
        ? where({ ...places[0]!, intoRow: undefined })
        : nouns.size === 1 && places[0]!.noun
          ? ` on ${plural(places[0]!.noun)} ${places.map((r) => r.onRow).join(", ")}`
          : ` on ${places.map((r) => `${r.noun ? `${r.noun} ` : ""}${r.onRow}`).join(", ")}`;
  return `${capital(joinVerbs(end.rows.map((r) => r.verb)))} ${otherLabel(end.rows[0]!)}${on}`;
}

// upstreamRowColumn is the card's column for the outlet or port a relationship is on,
// worked out for the rows of one table: undefined when no row is on one, and
// else its heading, in the driver's and the catalog's own words for the rows it
// holds ("Outlet" on a PDU, "Port" on a switch, "Outlet or port" on a display
// that has both), and the words for each thing. A heading of one word lets each
// cell say only the row ("3"); a heading of several says the word in the cell
// too ("outlet 3", "port ge2"). The downstream's row follows: "3, supply 2".
export function upstreamRowColumn(ends: PanelEnd[], catalog?: Catalog): { label: string; text: (end: PanelEnd) => string } | undefined {
  const rows = ends.flatMap((e) => e.rows).filter((r) => r.onRow);
  if (rows.length === 0) return undefined;
  const nouns = [...new Set(rows.map((r) => r.noun).filter(Boolean))].sort();
  // Rows whose driver and catalog give no word take their type's words.
  const unnamed = rows.filter((r) => !r.noun).map((r) => catalog?.get(r.rel.type)).find(Boolean);
  const words = nouns.length > 0 ? nouns : [unnamed ? (instanceInput(unnamed)?.label.toLowerCase() ?? "row") : "row"];
  const one = nouns.length <= 1 && rows.every((r) => r.noun === (nouns[0] ?? ""));
  const label = capital(words.length === 1 ? words[0]! : `${words.slice(0, -1).join(", ")} or ${words[words.length - 1]}`);
  return {
    label,
    text: (end) =>
      rowsOnUpstream(end)
        .map((r) => `${one || !r.noun ? "" : `${r.noun} `}${r.onRow}${r.intoRow ? `, ${r.intoNoun ? `${r.intoNoun} ` : ""}${r.intoRow}` : ""}`)
        .join(", "),
  };
}

const WORST: Record<FreshnessState, number> = { fresh: 0, never: 1, late: 2, missing: 3 };

// worstFreshness is the one state a row wears for the relationships it holds.
export const worstFreshness = (states: FreshnessState[]): FreshnessState =>
  states.reduce<FreshnessState>((a, b) => (WORST[b] > WORST[a] ? b : a), "fresh");

// A thing as the Where column sees it: its label, its own name (the last way to
// tell two apart), and the steps from the top down to where it is.
export type WhereThing = { key: string; label: string; name: string; path: string[] };

// wherePaths is the Where column, for each thing, by key: the whole path, root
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

// The form that makes a relationship from a component's page: this component is
// the downstream. It offers the types made between two components with no
// record, which is what relies on what (a record is made from a service's
// Unmatched list). Each type's words, rows and extra fields are its catalog row.
export const formTypes = (catalog: Catalog | RelationshipType[]): RelationshipType[] =>
  [...(Array.isArray(catalog) ? catalog : catalog.values())]
    .filter((t) => t.upstream_kinds?.includes("component") && t.downstream_kinds?.includes("component") && !t.extra_columns?.includes("key"))
    .sort((a, b) => a.name.localeCompare(b.name));

// instanceInput labels the input for the row of the upstream by the type's own
// row nouns ("Outlet, port or output"), or is undefined for a type with none.
export function instanceInput(t: RelationshipType): { label: string; required: boolean } | undefined {
  const nouns = (t.upstream_instances ?? []).map(singular);
  if (nouns.length === 0) return undefined;
  const words = nouns.length === 1 ? nouns[0]! : `${nouns.slice(0, -1).join(", ")} or ${nouns[nouns.length - 1]}`;
  return { label: capital(words), required: t.upstream_instance_required };
}

export const wantsCarries = (t: RelationshipType): boolean => !!t.extra_columns?.includes("carries");

// What a signal can carry is the API's own list.
export const CARRIES: string[] = Object.values(RelationshipBodyCarries);

// upstreamChoices is what the form's picker offers: the components matching the
// filter (label, name or product, case-insensitive), never the component itself
// (a self-reference is refused), each sorted by what it reads as. The server
// stays the authority on a loop; the picker does not try to predict one.
export function upstreamChoices(components: Component[], selfId: string, query: string): Component[] {
  const q = query.trim().toLowerCase();
  return components
    .filter((c) => c.id !== selfId && c.name !== selfId)
    .filter((c) => !q || `${entityLabel(c)} ${c.name} ${c.product ?? ""}`.toLowerCase().includes(q))
    .sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));
}

// makeRelationship makes one relationship with this component as its
// downstream, each end addressed by its uuid so two that share a name never
// collide (ADR-0062).
export async function makeRelationship(spec: { type: string; upstream: string; downstream: string; instance?: string; carries?: string }): Promise<void> {
  const { error } = await api.POST("/relationships", {
    body: {
      type: spec.type,
      upstream: spec.upstream,
      downstream: spec.downstream,
      downstream_kind: "component",
      ...(spec.instance ? { upstream_instance: spec.instance } : {}),
      ...(spec.carries ? { carries: spec.carries } : {}),
    },
  });
  if (error) throw error;
}
