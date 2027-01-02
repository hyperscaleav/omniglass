---
title: "Every parent a write names takes the three-way split"
date: 2026-12-02
status: "Folded into [Identity and access](/concepts/access/identity-access/)"
summary: "ADR-1343's ruling reaches every same-tier parent reference: a component or system create, the three :renderLabel drafts, and the three :move routes resolve the parent under the write scope first and, on refusal, under the tier's own read scope to pick the refusal. A parent outside read and a parent that does not exist are one 404 on each of those routes; a readable parent outside the write scope is a 403 that names the scope, and a root create no grant admits is a 403 that names what would admit it."
refs: [1964, 1499, 1343, 627, 3022]
---

- **Date:** 2026-12-02 | **Status:** Folded into [Identity and access](/concepts/access/identity-access/) | **Pages:** [identity and access](/concepts/access/identity-access/#the-three-way-status-split), [API](/developer/architecture/api/)
- **Decision:** (#1964, #1499)
  1. **One resolver for every same-tier parent.** `resolveCreateParentRef`
     (`internal/storage/scopedcrud.go`) is ADR-1343's `resolveCreateParent` made generic: under the
     write scope first, ambiguity judged there (ruling 2 of #627), and only on refusal under the
     tier's `<resource>:read`. `CreateComponent`, `CreateSystem` (and their batch and plan paths),
     the three drafts and the three moves all take the read scope and resolve through it, so a draft
     and the create it previews answer every parent case alike.
  2. **The parent-not-found is a 404 on every tier.** `parent component not found` and
     `parent system not found` were 422s; they join `parent location not found` as 404s, one status
     and one body for a parent that does not exist and one the caller cannot read.
  3. **A 403 the caller may read names its cause.** The component and system creates' bare
     `forbidden` splits in two (#1499): a readable parent outside the write scope
     (`ErrComponentParentOutOfScope`, `ErrSystemParentOutOfScope`) and a root create no grant
     admits (`ErrComponentRootOutOfScope`, `ErrSystemRootOutOfScope`), each with the recovery. The
     first is only reachable once the parent resolved inside read; the second names no row. Both
     storage sentinels wrap the tier's `forbidden`, so a check for the generic refusal still holds.
     A location's refusals keep their words; #1499 asked for the two tiers a scoped technician
     builds out.
  4. **Amended (#3022):** the endpoint create resolves the component it names through the same
     resolver, with the caller's `component:read` picking the refusal. A component outside read and
     one that does not exist are one 422 (`component not found`, the status that route already gave
     a missing component); a readable one outside `endpoint:create` is a 403 naming that scope
     (`ErrEndpointComponentOutOfScope`, wrapping `ErrEndpointForbidden`).
- **Context:** ADR-1343 closed the probe on `POST /locations` and named the rest of the routes
  that resolved a body parent under the write scope alone, where an existing parent outside it
  answered 403 and a missing one 422 or 404: any write holder could learn whether a name it cannot
  read exists. #1499 asked the opposite of the same 403s, that they say more. Splitting on read
  serves both: the refusal says as much as the caller's own read scope already lets it know, and
  nothing about a row it cannot read.
- **Consequences:** A client that keyed on 422 for a missing parent component or system now sees
  404. A move to a parent outside the caller's read scope is a 404 where it was a 403. The draft of
  a parentless row keeps its own all-scoped gate, unchanged here (#3006). **Amended (#3006):** the
  component and system drafts' root gate now follows the create's, so a location-scoped grant drafts
  the roots it creates. The `:checkName`
  advisories still resolve a parent with no scope, so they are not yet under this split (#3008).
- **Amended (#3008):** the `:checkName` advisories now resolve their parent, and a component's or
  system's location, within read, so an unreadable reference answers as a missing one; their
  availability stays bucket-wide
  ([ADR-3008](/developer/architecture/decisions/adr-3008/)).
- **Amended (#3040):** the split reaches every write that resolves a reference on another tier: a
  member or occupant a removal, re-default, unassign or swap reaches, and a secret's or variable's
  owner on create ([ADR-3040](/developer/architecture/decisions/adr-3040/)).
- **Amended (#4588):** a system has no parent, so a system create or move names no parent system. The system a new one is made inside is checked for `system:update` ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
