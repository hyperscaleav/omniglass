import { api } from "../api/client";
import type { AcceptDependencyProposalOutputBody, ComponentDependencyBody, DependencyProposalBody, ListComponentDependenciesOutputBody, ProposalEvidenceBody, ReachGateReasonBody } from "../api/api.gen";
import { entityLabel } from "./entities";
import type { Component } from "./components";
import type { Reachability } from "./reachability";
import { query } from "@solidjs/router";

// The host links a component has, what holds it, and the connections discovery
// proposes: thin typed wrappers over the generated client plus the pure
// derivations over them. What a component is connected to by a cable is a
// relationship (lib/relationships, #4165). A host link, which says a component
// runs on another, keeps a read of its own until #3635 moves it; the console
// lists the two together (lib/joined, #4036).
//
// A host link is a fact about the component that runs on the other, so a write
// costs component:update on it. The list answers both ways in one read.

export type Dependency = ComponentDependencyBody;
export type Dependencies = ListComponentDependenciesOutputBody;
export type DependencyKind = Dependency["kind"];

export async function listDependencies(component: string): Promise<Dependencies> {
  const { data, error } = await api.GET("/components/{name}/dependencies", { params: { path: { name: component } } });
  if (error) throw error;
  return data as Dependencies;
}

export const dependenciesQuery = query(listDependencies, "component-dependencies");

export async function addDependency(component: string, upstream: string, kind: DependencyKind): Promise<Dependency> {
  const { data, error } = await api.POST("/components/{name}/dependencies", { params: { path: { name: component } }, body: { upstream, kind } });
  if (error) throw error;
  return data as Dependency;
}

export async function removeDependency(component: string, kind: DependencyKind, upstream: string): Promise<void> {
  const { error } = await api.DELETE("/components/{name}/dependencies/{kind}/{upstream}", {
    params: { path: { name: component, kind, upstream } },
  });
  if (error) throw error;
}

// refusalWords is a refused write in the words the panel shows in place: a
// 422 carries the server's own reason (a component joined to itself, a missing
// outlet), a 409 one that is already there or would close a loop, a 404 an
// upstream gone or outside what the caller reads, a 403 the right that is
// missing and on which component.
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
// root of the chain), beside its name and label. Each holder is listed once. One
// the caller may not open comes with its name and label and no uuid (#3869),
// and one deleted since with none of the three.
export type Holder = { id: string; name: string };

export function upstreamHolds(reach: Reachability | undefined): Holder[] {
  const out = new Map<string, Holder>();
  for (const ep of reach?.endpoints ?? []) {
    const reasons = (ep as { gate_reasons?: ReachGateReasonBody[] | null }).gate_reasons ?? [];
    for (const r of reasons) {
      if (r.kind === "upstream") out.set(`${r.source ?? ""}|${r.component ?? ""}`, { id: r.source ?? "", name: entityLabel({ name: r.component ?? "", label: r.component_label }) });
    }
  }
  return [...out.values()];
}

// isHeldBy is whether a holder is this thing. One the reader may not open has no
// id on either side, so its name says it.
export const isHeldBy = (h: Holder, other: { id: string; name: string; label?: string }): boolean =>
  h.id || other.id ? h.id === other.id : !!h.name && h.name === entityLabel(other);

// distantHolders are the components holding this one that are not among what it
// directly relies on: a gate reason names the root of a chain (a switch behind
// a core), so with the core down the bar's own switch carries no mark and the
// root is named beside the list instead.
export function distantHolders(holds: Holder[], direct: { id: string; name: string; label?: string }[]): Holder[] {
  return holds.filter((h) => !direct.some((o) => isHeldBy(h, o)));
}

// portDown is whether a connection's port is one the switch reports down
// (#2875): the port has no link, which explains the component being dark the
// way an outlet switched off does.
export function portDown(r: { upstream_port?: string; port_state?: string }): boolean {
  return !!r.upstream_port && r.port_state === "down";
}

// Proposals (#2875): a connection a discovery source found evidence for
// (today, a switch's LLDP neighbor and forwarding tables naming the component
// plugged into a port), waiting for an operator to accept or dismiss it.
export type Proposal = DependencyProposalBody;
export type Evidence = ProposalEvidenceBody;

export async function listProposals(component: string): Promise<Proposal[]> {
  const { data, error } = await api.GET("/dependency-proposals", { params: { query: { component, state: "open" } } });
  if (error) throw error;
  return (data?.proposals ?? []) as Proposal[];
}

export const proposalsQuery = query(listProposals, "dependency-proposals");

export async function acceptProposal(id: string): Promise<AcceptDependencyProposalOutputBody> {
  const { data, error } = await api.POST("/dependency-proposals/{id}:accept", { params: { path: { id } } });
  if (error) throw error;
  return data as AcceptDependencyProposalOutputBody;
}

export async function dismissProposal(id: string): Promise<Proposal> {
  const { data, error } = await api.POST("/dependency-proposals/{id}:dismiss", { params: { path: { id } } });
  if (error) throw error;
  return data as Proposal;
}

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
  return (p.evidence ?? []).filter((e) => !!e.port && !!p.upstream_port && e.port !== p.upstream_port);
}
