import { api } from "../api/client";
import type { RelationshipBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";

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
  // What joins the other end to the instance: "as" dev-42 (the id the service
  // knows it by), "on port" 3.
  joint: string;
  instance: string;
};

// joint reads the row a relationship is on. An observation is always on a
// record, which is the service's own id for the thing: "as dev-42". A
// management relationship is on a record too, or on a port (it then carries no
// key): "on port 3".
const joint = (r: Relationship) => (r.key ? "as" : "on port");

export function panelRow(r: Relationship, kind: SubjectKind, subjectId: string): PanelRow {
  // A system is only ever observed, so it is always the downstream.
  const down = kind === "system" || r.downstream_id === subjectId;
  return down
    ? {
        rel: r,
        side: "downstream",
        verb: r.downstream_verb,
        other: { kind: r.upstream_kind, id: r.upstream_id, name: r.upstream, label: r.upstream_label },
        joint: joint(r),
        instance: r.value ?? r.upstream_instance,
      }
    : {
        rel: r,
        side: "upstream",
        verb: r.upstream_verb,
        other: { kind: r.downstream_kind, id: r.downstream_id, name: r.downstream, label: r.downstream_label },
        joint: joint(r),
        instance: r.value ?? r.upstream_instance,
      };
}

export const otherLabel = (row: PanelRow) => entityLabel({ label: row.other.label, name: row.other.name });

const TYPE_ORDER: Record<string, number> = { observation: 0, management: 1 };
const byText = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

// panelRows lists what this page is the downstream of first (what observes or
// manages it), then what it is the upstream of. Within each, rows sort by the
// other end, then the record, then the type, so the two facts about one record
// and one other end (observed, managed) sit next to each other.
export function panelRows(rels: Relationship[] | undefined, kind: SubjectKind, subjectId: string): PanelRow[] {
  return (rels ?? [])
    .map((r) => panelRow(r, kind, subjectId))
    .sort(
      (a, b) =>
        (a.side === b.side ? 0 : a.side === "downstream" ? -1 : 1) ||
        byText.compare(otherLabel(a), otherLabel(b)) ||
        byText.compare(a.instance, b.instance) ||
        (TYPE_ORDER[a.rel.type] ?? 9) - (TYPE_ORDER[b.rel.type] ?? 9),
    );
}

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

// sentence is a row in words, for a button's name and a confirm: "Observes
// Codec as dev-42".
export const sentence = (row: PanelRow) => `${capital(row.verb)} ${otherLabel(row)} ${row.joint} ${row.instance}`;

// matches is the filter: the text is looked for in the other end's name, label
// and address (the location or system beside its name), and in the record.
export function matches(row: PanelRow, text: string, address?: string): boolean {
  const t = text.trim().toLowerCase();
  if (!t) return true;
  return [row.other.name, row.other.label ?? "", address ?? "", row.instance].some((s) => s.toLowerCase().includes(t));
}
