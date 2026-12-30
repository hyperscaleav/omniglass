import type { Approval } from "./approvals";
import type { Dependencies, Proposal } from "./dependencies";
import { naturalCompare } from "./instance_groups";
import { joinRows, joinedBy, joinedWords, type Joined } from "./joined";
import { buildPredicate, type Chip, type FilterKey } from "./predicate";
import type { Relationship, SubjectKind } from "./relationships";
import type { Nearest } from "./relationship_location";
import { whatItIs, type UnmatchedRecord } from "./service_records";

// What a Relationships tab lists (#4036): everything a component or a system is joined
// to, or could be. A row is one thing, in one state: linked, pending (someone has to
// approve it) or unmatched (a record it reports that is linked to nothing and is not
// pending). On a platform the systems are the top rows, and what of each is linked here
// folds under it. The chips, the count on the tab and the numbers on the Overview all
// read these rows, so none of them can disagree.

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

const BARE = { on: "", way: "", port: "", poe: false, cable: "", carries: "", relies: false, record: "", through: "" };

function linkedRow(j: Joined): GridRow {
  return { ...j, state: "linked", kind: j.other.kind === "system" ? "system" : "component" };
}

// A pending record, from this page's side. On its service's page the row is what it
// would link to; on the page of a thing it would link to, the row is the service.
function approvalRow(a: Approval, page: { kind: SubjectKind; id: string }): GridRow {
  const base = { ...BARE, key: `pending:${a.id}`, state: "pending" as const, record: a.subject.name, what: a.subject.label, approval: a };
  if (page.kind === "component" && a.upstream?.id === page.id) {
    const only = a.kind === "ambiguous_match" ? undefined : a.choices?.[0];
    const kind = a.choices?.[0]?.kind ?? (a.permissions?.some((p) => p.permission === "system:update") ? "system" : "component");
    return { ...base, verb: "manages", way: "manages", kind: kind as GridKind, other: only, choice: only?.id };
  }
  return { ...base, verb: "managed by", way: "manages", relies: true, kind: "component", other: a.upstream, choice: page.id };
}

// A connection discovery proposes, from this page's side.
function proposalRow(p: Proposal, id: string): GridRow {
  const up = p.component_id === id;
  return {
    ...BARE,
    key: `pending:${p.id}`,
    state: "pending",
    kind: "component",
    other: up ? { kind: "component", id: p.upstream_id, name: p.upstream } : { kind: "component", id: p.component_id, name: p.component },
    ...joinedBy(p.kind, up ? "up" : "down", p.upstream_port),
    relies: up,
    proposal: p,
  };
}

const unmatchedRow = (u: UnmatchedRecord): GridRow => ({
  ...BARE,
  key: `unmatched:${u.key}:${u.value}`,
  state: "unmatched",
  // A booking service's calendar is only ever about a system.
  kind: u.relationship_type === "schedules" ? "system" : u.downstream_kind,
  verb: "",
  record: u.value,
  what: whatItIs(u)[0],
  unmatched: u,
});

// gridRows is every row, from whichever of the reads has answered. unmatched is
// already less the records that are pending: a record is in one state (loose_records).
export function gridRows(s: GridSource): GridRow[] {
  return [
    ...joinRows(s.kind, s.id, s.relationships, s.dependencies).map(linkedRow),
    ...(s.approvals ?? []).map((a) => approvalRow(a, s)),
    ...(s.proposals ?? []).map((p) => proposalRow(p, s.id)),
    ...(s.unmatched ?? []).map(unmatchedRow),
  ];
}

// A row as the list shows it. label is what its name reads. where is its whole path, and
// nearest what the list says of it under the name, when the page is somewhere else. health is undefined when
// the reader may not read it, and "unknown" when nothing has observed the thing.
// also is the other systems a component is in, beside the one where says. inSystem is what a row
// folded under a system says under its name, read against that system and not the page.
export type ShownRow = GridRow & { label: string; where: string; nearest?: Nearest; health?: string; also?: string[]; inSystem?: (system: string) => Nearest | undefined };

const byText = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });
const RANK: Record<GridState, number> = { pending: 0, unmatched: 1, linked: 2 };

// The port or outlet of this page's own that a row is on, "" for none. What feeds this
// page names a port too, but that one is on the other end.
const ownPort = (r: GridRow): string => (r.relies ? "" : r.on);

// Port 2 ahead of port 10, and a row on no port after every row that is on one.
const byPort = (a: string, b: string): number => (a && b ? naturalCompare(a, b) : Number(!a) - Number(!b));

// orderShown puts what someone has to look at first: the pending, as the server lists
// them, then the unmatched. What discovery found on this page's ports is the last of the
// pending, in port order. The links follow, what this page relies on ahead of the rest,
// systems ahead of components. What is on its ports is in port order, the rest by name.
export function orderShown(rows: ShownRow[]): ShownRow[] {
  return rows
    .map((r, at) => ({ r, at }))
    .sort(
      (a, b) =>
        RANK[a.r.state] - RANK[b.r.state] ||
        (a.r.state !== "linked" ? Number(!!ownPort(a.r)) - Number(!!ownPort(b.r)) || byPort(ownPort(a.r), ownPort(b.r)) || a.at - b.at : 0) ||
        Number(b.r.relies) - Number(a.r.relies) ||
        Number(b.r.kind === "system") - Number(a.r.kind === "system") ||
        byPort(ownPort(a.r), ownPort(b.r)) ||
        byText.compare(a.r.label, b.r.label) ||
        byText.compare(a.r.where, b.r.where) ||
        byText.compare(a.r.other?.name ?? "", b.r.other?.name ?? "") ||
        byText.compare(joinedWords(a.r), joinedWords(b.r)),
    )
    .map((x) => x.r);
}

// A system a component is in, as the tree heads it.
export type TreeSystem = { id: string; label: string; where: string; nearest?: Nearest };

// One top row of the tree, with what folds under it. row is undefined for a system that
// is not linked itself and is here for the components in it that are.
export type TreeNode = {
  key: string;
  label: string;
  where: string;
  nearest?: Nearest;
  row?: ShownRow;
  children: ShownRow[];
  // For a child that is in other systems too, those systems by label, by the child's
  // row key. A shared component is one link, drawn under each system it is in.
  also: Record<string, string[]>;
  // By child row, what it says under its name in this system.
  under: Record<string, Nearest | undefined>;
  // What inside it needs a look, by name: what is pending, which is a row of its own at
  // the top, and what is folded here and not healthy.
  pending: string[];
  unhealthy: string[];
};

const TROUBLE = new Set(["degraded", "outage"]);

// The key of a child's line. A component in two systems is two lines of one row, so the
// line's key holds the system too; the row's own key still opens its panel.
export const childLineKey = (head: string, row: ShownRow): string => `${head}>${row.key}`;

// relationshipTree folds the linked components of a platform under their systems. A
// component in several systems is under each of them, and marks the others, as Explore
// does; it heads a system that is not linked itself only when none of its systems is.
// The pending and the unmatched stay at the top, first, and a component in no system
// comes last. What this page relies on is never folded: it is not one of its own.
// systemsOf answers for one component by ID, from a read made once.
export function relationshipTree(rows: ShownRow[], systemsOf: (componentId: string) => TreeSystem[]): TreeNode[] {
  const node = (r: ShownRow): TreeNode => ({ key: r.key, label: r.label, where: r.where, nearest: r.nearest, row: r, children: [], also: {}, under: {}, pending: [], unhealthy: [] });
  const nodes = orderShown(rows).map(node);
  // The row each system's components fold under: its link when it has one, else what
  // is pending for it. A system joined in two ways still has a row for each.
  const heads = new Map<string, TreeNode>();
  for (const n of nodes) {
    const id = n.row!.kind === "system" ? n.row!.other?.id : undefined;
    if (id && (!heads.has(id) || (n.row!.state === "linked" && heads.get(id)!.row!.state !== "linked"))) heads.set(id, n);
  }
  // The systems with a row of their own. One that is here only for a component in it does
  // not count, or where a shared component goes would hang on which row came first.
  const own = new Set(heads.keys());
  const first: TreeNode[] = [];
  const relied: TreeNode[] = [];
  const systems: TreeNode[] = [];
  const loose: TreeNode[] = [];
  for (const n of nodes) {
    const r = n.row!;
    if (r.state !== "linked") {
      first.push(n);
      // In each system every thing it could be is in.
      if (r.kind !== "system") for (const s of sharedSystems(r, systemsOf)) heads.get(s.id)?.pending.push(r.label);
    } else if (r.kind === "system") systems.push(n);
    else if (r.other && r.end?.side === "upstream" && systemsOf(r.other.id).length > 0) {
      const all = systemsOf(r.other.id);
      const headed = all.filter((s) => own.has(s.id));
      // Under the systems that are here, else under all of them.
      for (const at of headed.length > 0 ? headed : all) {
        let head = heads.get(at.id);
        if (!head) {
          head = { key: `system:${at.id}`, label: at.label, where: at.where, nearest: at.nearest, children: [], also: {}, under: {}, pending: [], unhealthy: [] };
          heads.set(at.id, head);
          systems.push(head);
        }
        head.children.push(r);
        head.under[r.key] = r.inSystem?.(at.id);
        const others = all.filter((s) => s.id !== at.id).map((s) => s.label);
        if (others.length > 0) head.also[r.key] = others;
        if (TROUBLE.has(r.health ?? "")) head.unhealthy.push(r.label);
      }
    } else (r.relies ? relied : loose).push(n);
  }
  systems.sort((a, b) => byText.compare(a.label, b.label) || byText.compare(a.where, b.where));
  return [...first, ...relied, ...systems, ...loose];
}

// The systems every component a pending row could link is in. One component: all of its
// systems. An ambiguous match: only where every candidate is.
function sharedSystems(r: ShownRow, systemsOf: (id: string) => TreeSystem[]): TreeSystem[] {
  const ids = r.other ? [r.other.id] : (r.approval?.choices ?? []).map((c) => c.id);
  if (ids.length === 0) return [];
  const [first, ...rest] = ids.map(systemsOf);
  return first!.filter((s) => rest.every((l) => l.some((x) => x.id === s.id)));
}

// The statuses a row answers to: what it waits for, or that it is linked and how it is.
const statuses = (r: ShownRow): string[] => (r.state === "linked" ? ["linked", ...(r.health ? [r.health] : [])] : [r.state]);
const distinct = (all: (string | undefined)[]) => [...new Set(all.filter((x): x is string => !!x))].sort();
const texts = (r: ShownRow): string[] => {
  const u = r.unmatched;
  return distinct([r.label, r.other?.name, r.what, r.record, joinedWords(r), r.cable, r.carries, r.approval?.matched_on.value, u?.key, u?.match?.matched_on.value, ...(u ? whatItIs(u) : []), ...(r.approval?.choices ?? []).flatMap((c) => [c.name, c.label])]);
};

// What the chips filter on. A plain word is looked for in all a row says of itself.
export const FILTER_KEYS: FilterKey<ShownRow>[] = [
  { key: "name", type: "string", hint: "substring", get: texts },
  { key: "status", type: "string", hint: "exact", get: statuses, values: (rows) => distinct(rows.flatMap(statuses)) },
  { key: "kind", type: "string", hint: "exact", get: (r) => r.kind ?? "", values: (rows) => distinct(rows.map((r) => r.kind)) },
  { key: "relationship", type: "string", hint: "exact", get: (r) => r.verb, values: (rows) => distinct(rows.map((r) => r.verb)) },
  { key: "location", type: "string", hint: "substring", get: (r) => [r.where, r.nearest?.path ?? ""] },
  { key: "record", type: "string", hint: "substring", get: (r) => r.record },
];

const is = (key: string, value: string): Chip => ({ key, op: "eq", values: [value] });

// What the Overview says, and the chips each number opens the tab with: the systems and
// components it is linked to, and what needs a person.
export const COUNTS = [
  { place: "systems", one: "System", many: "Systems", chips: [is("status", "linked"), is("kind", "system")] },
  { place: "components", one: "Component", many: "Components", chips: [is("status", "linked"), is("kind", "component")] },
  { place: "pending", one: "Pending", many: "Pending", chips: [is("status", "pending")] },
  { place: "unmatched", one: "Unmatched", many: "Unmatched", chips: [is("status", "unmatched")] },
] as const;

// countRows is how many rows each of those chips leaves, asked of the same filter.
export function countRows(rows: GridRow[]): Record<(typeof COUNTS)[number]["place"], number> {
  const shown = rows.map((r): ShownRow => ({ ...r, label: "", where: "" }));
  const n = (i: number) => shown.filter(buildPredicate(FILTER_KEYS, [...COUNTS[i]!.chips])).length;
  return { systems: n(0), components: n(1), pending: n(2), unmatched: n(3) };
}

export const pendingCount = (approvals: Approval[] | undefined, proposals: Proposal[] | undefined): number => (approvals?.length ?? 0) + (proposals?.length ?? 0);
