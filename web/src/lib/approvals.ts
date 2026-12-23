import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { ApprovalBody, ApprovalChoiceBody, ApprovalResultBody } from "../api/api.gen";

// The approvals inbox (#3761): every change that waits for an approver, from
// every source, in one list. Each item has a kind, a subject (what it is
// about), the permission that approves it and whether the reader holds it.
// The first kinds come from the driver's match. The server holds every item to
// its permission; this only keeps the page from offering what it would refuse.

export type Approval = ApprovalBody;
export type ApprovalChoice = ApprovalChoiceBody;
export type ApprovalResult = ApprovalResultBody;

// Every read shares one prefix, so a decision refreshes the page and anything
// else that lists items.
export const APPROVALS_PREFIX = "approvals";

// The kinds built today, each with the word the page says for it. A kind the
// page does not know yet still lists, under its own name.
export const KIND_WORDS: Record<string, string> = {
  ambiguous_match: "Ambiguous match",
  link_move: "Link move",
  re_point: "Re-point",
  typed_match: "Typed match",
};

export const kindWord = (kind: string) => KIND_WORDS[kind] ?? kind.replaceAll("_", " ");

// What each kind is, for its tooltip.
export const KIND_HINTS: Record<string, string> = {
  ambiguous_match: "The driver's match found two or more things this record could be, so it links to none of them by itself. Choose the one it is.",
  link_move: "The driver's match now finds another thing for a linked record. The link does not move by itself, and a link a person made is never moved by a rule. Approve to move it; the old link is kept as history.",
  re_point: "This record has no link, and it matches what another record of the same service is linked to: the service may have given the thing a new ID. Approve to move the link here.",
  typed_match: "The driver's match found one thing for this record, but only by a value that was typed or pushed, or read through an endpoint someone set up, and nobody known to have typed it or set up that endpoint may make this link by hand. A match never does more than its typist could, so it links only when you approve.",
};

export async function listApprovals(kind: string, location: string): Promise<Approval[]> {
  const { data, error } = await api.GET("/approvals", {
    params: { query: { kind: kind || undefined, location: location || undefined } },
  });
  if (error) throw error;
  return (data?.approvals ?? []) as Approval[];
}

export const approvalsQuery = query(listApprovals, `${APPROVALS_PREFIX}/list`);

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

// choiceOf is what an approval links an item to: the one picked, else its one
// choice when it has exactly one the reader may choose.
export function choiceOf(a: Approval, picked: string | undefined): string | undefined {
  const choices = a.choices ?? [];
  if (picked && choices.some((c) => c.id === picked && c.can_choose)) return picked;
  if (a.kind !== "ambiguous_match" && choices.length === 1 && choices[0]!.can_choose) return choices[0]!.id;
  return undefined;
}

// mayApprove is whether the reader may approve an item now: it holds the
// permission, and an item with several choices has one picked.
export const mayApprove = (a: Approval, picked: string | undefined) => a.can_approve && choiceOf(a, picked) !== undefined;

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
