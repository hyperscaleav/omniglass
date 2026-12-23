---
title: "A refusal answers a row outside read as it answers no row"
date: 2026-12-03
status: Accepted
summary: "Every write that names a row on another tier, or reaches one through a relation it already holds, answers a row outside the caller's read scope on that row's tier exactly as it answers a row that does not exist, status and body. Removing, re-defaulting or unassigning a member or occupant the caller cannot read is a 404 `component not found`, a swap reaching a position held outside read is the empty position's 404, a secret or variable create naming an owner outside read is the missing owner's 422, and `?system=` on the effective tags resolves within `system:read`. A row the caller can read keeps the truthful 403."
refs: [3040, 510, 1964, 3032]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#the-three-way-status-split), [tags](/concepts/values/tags/)
- **Decision:** (#3040) The three-way split of
  [ADR-1964](/developer/architecture/decisions/adr-1964/) reaches every write that
  resolves a reference on another tier, not only the parent a write names. The read set is the
  caller's own read on the referenced row's tier; it only picks the refusal, never admits the write.
  1. **A member or an occupant resolves within read first.** `RemoveMember`, `SetPrimaryMember` and
     `UnassignSlot` resolve the component through one primitive, `resolveRelatedComponent`: the
     reference narrows to the components inside `component:read` before the relation or ambiguity
     is judged. A member or occupant outside it is `component not found`, the 404 a name matching
     nothing gets; a readable one that is not related here keeps its own 404; a readable one outside
     `component:update` keeps the 403 naming that scope. Two readable members sharing a name are refused as ambiguous with both candidates named by address, as a bind names them ([#697](https://github.com/hyperscaleav/omniglass/issues/697)). This reverses ADR-0510's "a 403 either
     way" for a related component, whose premise (the system's member list names it) #3032 removed.
  2. **A swap reaches only positions the caller can see.** `:swapPositions` refuses a position held
     by an occupant outside `component:read` with the empty position's 404, since the slot's read
     names only those occupants' positions.
  3. **A secret's or variable's owner takes the split.** `POST /secrets` and `POST /variables`
     resolve their owner through `resolveCreateParentRef` with the caller's read on the owner's tier:
     an owner outside it and one that does not exist are one 422 (`secret owner not found`,
     `variable owner not found`); a readable owner outside the create scope keeps its 403.
  4. **`?system=` resolves within `system:read`.** The effective tags' system reference resolves in
     the caller's `system:read`, so a system it cannot read resolves the empty band one that does not
     exist does. The primary membership's band, asked without `?system=`, is unchanged. This amends
     [ADR-0093](/developer/architecture/decisions/adr-0093/), which declined
     #641 for reasons that do not reach this change: the set is resolved for the system tier, so the
     tier mismatch #627 reverted cannot recur, and the values that cascade onto the component still
     reach its reader through the primary seed. What changes is only whether naming a system the
     caller cannot read tells it the component is bound there, which the memberships read stopped
     telling it (#3032).
- **Context:** #3040 inventoried every refusal that resolves a reference on another tier. Each of
  the four answered a row the caller cannot read differently from no row: a 403 for an unreadable
  member against a 404 for an unbound one, a 204 swap against a 404, a 403 owner against a 422, a
  band against an empty one. So a holder of `system:update`, `secret:create`, `variable:create` or
  `component:read` could learn whether a row it cannot read exists, is bound to a system, or fills a
  position, by asking a write. The rule is the one the creates, drafts, moves and `:checkName`
  advisories already follow ([ADR-3008](/developer/architecture/decisions/adr-3008/)).
- **Not chosen:** keeping the 403 for a related component and filtering only the reads. The reads
  now hide the row (#3032), so a 403 naming it would be the only place the caller learned of it.
- **Accepted, not changed:** a conduit's identity bound to an owner the caller cannot read refuses a
  move with a 403, where a free identity binds. It cannot answer as a free identity does without
  binding a value the unique key already holds, and the conduit's own reads (its bindings, its
  unbound identities) already tell its reader that the value is taken.
- **Amended (#3633):** bindings are now relationships (manages, or schedules for a booking service). A
  record that already has a live relationship on the service is a 409, and the service's own reads (its relationships, its
  unmatched records) tell its reader the record is taken.
- **Amended (#3889):** a command to a component that goes through the component managing it may be refused
  (409, when that one cannot pass it on) with a reason that names the managing component by its name alone,
  to a caller who cannot read it. The caller already holds `command:issue` on the component the command is
  for. The command itself gives them the managing component's name and label, and nothing else of it reaches them
  ([ADR-3889](/developer/architecture/decisions/adr-3889/)).
- **Amended (2026-12-22, #3869):** the memberships read names every system a component is in again, by name
  and label ([ADR-3869](/developer/architecture/decisions/adr-3869/)), so the reason point 4 gives no longer
  holds. Its answer stands: `?system=` with a system the caller cannot read resolves the empty band.
