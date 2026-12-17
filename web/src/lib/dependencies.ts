import { api } from "../api/client";
import type { ApprovalBody, ProposalEvidenceBody, ReachGateReasonBody, RelationshipBody } from "../api/api.gen";

type Approval = ApprovalBody;
import { entityLabel } from "./entities";
import type { Component } from "./components";
import type { Reachability } from "./reachability";
import { query } from "@solidjs/router";

// The data behind the Dependencies panel (#2428, #1648): thin typed wrappers
// over the generated client plus the pure code that shapes what the panel
// draws.
//
// The panel shows four of the relationship types (#3634): power (fed from one
// of the upstream's outlets), host (hosted by it), connection (reached through
// it) and signal (its function depends on it, #3099). It still uses its own
// words for them, path for a connection and role for what a signal carries,
// until the two panels are one; this file is the one place that turns a
// relationship into those words and back.

export type DependencyKind = "power" | "host" | "path" | "signal";
export type SignalRole = "media" | "audio" | "control";

// A dependency is one live relationship, as the panel draws it.
export type Dependency = {
  id: string;
  component: string;
  component_id: string;
  upstream: string;
  upstream_id: string;
  kind: DependencyKind;
  outlet?: string;
  port?: string;
  role?: SignalRole;
};
export type Dependencies = { upstreams: Dependency[]; dependents: Dependency[]; hidden: number };

const KIND_OF_TYPE: Record<string, DependencyKind> = { power: "power", host: "host", connection: "path", signal: "signal" };
const TYPE_OF_KIND: Record<DependencyKind, string> = { power: "power", host: "host", path: "connection", signal: "signal" };

// dependencyOf is a relationship as the panel draws it, or null for a type the
// Relationships panel shows (an observation, a management).
export function dependencyOf(r: RelationshipBody): Dependency | null {
  const kind = KIND_OF_TYPE[r.type];
  if (!kind) return null;
  return {
    id: r.id,
    component: r.downstream,
    component_id: r.downstream_id,
    upstream: r.upstream,
    upstream_id: r.upstream_id,
    kind,
    outlet: kind === "power" ? r.upstream_instance : undefined,
    port: kind === "path" ? r.upstream_instance : undefined,
    role: r.carries as SignalRole | undefined,
  };
}

export const DEPENDENCY_KINDS: { kind: DependencyKind; label: string; hint: string }[] = [
  { kind: "power", label: "Power", hint: "Fed from one of the upstream's outlets, so cycling that outlet holds this component." },
  { kind: "host", label: "Host", hint: "Hosted by the upstream, so a reboot of the upstream holds this component's endpoints too." },
  { kind: "path", label: "Path", hint: "Reached through the upstream (a gateway, or the network switch it is plugged into, at a port), so while the upstream's gate is closed this component's in-band endpoints are held, and a port the switch reports down explains it being dark." },
  { kind: "signal", label: "Signal", hint: "Its function depends on the upstream (a decoder on a video server, a speaker on an amplifier, a touch panel on a control processor). It holds nothing: this component stays polled, and when the upstream stops answering its no-signal alarm reads as caused by that." },
];

// The roles a signal edge carries (#3099): what flows from the upstream. They
// word the explanation and behave the same.
export const SIGNAL_ROLES: { role: SignalRole; label: string }[] = [
  { role: "media", label: "Media" },
  { role: "audio", label: "Audio" },
  { role: "control", label: "Control" },
];

export function kindLabel(k: string): string {
  const hit = DEPENDENCY_KINDS.find((d) => d.kind === k);
  return hit ? hit.label : k;
}

// listDependencies reads the component's relationships and keeps the four
// types the panel shows. The counts of what the caller cannot see are over
// every type, so when there are any, they are read again for these four alone.
export async function listDependencies(component: string): Promise<Dependencies> {
  const read = async (type?: string) => {
    const { data, error } = await api.GET("/components/{name}/relationships", { params: { path: { name: component }, query: { type } } });
    if (error) throw error;
    return { rows: data?.relationships ?? [], hidden: (data?.hidden_upstreams ?? 0) + (data?.hidden_downstreams ?? 0) };
  };
  const all = await read();
  const hidden = all.hidden > 0 ? (await Promise.all(Object.keys(KIND_OF_TYPE).map(read))).reduce((n, r) => n + r.hidden, 0) : 0;
  const deps = all.rows.map(dependencyOf).filter((d): d is Dependency => d !== null);
  return { upstreams: deps.filter((d) => d.component_id === component), dependents: deps.filter((d) => d.upstream_id === component), hidden };
}

export const dependenciesQuery = query(listDependencies, "component-dependencies");

export async function addDependency(component: string, upstream: string, kind: DependencyKind, outlet?: string, port?: string, role?: SignalRole): Promise<void> {
  const instance = kind === "power" ? outlet : kind === "path" ? port : undefined;
  const { error } = await api.POST("/relationships", {
    body: {
      type: TYPE_OF_KIND[kind],
      upstream,
      downstream: component,
      downstream_kind: "component",
      ...(instance ? { upstream_instance: instance } : {}),
      ...(kind === "signal" && role ? { carries: role } : {}),
    },
  });
  if (error) throw error;
}

// removeDependency ends the relationship: it was true until now, so its
// history stays.
export async function removeDependency(id: string): Promise<void> {
  const { error } = await api.DELETE("/relationships/{id}", { params: { path: { id } } });
  if (error) throw error;
}

// refusalWords is a refused write in the words the panel shows in place: a
// 422 carries the server's own reason (a cycle, a self-reference, a missing
// outlet), a 409 an edge that is already recorded, a 404 an upstream gone or
// outside what the caller reads, a 403 a component outside its update scope.
export function refusalWords(e: unknown): string {
  const o = e as { status?: number; detail?: string; title?: string } | null | undefined;
  const why = o?.detail ?? o?.title ?? "The operation failed.";
  switch (o?.status) {
    case 403:
      return `Not allowed: ${why}`;
    case 404:
      return "Not found: that component is gone, or outside what you can see.";
    case 409:
      return why;
    case 422:
      return `Refused: ${why}`;
    default:
      return why;
  }
}

// dependencyChoices is what the add picker offers: the components matching the
// filter (label, name or product, case-insensitive), never the component
// itself (a self-reference is refused), each sorted by what it reads as. The
// server stays the authority on a cycle; the picker does not try to predict
// one.
export function dependencyChoices(components: Component[], selfId: string, query: string): Component[] {
  const q = query.trim().toLowerCase();
  return components
    .filter((c) => c.id !== selfId && c.name !== selfId)
    .filter((c) => !q || `${entityLabel(c)} ${c.name} ${c.product ?? ""}`.toLowerCase().includes(q))
    .sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));
}

// upstreamHolds reads which components currently hold this one, from the
// reachability read of the component itself: each endpoint's gate carries an
// upstream reason whose source is the uuid of the component holding it (the
// root of the chain). Keyed by that uuid; the value is the holder's name when
// the caller may read it. A holder the caller may not open comes with no
// source (#3040) and is kept under the key "": the component is still held,
// only by something this reader is not shown.
export function upstreamHolds(reach: Reachability | undefined): Map<string, string> {
  const out = new Map<string, string>();
  for (const ep of reach?.endpoints ?? []) {
    const reasons = (ep as { gate_reasons?: ReachGateReasonBody[] | null }).gate_reasons ?? [];
    for (const r of reasons) {
      if (r.kind === "upstream") out.set(r.source ?? "", r.source ? (r.component ?? "") : "");
    }
  }
  return out;
}

// A downstream component, once, with every kind of edge it holds on this one:
// a panel both hosted by and reached through a bar is one dependent with two
// kinds, not two rows. First-seen order is kept (the server orders by kind,
// then name).
export type Dependent = { id: string; name: string; kinds: DependencyKind[]; edges: Dependency[] };

export function groupDependents(edges: Dependency[]): Dependent[] {
  const out = new Map<string, Dependent>();
  for (const e of edges) {
    const hit = out.get(e.component_id);
    if (hit) {
      hit.kinds.push(e.kind);
      hit.edges.push(e);
    } else {
      out.set(e.component_id, { id: e.component_id, name: e.component, kinds: [e.kind], edges: [e] });
    }
  }
  return [...out.values()].sort((a, b) => a.name.localeCompare(b.name));
}

// distantHolders are the components holding this one that are not among its
// direct upstreams: a gate reason names the root of a chain (a switch behind
// a core), so with the core down the bar's own upstream, the switch, carries
// no mark and the root is named beside the list instead.
export function distantHolders(holds: Map<string, string>, upstreams: { upstream_id: string }[]): { id: string; name: string }[] {
  const direct = new Set(upstreams.map((u) => u.upstream_id));
  return [...holds].filter(([id]) => !direct.has(id)).map(([id, name]) => ({ id, name }));
}

// Proposed connections (#2875, #3754): an edge a discovery source found
// evidence for (today, a switch's LLDP neighbor and forwarding tables naming the
// component plugged into a port), waiting for a person to approve or reject it.
// They are the approvals list's items of the relationship kind, read here as
// the component's own and shaped as the panel draws them.
export type Evidence = ProposalEvidenceBody;
export type Proposal = {
  id: string;
  component: string;
  component_id: string;
  upstream: string;
  upstream_id: string;
  kind: DependencyKind;
  port?: string;
  outlet?: string;
  evidence: Evidence[];
  can_approve: boolean;
};

const PROPOSED_KINDS: string[] = ["power", "host", "connection"];

// proposalOf reads one approval as a proposal the panel can draw; an item that
// is not a power, host or connection of a component is not one.
export function proposalOf(a: Approval): Proposal | null {
  const r = a.details.relationship;
  if (!r || r.downstream_kind !== "component" || !PROPOSED_KINDS.includes(r.type)) return null;
  // The panel's old word for a connection is path.
  const kind: DependencyKind = r.type === "connection" ? "path" : (r.type as DependencyKind);
  return {
    id: a.id,
    component: r.downstream,
    component_id: r.downstream_id,
    upstream: r.upstream,
    upstream_id: r.upstream_id,
    kind,
    port: kind === "path" ? r.upstream_instance : undefined,
    outlet: kind === "power" ? r.upstream_instance : undefined,
    evidence: a.evidence ?? [],
    can_approve: a.can_approve,
  };
}

export async function listProposals(component: string): Promise<Proposal[]> {
  const { data, error } = await api.GET("/approvals", { params: { query: { component, state: "waiting", kind: "relationship_proposal", limit: 200 } } });
  if (error) throw error;
  return ((data?.items ?? []) as Approval[]).map(proposalOf).filter((p): p is Proposal => p !== null);
}

export const proposalsQuery = query(listProposals, "approvals/component");

// acceptProposal and dismissProposal decide one item, through the approvals
// routes the Approvals page uses; a refusal comes back as one error.
async function decideOne(verb: "approve" | "reject", id: string): Promise<void> {
  const body = { ids: [id] };
  const { data, error } = verb === "approve" ? await api.POST("/approvals:approve", { body }) : await api.POST("/approvals:reject", { body });
  if (error) throw error;
  const refused = data?.results?.find((r) => r.result === "refused");
  if (refused) throw { status: refused.reason === "Not found" ? 404 : 409, detail: refused.reason };
}

export const acceptProposal = (id: string) => decideOne("approve", id);
export const dismissProposal = (id: string) => decideOne("reject", id);

// evidenceWords says what one table entry behind a proposal shows, in an
// operator's words, with the table it came from: an LLDP neighbor naming
// itself, its chassis ID, or an address the forwarding table learned. A
// table this console does not know reads as its raw entry.
export function evidenceWords(e: Evidence): { source: string; words: string } {
  const on = e.port ? ` on ${e.port}` : "";
  if (e.table === "lldpRemTable") {
    if (e.field === "lldpRemSysName") return { source: "LLDP neighbor", words: `the neighbor${on} names itself ${e.value}` };
    if (e.field === "lldpRemChassisId") return { source: "LLDP neighbor", words: `the neighbor${on} has the chassis ID ${e.value}, this component's MAC address` };
  }
  if (e.table === "dot1qTpFdbTable") return { source: "Forwarding table", words: `learned this component's MAC address ${e.value}${on}` };
  return { source: e.table, words: `${e.field} ${e.row} is ${e.value}` };
}

// disagreeing are the entries that put the component on another port than
// the one proposed: LLDP, the neighbor's own word, names the proposed port,
// and a forwarding entry elsewhere is shown, not hidden.
export function disagreeing(p: Proposal): Evidence[] {
  return (p.evidence ?? []).filter((e) => !!e.port && !!p.port && e.port !== p.port);
}
