// grantdraft is the pure core behind the grant builder: what makes two grants the
// same, how each chip stands, and what may be staged. The staged changes
// themselves are lib/staged, laid over the user's stored grants; nothing is sent
// until save. So the builder component is a thin shell over tested logic (the same
// split as predicate.ts behind FilterBar).

import type { ScopeKind } from "./users";

// A scope operator: how a grant's scope root matches the tree. It mirrors the
// server's scope_op. TREE_OP is a SEPARATE vocabulary from predicate.ts's OP (same
// glyph/label shape for the chip UI), because tree membership is resolved by the
// gateway's recursive walks, never by the scalar predicate evaluator.
export type ScopeOp = "subtree" | "subtree_excl_root" | "self";
export const SCOPE_OPS: ScopeOp[] = ["subtree", "subtree_excl_root", "self"];
export const TREE_OP: Record<ScopeOp, { glyph: string; label: string; hint: string }> = {
  subtree: { glyph: "≥", label: "at or under", hint: "entity and all under it" },
  subtree_excl_root: { glyph: ">", label: "under only", hint: "under it, not the entity" },
  self: { glyph: "=", label: "just this", hint: "this node only, no children" },
};

// A grant identity: role at a scope. scope_id is absent for the all scope;
// scope_op defaults to subtree when absent.
export type GrantRef = { role: string; scope_kind: ScopeKind; scope_id?: string; scope_op?: ScopeOp };
// A current (server) grant additionally carries its id, needed to DELETE it.
export type ExistingGrant = GrantRef & { id: string };

// grantKey identifies a grant by role, scope, and operator, ignoring the server id
// and the phantom scope_id/scope_op the all scope never uses, so it is the basis
// for dedup and diff. The operator is part of the identity: the same role@scope at
// a different operator is a distinct grant (matching the server dedup index), so
// changing an operator diffs as a revoke plus a grant. An absent operator is the
// subtree default, so a staged subtree grant matches a server one.
export function grantKey(g: GrantRef): string {
  if (g.scope_kind === "all") return `${g.role}@all`;
  return `${g.role}@${g.scope_kind}:${g.scope_id ?? ""}#${g.scope_op ?? "subtree"}`;
}

// sameGrant compares grants by what they give. A staged grant holds the picked
// role's id, and a stored one holds only its role's name, so an id is read as its
// name first. Two roles may share a name (a built-in and a local one); then the
// name does not say which role is stored, and nothing matches it by name: the
// grant is sent, and the server refuses it if it is already there.
export function sameGrant(roles: { id: string; name: string }[]): (a: GrantRef, b: GrantRef) => boolean {
  const shared = (name: string) => roles.filter((r) => r.name === name).length > 1;
  return (a, b) => {
    if (grantKey(a) === grantKey(b)) return !shared(a.role);
    const named = (g: GrantRef): GrantRef => {
      const name = roles.find((r) => r.id === g.role)?.name;
      return name && !shared(name) ? { ...g, role: name } : g;
    };
    return grantKey(named(a)) === grantKey(named(b));
  };
}

// A chip's state relative to the current server set: unchanged (kept), removed
// (existing but marked for removal), or added (staged, not yet saved).
export type ChipState =
  | { kind: "unchanged"; grant: ExistingGrant }
  | { kind: "removed"; grant: ExistingGrant }
  | { kind: "added"; grant: GrantRef };

// chipStates renders the merge as one ordered list for the chip row: every stored
// grant in its own order (kept, or marked for removal), then the staged adds in the
// order they were staged.
export function chipStates(current: ExistingGrant[], merged: { removes: ExistingGrant[]; adds: GrantRef[] }): ChipState[] {
  return [
    ...current.map((grant): ChipState => ({ kind: merged.removes.includes(grant) ? "removed" : "unchanged", grant })),
    ...merged.adds.map((grant): ChipState => ({ kind: "added", grant })),
  ];
}

// A stage-time rejection reason, surfaced before a grant is added to the draft.
export type StageError = "role-required" | "entity-required" | "duplicate";

// validateStage checks a would-be grant against the grants the save would leave
// (the draft): a role is required, a scoped kind needs an entity, and the same
// grant must not be there already. The operator is part of a grant, so the same
// role@scope at a different operator is a distinct grant, not a duplicate.
export function validateStage(draft: GrantRef[], candidate: Partial<GrantRef>, same: (a: GrantRef, b: GrantRef) => boolean): StageError | null {
  if (!candidate.role) return "role-required";
  const kind = candidate.scope_kind ?? "all";
  if (kind !== "all" && !candidate.scope_id) return "entity-required";
  const grant: GrantRef = { role: candidate.role, scope_kind: kind, scope_id: candidate.scope_id, scope_op: candidate.scope_op };
  return draft.some((g) => same(g, grant)) ? "duplicate" : null;
}
