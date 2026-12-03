---
title: "A refusal answers a row outside read as it answers no row (#3040)"
date: 2026-12-03
refs: [3040]
---

Every write that names, or reaches through a relation, a row on another tier now answers a row
outside the caller's read scope on that tier exactly as it answers a row that does not exist
(ADR-3040). Removing, re-defaulting and unassigning a member or occupant resolve it through one
primitive, `resolveRelatedComponent`, which narrows to `component:read` before the relation or
ambiguity is judged; `:swapPositions` refuses a position held outside `component:read` as an empty
one; `POST /secrets` and `POST /variables` resolve their owner through `resolveCreateParentRef` with
the caller's read on the owner's tier; and the effective tags' `?system=` resolves within
`system:read`. A readable row keeps its truthful 403, and two readable members sharing a name are refused with both named by address, as a bind names them. Test:
`TestARefusalAnswersARowOutsideReadAsItAnswersNoRow` (over HTTP, real Postgres), both directions.
