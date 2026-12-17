import { api } from "../api/client";
import { RelationshipBodyCarries, type RelationshipBody, type RelationshipTypeBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";
import type { Component } from "./components";

// The relationships a component or a system is in (#3632, #3633, #3634, Epic
// #3624): thin typed wrappers over the generated client, and the pure code that
// turns them into the rows of the one Relationships panel.
//
// A relationship joins an upstream (a PDU, a switch, a service) to a downstream
// (what is powered, connected, observed or managed). The panel reads each one
// from this page's side, in the type's own words: "Observed by UCC Platform" on
// the codec, "Observes Codec" on the platform, "Powered by pdu-1 on outlet 3" on
// the display. The words are the catalog's (GET /relationship-types) and the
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

// relies is whether a type is one the downstream relies on its upstream by: the
// upstream's own state explains the downstream going dark (the catalog's
// explains behavior, in its instance_state scope). That is power, connection,
// host and signal.
export const relies = (t: RelationshipType | undefined): boolean =>
  !!t?.behaviors?.some((b) => b.name === "explains" && b.scopes?.includes("instance_state"));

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
  // No type filter: the panel shows every type, and the two hidden counts (one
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
  // downstream: this page is what is observed or managed (the verb is "observed
  // by"). upstream: this page is the service or the manager ("observes").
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
  // own bookkeeping, so a line never shows it: it is on the name's tip.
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

// sentence is a row in words, for a button's name and a confirm: "Observes
// Codec", "Powered by pdu-1 on outlet 3". The detail is rowDetails' for it.
export const sentence = (row: PanelRow, detail?: string) => `${capital(row.verb)} ${otherLabel(row)}${where(row)}${detail ? ` (${detail})` : ""}`;

// instanceTip says the ID the service knows the thing by, for a person who has
// to find it in the service's own console.
export function instanceTip(row: PanelRow): { label: string; id: string } | undefined {
  if (!row.rel.key) return undefined;
  const service = entityLabel({ label: row.rel.upstream_label, name: row.rel.upstream });
  return { label: `ID in ${service}:`, id: row.instance };
}

// rowDetails tells apart the lines that would read the same, by relationship
// id: by the other end's name where two things share a label, and by the
// service's ID where one thing is linked twice. Every other line needs nothing.
export function rowDetails(rows: PanelRow[], address: (row: PanelRow) => string | undefined): Map<string, string> {
  const alike = new Map<string, PanelRow[]>();
  for (const r of rows) {
    const text = [r.side, sentence(r), address(r) ?? ""].join("\u0000");
    alike.set(text, [...(alike.get(text) ?? []), r]);
  }
  const out = new Map<string, string>();
  for (const group of alike.values()) {
    if (group.length < 2) continue;
    for (const r of group) {
      const twice = group.some((o) => o !== r && o.other.id === r.other.id);
      out.set(r.rel.id, twice ? r.instance : r.other.name);
    }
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
