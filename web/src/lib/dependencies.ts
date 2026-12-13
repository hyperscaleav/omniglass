import { api } from "../api/client";
import type { AcceptDependencyProposalOutputBody, ComponentDependencyBody, DependencyProposalBody, ListComponentDependenciesOutputBody, ProposalEvidenceBody, ReachGateReasonBody } from "../api/api.gen";
import { entityLabel } from "./entities";
import type { Component } from "./components";
import type { Reachability } from "./reachability";
import { query } from "@solidjs/router";

// The component dependencies data layer (#2428, #1648): thin typed wrappers
// over the generated client plus the pure derivations the panel renders.
//
// A dependency edge says a component needs another (its UPSTREAM) by power
// (fed from one of the upstream's outlets), host (hosted by it), path
// (reached through it) or signal (its function depends on it, #3099). It is a fact about the dependent, so a write costs
// component:update on it. The list answers both ways in one read: the
// upstreams of the component and its dependents (the downstream).

export type Dependency = ComponentDependencyBody;
export type Dependencies = ListComponentDependenciesOutputBody;
export type DependencyKind = Dependency["kind"];
// The kinds a person records. A feed edge (#3565) is read from an identity
// binding, never stored: it is listed, never added or removed here.
export type StoredDependencyKind = Exclude<DependencyKind, "feed">;

export const FEED_KIND = { kind: "feed" as const, label: "Feed", hint: "A cloud component that names this device through an identity binding. It is read from that binding, not stored: when the cloud is in outage this device's alarms read as consequences of it, and removing the binding removes this edge." };

export const DEPENDENCY_KINDS: { kind: StoredDependencyKind; label: string; hint: string }[] = [
  { kind: "power", label: "Power", hint: "Fed from one of the upstream's outlets, so cycling that outlet holds this component." },
  { kind: "host", label: "Host", hint: "Hosted by the upstream, so a reboot of the upstream holds this component's endpoints too." },
  { kind: "path", label: "Path", hint: "Reached through the upstream (a gateway, or the network switch it is plugged into, at a port), so while the upstream's gate is closed this component's in-band endpoints are held, and a port the switch reports down explains it being dark." },
  { kind: "signal", label: "Signal", hint: "Its function depends on the upstream (a decoder on a video server, a speaker on an amplifier, a touch panel on a control processor). It holds nothing: this component stays polled, and when the upstream is in outage its alarms read as consequences of that outage." },
];

export type SignalRole = NonNullable<Dependency["role"]>;

// The roles a signal edge carries (#3099): what flows from the upstream. They
// word the explanation and behave the same.
export const SIGNAL_ROLES: { role: SignalRole; label: string }[] = [
  { role: "media", label: "Media" },
  { role: "audio", label: "Audio" },
  { role: "control", label: "Control" },
];

export function kindLabel(k: string): string {
  const hit = [...DEPENDENCY_KINDS, FEED_KIND].find((d) => d.kind === k);
  return hit ? hit.label : k;
}

export async function listDependencies(component: string): Promise<Dependencies> {
  const { data, error } = await api.GET("/components/{name}/dependencies", { params: { path: { name: component } } });
  if (error) throw error;
  return data as Dependencies;
}

export const dependenciesQuery = query(listDependencies, "component-dependencies");

export async function addDependency(component: string, upstream: string, kind: StoredDependencyKind, outlet?: string, port?: string, role?: SignalRole): Promise<Dependency> {
  const { data, error } = await api.POST("/components/{name}/dependencies", {
    params: { path: { name: component } },
    body: {
      upstream,
      kind,
      ...(kind === "power" && outlet ? { outlet } : {}),
      ...(kind === "path" && port ? { port } : {}),
      ...(kind === "signal" && role ? { role } : {}),
    },
  });
  if (error) throw error;
  return data as Dependency;
}

export async function removeDependency(component: string, kind: StoredDependencyKind, upstream: string): Promise<void> {
  const { error } = await api.DELETE("/components/{name}/dependencies/{kind}/{upstream}", {
    params: { path: { name: component, kind, upstream } },
  });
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

// edgeKey is a row's stable handle across polls.
export const edgeKey = (d: Pick<Dependency, "component_id" | "upstream_id" | "kind">) => `${d.kind}:${d.component_id}:${d.upstream_id}`;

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

// portDown is whether an edge's port is one its upstream reports down (#2875):
// the switch port the component is plugged into has no link, which explains
// the component being dark the way an outlet switched off does.
export function portDown(d: { port?: string; port_state?: string }): boolean {
  return !!d.port && d.port_state === "down";
}

// Dependency proposals (#2875): an edge a discovery source found evidence for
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
  return (p.evidence ?? []).filter((e) => !!e.port && !!p.port && e.port !== p.port);
}
