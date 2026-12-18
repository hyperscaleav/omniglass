import { api } from "../api/client";
import type { ApprovalBody, ProposalEvidenceBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";

// The relationships discovery found evidence for and nobody has decided yet
// (#2875, #3754): today a switch's LLDP neighbor and forwarding tables naming
// the component plugged into a port. They are the approvals list's items of the
// relationship kind, read here as the component's own and shaped as the
// Relationships panel draws them.

export type Evidence = ProposalEvidenceBody;

export type Proposal = {
  id: string;
  type: string;
  upstream: string;
  upstream_label?: string;
  upstream_id: string;
  upstream_instance?: string;
  upstream_row?: string;
  downstream: string;
  downstream_label?: string;
  downstream_id: string;
  carries?: string;
  evidence: Evidence[];
  can_approve: boolean;
};

// proposalOf reads one approval as a proposal the panel can draw; an item that
// is not a relationship between components is not one.
export function proposalOf(a: ApprovalBody): Proposal | null {
  const r = a.details?.relationship;
  if (!r || r.downstream_kind !== "component") return null;
  return {
    id: a.id,
    type: r.type,
    upstream: r.upstream,
    upstream_label: r.upstream_label,
    upstream_id: r.upstream_id,
    upstream_instance: r.upstream_instance,
    upstream_row: r.upstream_row,
    downstream: r.downstream,
    downstream_label: r.downstream_label,
    downstream_id: r.downstream_id,
    carries: r.carries,
    evidence: a.evidence ?? [],
    can_approve: a.can_approve,
  };
}

// proposalSentence is a proposal in words from the downstream's side, in the
// type's own verb (from the catalog): "Video bar A connected through Core
// switch on port ge1".
export function proposalSentence(p: Proposal, downstreamVerb: string): string {
  const on = p.upstream_instance ? ` on ${p.upstream_row ? `${p.upstream_row} ` : ""}${p.upstream_instance}` : "";
  return `${entityLabel({ label: p.downstream_label, name: p.downstream })} ${downstreamVerb} ${entityLabel({ label: p.upstream_label, name: p.upstream })}${on}`;
}

export async function listProposals(component: string): Promise<Proposal[]> {
  const { data, error } = await api.GET("/approvals", { params: { query: { component, state: "waiting", kind: "relationship_proposal", limit: 200 } } });
  if (error) throw error;
  return ((data?.items ?? []) as ApprovalBody[]).map(proposalOf).filter((p): p is Proposal => p !== null);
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
  return (p.evidence ?? []).filter((e) => !!e.port && !!p.upstream_instance && e.port !== p.upstream_instance);
}
