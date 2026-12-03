---
title: "The grant escalation guard judges the exact role a grant names"
date: 2026-12-03
refs: []
---

Hardening of the guard that holds a grant to the granter's cover
([ADR-0013](/architecture/decisions/#adr-0013-a-grant-cannot-confer-capabilities-the-granter-lacks)).
A user grant and a group grant name their role by name or by uuid, and the guard now resolves the
exact row the grant's write stores, as the write resolves it: by uuid that row, by name the one row the
name reaches. It measures that row's own permissions and what it inherits, so the role judged and the
role stored are always the same row. A role that names no row is refused as an unknown role (422) by
the guard itself.

The other places a person hands on a role (an agent token's roles, an OAuth client's approved roles,
adding a member to a group, impersonation, linking an identity) already measure the role by the same
name the request is checked by, so they are unchanged.

Tests: `TestGrantedPermsMeasuresTheExactRow`, `TestAGrantNamingARoleByUUIDIsHeldToTheGrantersCover` and
`TestAGrantNamingAShadowedRoleByUUIDIsHeldToTheGrantersCover` (`internal/api`).
