import type { Approval } from "./approvals";
import type { Dependencies, Proposal } from "./dependencies";
import { DEPENDENCY_WORDS, joinRows, joinedOn, orderRows, rowHas, type Joined, type ListedRow } from "./joined";
import type { Relationship, SubjectKind } from "./relationships";
import { recordRowKey, whatItIs, type UnmatchedRecord } from "./service_records";

// The one grid on a Relationships tab (#4036): everything a component or a system is
// joined to, or could be. A row is one thing, in one state: linked, pending (someone
// has to approve it) or unmatched (a record it reports that is linked to nothing and
// waits for nothing). The filters, their counts, the count on the tab and the
// numbers on the Overview all come from these rows, so none of them can disagree.

export type GridState = "linked" | "pending" | "unmatched";
export type GridKind = "system" | "component";

export type GridRow = Omit<Joined, "other"> & {
  state: GridState;
  // What the thing at the other end is; undefined for a record whose driver does
  // not say.
  kind?: GridKind;
  // The other end; undefined while nobody can say what it is: an ambiguous match
  // with a choice to make, or a record linked to nothing.
  other?: Joined["other"];
  // What a record says it is: its make and model.
  what?: string;
  // What approving it links the record to, when this page settles it.
  choice?: string;
  approval?: Approval;
  proposal?: Proposal;
  unmatched?: UnmatchedRecord;
};

export type GridSource = {
  kind: SubjectKind;
  id: string;
  relationships?: Relationship[];
  dependencies?: Dependencies;
  approvals?: Approval[];
  proposals?: Proposal[];
  unmatched?: UnmatchedRecord[];
};

const BARE = { on: "", relies: false, record: "", through: "" };

function linkedRow(j: Joined): GridRow {
  return { ...j, state: "linked", kind: j.other.kind === "system" ? "system" : "component" };
}

// A waiting record, from this page's side. On its service's page the row is what it
// would link to; on the page of a thing it would link to, the row is the service.
function approvalRow(a: Approval, page: { kind: SubjectKind; id: string }): GridRow {
  const base = { ...BARE, key: `pending:${a.id}`, state: "pending" as const, record: a.subject.name, what: a.subject.label, approval: a };
  if (page.kind === "component" && a.upstream?.id === page.id) {
    const only = a.kind === "ambiguous_match" ? undefined : a.choices?.[0];
    const kind = a.choices?.[0]?.kind ?? (a.permissions?.some((p) => p.permission === "system:update") ? "system" : "component");
    return { ...base, verb: "manages", kind: kind as GridKind, other: only, choice: only?.id };
  }
  return { ...base, verb: "managed by", relies: true, kind: "component", other: a.upstream, choice: page.id };
}

// A dependency discovery proposes, from this page's side.
function proposalRow(p: Proposal, id: string): GridRow {
  const up = p.component_id === id;
  return {
    ...BARE,
    key: `pending:${p.id}`,
    state: "pending",
    kind: "component",
    other: up ? { kind: "component", id: p.upstream_id, name: p.upstream } : { kind: "component", id: p.component_id, name: p.component },
    ...DEPENDENCY_WORDS[p.kind][up ? "up" : "down"],
    on: joinedOn(p),
    relies: up,
    proposal: p,
  };
}

const unmatchedRow = (u: UnmatchedRecord): GridRow => ({
  ...BARE,
  key: `unmatched:${recordRowKey(u.key, u.value)}`,
  state: "unmatched",
  // A booking service's calendar is only ever about a system.
  kind: u.relationship_type === "schedules" ? "system" : u.downstream_kind,
  verb: "",
  record: u.value,
  what: whatItIs(u)[0],
  unmatched: u,
});

// gridRows is every row, from whichever of the reads has answered. unmatched is
// already less the records that wait: a record is in one state (loose_records).
export function gridRows(s: GridSource): GridRow[] {
  return [
    ...joinRows(s.kind, s.id, s.relationships, s.dependencies).map(linkedRow),
    ...(s.approvals ?? []).map((a) => approvalRow(a, s)),
    ...(s.proposals ?? []).map((p) => proposalRow(p, s.id)),
    ...(s.unmatched ?? []).map(unmatchedRow),
  ];
}

// A row as the grid shows it. label is what its Name reads.
export type ShownRow = GridRow & { label: string; where: string; health?: string };

// orderGrid puts what someone has to decide first, newest first as the server lists
// it, then what is linked in its own order, then what is linked to nothing.
export function orderGrid(rows: ShownRow[]): ShownRow[] {
  const of = (state: GridState) => rows.filter((r) => r.state === state);
  return [...of("pending"), ...(orderRows(of("linked") as (ShownRow & ListedRow)[]) as ShownRow[]), ...of("unmatched")];
}

const STATES: { value: GridState; label: string }[] = [
  { value: "linked", label: "Linked" },
  { value: "pending", label: "Pending" },
  { value: "unmatched", label: "Unmatched" },
];
const KINDS: { value: GridKind; label: string }[] = [
  { value: "system", label: "Systems" },
  { value: "component", label: "Components" },
];

export type GridOption = { value: string; label: string; count: number };

const has = (rows: GridRow[], f: "state" | "kind", v: string) => rows.some((r) => r[f] === v);
const known = (rows: GridRow[], f: "state" | "kind", v: string) => (has(rows, f, v) ? v : "");
const passes = (r: GridRow, state: string, kind: string) => (!state || r.state === state) && (!kind || r.kind === kind);

// filterRows keeps the rows of one state and one kind, "" for every one. A filter
// for something no row is filters nothing: the last pending row was approved, or a
// link names a state this page does not have.
export function filterRows<T extends GridRow>(rows: T[], state: string, kind: string): T[] {
  return rows.filter((r) => passes(r, known(rows, "state", state), known(rows, "kind", kind)));
}

// The options of a filter: everything, then each value some row has, with how many
// rows it shows under the other filter. None at all when they would not narrow it.
export function stateOptions(rows: GridRow[], kind: string): GridOption[] {
  const some = STATES.filter((o) => has(rows, "state", o.value));
  return some.length < 2 ? [] : [{ value: "", label: "All" }, ...some].map((o) => ({ ...o, count: rows.filter((r) => passes(r, o.value, known(rows, "kind", kind))).length }));
}
export function kindOptions(rows: GridRow[], state: string): GridOption[] {
  const some = KINDS.filter((o) => has(rows, "kind", o.value));
  return some.length < 2 ? [] : [{ value: "", label: "All kinds" }, ...some].map((o) => ({ ...o, count: rows.filter((r) => passes(r, known(rows, "state", state), o.value)).length }));
}

// gridCounts is what the Overview says: the systems and components it is linked to,
// and what needs a person. Each opens the grid on the rows it counts.
export const gridCounts = (rows: GridRow[]) => ({
  systems: rows.filter((r) => passes(r, "linked", "system")).length,
  components: rows.filter((r) => passes(r, "linked", "component")).length,
  pending: rows.filter((r) => r.state === "pending").length,
  unmatched: rows.filter((r) => r.state === "unmatched").length,
});

export const pendingCount = (approvals: Approval[] | undefined, proposals: Proposal[] | undefined): number => (approvals?.length ?? 0) + (proposals?.length ?? 0);

// searchHas is the search: the text is looked for in what a row's name, place, ID
// and words for how it is joined read, in what a record says it is, and in the value
// the match compared.
export function searchHas(r: ShownRow, text: string): boolean {
  if (rowHas({ ...r, other: r.other ?? { kind: "", id: "", name: "" } }, text)) return true;
  const t = text.trim().toLowerCase();
  const u = r.unmatched;
  return [r.what, r.approval?.matched_on.value, ...(r.approval?.choices ?? []).flatMap((c) => [c.name, c.label]), ...(u ? [u.key, u.match?.matched_on.value, ...whatItIs(u)] : [])].some((s) => !!s && s.toLowerCase().includes(t));
}
