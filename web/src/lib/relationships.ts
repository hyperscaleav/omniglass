import { api } from "../api/client";
import type { RelationshipBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";

// The relationships a component or a system is in (#3632, #3633, Epic #3624):
// thin typed wrappers over the generated client, and the pure code that turns
// them into the rows of the one Relationships panel.
//
// A relationship joins an upstream (a service, a component that manages or
// schedules) to a downstream (what is managed or scheduled), on one of the
// upstream's records. The panel reads each one from this page's side, in the
// type's own words: "Managed by UCC Platform" on the codec, "Manages Codec" on
// the platform.

export type Relationship = RelationshipBody;
export type SubjectKind = "component" | "system";

// What the panel shows: the types that place a record on a system or a
// component. A later phase's types belong to the Dependencies panel until
// phase 2 merges the two, so a row of another type is left out here.
const PANEL_TYPES = new Set(["manages", "schedules"]);

// A relationship whose other end the caller cannot read is not in the list at
// all: the server leaves it out and says nothing of it.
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

// The other end's own page.
export const endHref = (kind: string, id: string) => (kind === "system" ? `/systems/${id}` : `/components/${id}`);

// A PanelRow is one relationship seen from this page.
export type PanelRow = {
  rel: Relationship;
  // downstream: this page is what is managed or scheduled (the verb is
  // "managed by"). upstream: this page is the service ("manages").
  side: "downstream" | "upstream";
  verb: string;
  other: { kind: string; id: string; name: string; label?: string };
  // The ID the service knows the thing by. It is the service's own
  // bookkeeping, so a line never shows it: it is on the name's tip.
  instance: string;
};

export function panelRow(r: Relationship, kind: SubjectKind, subjectId: string): PanelRow {
  // A system is never an upstream, so it is always the downstream.
  const down = kind === "system" || r.downstream_id === subjectId;
  return down
    ? {
        rel: r,
        side: "downstream",
        verb: r.downstream_verb,
        other: { kind: r.upstream_kind, id: r.upstream_id, name: r.upstream, label: r.upstream_label },
        instance: r.value ?? r.upstream_instance,
      }
    : {
        rel: r,
        side: "upstream",
        verb: r.upstream_verb,
        other: { kind: r.downstream_kind, id: r.downstream_id, name: r.downstream, label: r.downstream_label },
        instance: r.value ?? r.upstream_instance,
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
// are read, so five Conferencing Bars read Huddle 1, Huddle 2 in order.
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
// Codec", "Scheduled by Booking Calendar". The detail is rowDetails' for it.
export const sentence = (row: PanelRow, detail?: string) => `${capital(row.verb)} ${otherLabel(row)}${detail ? ` (${detail})` : ""}`;

// instanceTip says the ID the service knows the thing by, for a person who has
// to find it in the service's own console.
export function instanceTip(row: PanelRow): { label: string; id: string } {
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
