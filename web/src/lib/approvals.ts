import { query, revalidate } from "@solidjs/router";
import { api } from "../api/client";
import type { ApprovalBody, ApprovalResultBody, DecideApprovalsOutputBody } from "../api/api.gen";
import { useRead } from "./read";
import { can, useMe } from "./auth";
import { entityLabel } from "./entities";

// The approvals data layer (#3754): everything that waits for a person to
// decide, of every kind. Each item says what approving it would do, and the
// server says whether this reader may (can_approve). The console draws that and
// never works it out; the server decides each id again when it is decided.

export type Approval = ApprovalBody;
export type ApprovalState = "waiting" | "approved" | "rejected";
export type Decision = DecideApprovalsOutputBody;
export type DecisionResult = ApprovalResultBody;

// Every approvals read shares one prefix, so a decision refreshes the list, the
// count and the component page's list in one revalidate.
export const APPROVALS_PREFIX = "approvals";

// How many items a page holds, and how often the menu asks for the waiting count.
export const APPROVALS_PAGE = 50;
export const APPROVALS_POLL_MS = 30_000;

// The kinds the console names. A kind it does not know shows as its own word.
const KIND_LABELS: Record<string, string> = { relationship_proposal: "Relationship" };
export const KIND_OPTIONS = [{ value: "", label: "All kinds" }, { value: "relationship_proposal", label: "Relationship" }];

export function kindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? kind.replace(/_/g, " ");
}

export type ApprovalList = { items: Approval[]; hidden: number; waiting: number; approvable: number; more: boolean };

export type ApprovalFilter = { state: ApprovalState | ""; kind: string; location: string; component?: string };

export async function listApprovals(f: ApprovalFilter, offset: number, limit: number = APPROVALS_PAGE): Promise<ApprovalList> {
  const { data, error } = await api.GET("/approvals", {
    params: { query: { state: f.state || undefined, kind: f.kind || undefined, location: f.location || undefined, component: f.component || undefined, limit, offset } },
  });
  if (error) throw error;
  return { items: (data?.items ?? []) as Approval[], hidden: data?.hidden ?? 0, waiting: data?.waiting ?? 0, approvable: data?.approvable ?? 0, more: data?.more ?? false };
}

export const approvalsQuery = query(
  (state: string, kind: string, location: string, offset: number) => listApprovals({ state: state as ApprovalState | "", kind, location }, offset),
  `${APPROVALS_PREFIX}/list`,
);

// approvableCount asks for one item: the answer's approvable count is how many
// waiting items this reader may decide, whatever the page holds. It is the menu
// badge, so a reader who can decide nothing sees none.
export async function approvableCount(): Promise<number> {
  return (await listApprovals({ state: "waiting", kind: "", location: "" }, 0, 1)).approvable;
}

export const approvableCountQuery = query(approvableCount, `${APPROVALS_PREFIX}/count`);

// The menu's badge read: polled, and never asked by a reader the server would refuse.
export function useApprovableCount() {
  const me = useMe();
  return useRead(approvableCountQuery, () => (can(me.data, "component", "read") || can(me.data, "system", "read")) && ([] as const), {
    refetchInterval: APPROVALS_POLL_MS,
    retry: false,
  });
}

export async function decide(verb: "approve" | "reject", ids: string[]): Promise<Decision> {
  const body = { ids };
  const { data, error } = verb === "approve" ? await api.POST("/approvals:approve", { body }) : await api.POST("/approvals:reject", { body });
  if (error) throw error;
  await revalidate(APPROVALS_PREFIX);
  return data as Decision;
}

// canTick is whether a row has a tick box: only a waiting item the server says
// this reader may decide. Any other row says why instead.
export function canTick(a: Approval): boolean {
  return a.state === "waiting" && a.can_approve;
}

// needsWords says what a reader lacks on a row they may not decide, such as
// "You need update access to Switch 1 and Camera 1": one phrase for each permission, naming
// every component or system they lack it on.
export function needsWords(a: Approval): string {
  const byVerb = new Map<string, string[]>();
  for (const r of a.requires ?? []) {
    if (r.held) continue;
    const verb = r.permission.split(":")[1] ?? r.permission;
    byVerb.set(verb, [...(byVerb.get(verb) ?? []), entityLabel(r.subject)]);
  }
  return [...byVerb].map(([verb, names]) => `You need ${verb} access to ${joinNames(names)}`).join(". ");
}

function joinNames(names: string[]): string {
  if (names.length < 3) return names.join(" and ");
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

// decisionWords is the one line a bulk decision ends with, in plain words.
export function decisionWords(d: Decision): string {
  const parts: string[] = [];
  if (d.approved) parts.push(`${d.approved} approved`);
  if (d.rejected) parts.push(`${d.rejected} rejected`);
  if (d.refused) parts.push(`${d.refused} refused`);
  return parts.join(", ") || "Nothing was decided";
}

// refusals are the results that changed nothing, each with its reason.
export function refusals(d: Decision): DecisionResult[] {
  return (d.results ?? []).filter((r) => r.result === "refused");
}
