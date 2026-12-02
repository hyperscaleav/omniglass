---
title: "A component or system parent no longer discloses a row outside read, and its 403s say why (#1964, #1499)"
date: 2026-12-02
refs: [1964, 1499, 1343]
---

The parent named by a component or system create, by any of the three `:renderLabel` drafts, or by
any of the three `:move` routes resolved under the write scope alone, so an existing parent outside
it answered 403 and a missing one 422 (404 for a location): a probe of names the caller cannot read.
Each now resolves through `resolveCreateParentRef`, ADR-1343's resolver made generic, which asks the
read question only to choose the refusal: a parent outside read, or nowhere, is one 404, byte for
byte; a readable parent outside the write scope is a 403 that says so and what to do next; and a
scoped root create says it needs a fleet-wide grant or a location inside the caller's own, instead
of a bare `forbidden`
([ADR-1964](/architecture/decisions/#adr-1964-every-parent-a-write-names-takes-the-three-way-split)).
Tests: `TestAComponentParentOutsideReadIsNotDisclosed`, `TestASystemParentOutsideReadIsNotDisclosed`,
`TestALocationDraftAndMoveAgreeWithTheCreateOnTheParent` and `TestARootCreateRefusalIsNotAParentRefusal`
(`internal/storage`), `TestAParentOutsideReadIsNotDisclosedOnAnyCreateDraftOrMove` and
`TestAScopedRootCreateSaysWhatWouldAdmitIt` (`internal/api`), and
`TestAScopedCreateRefusalReachesTheOperator` (`internal/cli`).
