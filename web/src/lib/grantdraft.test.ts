import { describe, it, expect } from "vitest";
import { uuidFor } from "./testids";
import {
  grantKey,
  chipStates,
  sameGrant,
  validateStage,
  type ExistingGrant,
  type GrantRef,
} from "./grantdraft";
import { mergeStaged, nothingStaged, stageAdd, stageRemove, unstage, type Staged } from "./staged";

// grantdraft is the pure core behind the grant builder: what makes two grants the
// same, how each chip stands, and what may be staged. The staged changes are laid
// over the stored grants by lib/staged, run here with real grants.

const existing = (id: string, role: string, kind: GrantRef["scope_kind"], scope?: string, op?: GrantRef["scope_op"]): ExistingGrant =>
  ({ id, role, scope_kind: kind, scope_id: scope, scope_op: op });
const ref = (role: string, kind: GrantRef["scope_kind"], scope?: string, op?: GrantRef["scope_op"]): GrantRef =>
  ({ role, scope_kind: kind, scope_id: scope, scope_op: op });

describe("grantKey", () => {
  it("identifies a grant by role and scope, ignoring the server id and the all scope's phantom id", () => {
    expect(grantKey(ref("admin", "all"))).toBe(grantKey(ref("admin", "all", "ignored")));
    expect(grantKey(ref("admin", "location", "boi"))).toBe("admin@location:boi#subtree");
    expect(grantKey(ref("admin", "all"))).toBe("admin@all");
  });
  it("defaults an absent operator to subtree, so a server subtree grant matches a staged one", () => {
    expect(grantKey(ref("admin", "location", "boi"))).toBe(grantKey(ref("admin", "location", "boi", "subtree")));
  });
  it("distinguishes the same role@scope at different operators (a distinct grant, not a duplicate)", () => {
    expect(grantKey(ref("admin", "location", "boi", "self"))).not.toBe(grantKey(ref("admin", "location", "boi", "subtree")));
    expect(grantKey(ref("admin", "location", "boi", "self"))).toBe("admin@location:boi#self");
  });
  it("distinguishes the same role at different scopes and different roles at one scope", () => {
    expect(grantKey(ref("admin", "location", "boi"))).not.toBe(grantKey(ref("admin", "location", "sjc")));
    expect(grantKey(ref("admin", "location", "boi"))).not.toBe(grantKey(ref("viewer", "location", "boi")));
  });
});

const same = sameGrant([]);
const none = nothingStaged<GrantRef, ExistingGrant>();
const boi = existing("g1", "admin", "location", "boi");
const all = existing("g2", "viewer", "all");

describe("sameGrant", () => {
  const roles = [{ id: uuidFor("r1"), name: "operator" }, { id: uuidFor("r2"), name: "viewer" }];
  it("knows a staged role id and a stored role name for the same role", () => {
    expect(sameGrant(roles)(ref(uuidFor("r1"), "all"), ref("operator", "all"))).toBe(true);
    expect(sameGrant(roles)(ref(uuidFor("r1"), "all"), ref("viewer", "all"))).toBe(false);
    expect(sameGrant(roles)(ref(uuidFor("r1"), "location", "boi"), ref("operator", "location", "sjc"))).toBe(false);
  });
  it("does not guess when two roles share the name", () => {
    const twins = sameGrant([...roles, { id: uuidFor("r3"), name: "operator" }]);
    expect(twins(ref(uuidFor("r1"), "all"), ref("operator", "all"))).toBe(false);
    expect(twins(ref("operator", "all"), ref("operator", "all"))).toBe(false);
    expect(twins(ref(uuidFor("r1"), "all"), ref(uuidFor("r1"), "all"))).toBe(true);
    expect(twins(ref(uuidFor("r2"), "all"), ref("viewer", "all"))).toBe(true);
  });
});

describe("staging a grant", () => {
  it("appends a new grant", () => {
    const s = stageAdd(stageAdd(none, ref("viewer", "all"), same), ref("admin", "location", "boi"), same);
    expect(s.adds).toHaveLength(2);
    expect(s.adds[1]).toEqual(ref("admin", "location", "boi"));
  });
  it("is a no-op when the same role@scope is already staged", () => {
    const s = stageAdd(none, ref("admin", "location", "boi"), same);
    expect(stageAdd(s, ref("admin", "location", "boi", "subtree"), same)).toEqual(s);
  });
  it("marks a stored grant for removal, and undoes it", () => {
    const s = stageRemove(none, boi, same);
    expect(mergeStaged([boi], s, same)).toEqual({ kept: [], removes: [boi], adds: [] });
    expect(mergeStaged([boi], unstage(s, boi, same), same)).toEqual({ kept: [boi], removes: [], adds: [] });
  });
  it("cancels a pending add", () => {
    const s = stageAdd(none, ref("viewer", "all"), same);
    expect(mergeStaged([boi], unstage(s, ref("viewer", "all"), same), same)).toEqual({ kept: [boi], removes: [], adds: [] });
  });
});

describe("chipStates", () => {
  it("labels each chip unchanged, removed, or added, existing first then adds", () => {
    // drop admin@boi, keep viewer@all, add operator@sjc.
    const s = stageAdd(stageRemove(none, boi, same), ref("operator", "location", "sjc"), same);
    const states = chipStates([boi, all], mergeStaged([boi, all], s, same));
    expect(states.map((c) => c.kind)).toEqual(["removed", "unchanged", "added"]);
    expect(grantKey(states[2].grant)).toBe("operator@location:sjc#subtree");
  });
});

describe("what a save sends", () => {
  const diff = (current: ExistingGrant[], s: Staged<GrantRef, ExistingGrant>) => {
    const { adds, removes } = mergeStaged(current, s, same);
    return { adds, removes };
  };
  it("is nothing when nothing is staged", () => {
    expect(diff([boi, all], none)).toEqual({ adds: [], removes: [] });
  });
  it("splits into adds (new refs) and removes (existing grants with ids)", () => {
    const s = stageAdd(stageRemove(none, all, same), ref("operator", "location", "sjc"), same);
    expect(diff([boi, all], s)).toEqual({ adds: [ref("operator", "location", "sjc")], removes: [all] });
  });
  it("treats an operator change on an existing grant as a revoke plus a grant", () => {
    const one = existing("g1", "admin", "location", "boi", "subtree");
    const s = stageAdd(stageRemove(none, one, same), ref("admin", "location", "boi", "self"), same); // same role@scope, new op
    expect(diff([one], s)).toEqual({ adds: [ref("admin", "location", "boi", "self")], removes: [one] });
  });
});

describe("validateStage", () => {
  const draft = [ref("admin", "location", "boi")];
  it("requires a role", () => {
    expect(validateStage(draft, { scope_kind: "all" }, same)).toBe("role-required");
  });
  it("requires an entity for a scoped kind, but not for all", () => {
    expect(validateStage(draft, { role: "viewer", scope_kind: "location" }, same)).toBe("entity-required");
    expect(validateStage(draft, { role: "viewer", scope_kind: "all" }, same)).toBeNull();
  });
  it("rejects a duplicate of an already-staged grant", () => {
    expect(validateStage(draft, { role: "admin", scope_kind: "location", scope_id: "boi" }, same)).toBe("duplicate");
  });
  it("accepts a valid, novel grant", () => {
    expect(validateStage(draft, { role: "operator", scope_kind: "location", scope_id: "sjc" }, same)).toBeNull();
  });
  it("treats a different operator on an already-staged role@scope as novel, not a duplicate", () => {
    // draft holds admin @ location:boi (subtree default); admin @ boi (self) is distinct.
    expect(validateStage(draft, { role: "admin", scope_kind: "location", scope_id: "boi", scope_op: "self" }, same)).toBeNull();
    // ...but the same operator (explicit or default) is still a duplicate.
    expect(validateStage(draft, { role: "admin", scope_kind: "location", scope_id: "boi", scope_op: "subtree" }, same)).toBe("duplicate");
  });
});
