---
title: "A relation read names only what its reader can open (#3032)"
date: 2026-12-03
refs: [3032, 3021]
---

`GET /systems/{name}/slots` and `GET /systems/{name}/members` now name only the components the
caller's own `component:read` admits, and `GET /components/{name}/memberships` only the systems its
`system:read` admits, each filtered in the query through the far tier's read filter. A slot's
`assigned` and `understaffed` and a membership's `system_count` still count every row, so they read
the same for everyone who may read the parent. The gateway reads take the far tier's set
(`EffectiveSlots`, `ListMembers`, `ComponentMemberships`) and refuse a set resolved for the wrong
tier. Tests: `TestRelationReadsStayInTheFarEndsReadScope` (the gateway, real Postgres) and
`TestRelationReadsNameOnlyWhatTheirReaderCanOpen` (over HTTP, scoped readers with and without grants
on the far rows).
