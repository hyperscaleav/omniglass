import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { ApprovalBody, ApprovalResultBody, ProposalEvidenceBody, ProposedConnBody } from "../api/api.gen";
import { joinedBy, joinedWords } from "./joined";

// The approvals inbox (#3761): every change pending an approver, from
// every source, in one list. Each item has a kind, a subject (what it is
// about), and what the reader is missing to decide it.
// The kinds come from the driver's match and from a switch's own tables (#4167). The server holds every item to
// its permission; this only keeps the page from offering what it would refuse.

export type Approval = ApprovalBody;
export type ApprovalResult = ApprovalResultBody;

// Every read shares one prefix, so a decision refreshes the page and anything
// else that lists items.
export const APPROVALS_PREFIX = "approvals";

// The kinds built today, each with the word the page says for it. A kind the
// page does not know yet still lists, under its own name.
export const KIND_WORDS: Record<string, string> = {
  first_match: "First match",
  ambiguous_match: "Ambiguous match",
  link_move: "Link move",
  re_point: "Re-point",
  proposed_connection: "Proposed connection",
};

export const kindWord = (kind: string) => KIND_WORDS[kind] ?? kind.replaceAll("_", " ");

// What each kind is, for its tooltip.
export const KIND_HINTS: Record<string, string> = {
  first_match: "One component or system fits this record.",
  ambiguous_match: "Two or more fit this record. Choose one.",
  link_move: "A linked record now fits another component or system. Approving ends the old link and keeps it as history.",
  re_point: "A record with a new ID fits what another record of the same service is linked to. Approving moves the link here.",
  proposed_connection: "A switch sees this component on one of its ports. Approving connects the two.",
};

// The most items one read lists, and the most one decision call takes.
export const LIST_MOST = 1000;
export const DECIDE_MOST = 500;

// countText is how many items a list of them says it has: one at the most a
// read lists may have more.
export const countText = (n: number) => (n >= LIST_MOST ? `${LIST_MOST}+` : `${n}`);

export async function listApprovals(kind: string, location: string, upstream = ""): Promise<Approval[]> {
  const { data, error } = await api.GET("/approvals", {
    params: { query: { kind: kind || undefined, location: location || undefined, upstream: upstream || undefined } },
  });
  if (error) throw error;
  return (data?.approvals ?? []) as Approval[];
}

export const approvalsQuery = query(listApprovals, `${APPROVALS_PREFIX}/list`);

// What is pending on one component, at either end of the link, or on one system.
export async function listApprovalsOn(kind: "component" | "system", id: string): Promise<Approval[]> {
  const { data, error } = await api.GET("/approvals", { params: { query: { [kind]: id } } });
  if (error) throw error;
  return (data?.approvals ?? []) as Approval[];
}

export const approvalsOnQuery = query(listApprovalsOn, `${APPROVALS_PREFIX}/on`);

// decideApprovals approves or rejects a batch, each with the choice it links to.
export const decideApprovals = (which: "approve" | "reject", batch: { id: string; choice?: string }[]): Promise<ApprovalResult[]> =>
  which === "approve" ? approve(batch) : reject(batch.map((x) => x.id));

export async function approve(items: { id: string; choice?: string }[]): Promise<ApprovalResult[]> {
  const { data, error } = await api.POST("/approvals:approve", { body: { items } });
  if (error) throw error;
  return (data?.results ?? []) as ApprovalResult[];
}

export async function reject(ids: string[]): Promise<ApprovalResult[]> {
  const { data, error } = await api.POST("/approvals:reject", { body: { ids } });
  if (error) throw error;
  return (data?.results ?? []) as ApprovalResult[];
}

// What a switch's tables say of a component on its port (#2875).
export type Evidence = ProposalEvidenceBody;
export type ProposedConnection = ProposedConnBody;

// evidenceWords says what one table entry behind a proposed connection shows, in an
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
export function disagreeing(p: Pick<ProposedConnection, "evidence" | "upstream_port">): Evidence[] {
  return (p.evidence ?? []).filter((e) => !!e.port && !!p.upstream_port && e.port !== p.upstream_port);
}

// choiceOf is what an approval links an item to: the one picked, else its one
// choice when it has exactly one. The server names only what the reader can
// see, and each of those may be chosen.
export function choiceOf(a: Approval, picked: string | undefined): string | undefined {
  const choices = a.choices ?? [];
  if (picked && choices.some((c) => c.id === picked)) return picked;
  if (a.kind !== "ambiguous_match" && choices.length === 1) return choices[0]!.id;
  return undefined;
}

// mayApprove is whether the reader may approve an item now: an item with several
// choices has one picked, and nothing is missing on the service or on that one.
export const mayApprove = (a: Approval, picked: string | undefined) => {
  const choice = choiceOf(a, picked);
  return a.can_approve && choice !== undefined && !(a.missing ?? []).some((m) => m.end === "upstream" || m.on.id === choice);
};

export type MissingLine = { permissions: string; on: NonNullable<Approval["missing"]>[number]["on"][] };

// missingLines is what the reader lacks to approve an item (#3889), a line for
// each set of permissions with the things they are missing on, the service first.
// Of an item with several choices it says the rest of only the one picked, and of
// all of them when none can be approved. A service's own page says what is missing
// on the service once (missingOnService), so its rows leave that out.
export function missingLines(a: Approval, picked: string | undefined, ofOne = false): MissingLine[] {
  const byThing = new Map<string, MissingLine>();
  for (const m of a.missing ?? []) {
    if (m.end === "upstream" ? ofOne : picked ? m.on.id !== picked : a.can_approve) continue;
    const line = byThing.get(m.on.id);
    if (line) line.permissions += `, ${m.permission}`;
    else byThing.set(m.on.id, { permissions: m.permission, on: [m.on] });
  }
  const out: MissingLine[] = [];
  for (const line of byThing.values()) {
    const same = out.find((x) => x.permissions === line.permissions);
    if (same) same.on.push(...line.on);
    else out.push(line);
  }
  return out;
}

// missingOnService is what the reader lacks on the one service all these items are
// on, undefined for nothing.
export function missingOnService(items: Approval[]): MissingLine | undefined {
  const missing = items.flatMap((a) => a.missing ?? []).filter((m) => m.end === "upstream");
  return missing.length > 0 ? { permissions: [...new Set(missing.map((m) => m.permission))].join(", "), on: [missing[0]!.on] } : undefined;
}

// resultWords sums up what became of a batch: how many went through, and
// each refusal's reason once with how many it held back.
export function resultWords(results: ApprovalResult[], done: "approved" | "rejected"): { done: number; refused: string[] } {
  const reasons = new Map<string, number>();
  let n = 0;
  for (const r of results) {
    if (r.outcome === "refused") {
      const why = r.reason || "refused";
      reasons.set(why, (reasons.get(why) ?? 0) + 1);
    } else if (r.outcome === done) {
      n++;
    }
  }
  return { done: n, refused: [...reasons].map(([why, k]) => (k > 1 ? `${k} items: ${why}` : why)) };
}

// endsWords says which connection approving a proposed one ends, read from the switch.
export const endsWords = (e: { kind: string; upstream_port?: string }): string => `Ends: ${joinedWords(joinedBy(e.kind, "down", e.upstream_port))}`;

// ALSO_PROPOSED opens the note that names the other components proposed for the one
// device a switch sees on a port.
export const ALSO_PROPOSED = "One device on this port, also proposed";
