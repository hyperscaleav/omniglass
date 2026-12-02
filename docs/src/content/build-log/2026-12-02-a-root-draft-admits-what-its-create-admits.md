---
title: "A component or system draft admits the roots its create admits (#3006)"
date: 2026-12-02
refs: [3006, 1498, 702]
---

Since ADR-1498 a location-scoped create grant creates a root system or component placed at a
location inside it, but the `:renderLabel` drafts kept the older rule and refused every root to a
caller without an all-scoped grant, so a field tech's create form could not draft the name or label
of the one root create its grant serves. The creates and the two drafts now ask the same pair of
questions: `rootPlaceable` before any reference resolves (an all-scoped create, or a location named
under a location grant) and, once the location resolves within `location:read`, `placeAdmits`. A
root the create refuses for its grant is refused by the draft with the create's own 403, the one that
says what would admit it, and a location the caller cannot read is the same non-disclosing 422. The
location draft keeps its all-scoped root gate, which is the location create's. Test:
`TestALocationGrantDraftsTheRootsItsCreateServes` (`internal/api`).
