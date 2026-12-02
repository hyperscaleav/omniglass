---
title: "A bare dialed endpoint with no params is refused (#1886)"
date: 2026-12-02
refs: [1886, 2228, 1187]
---

`POST /endpoints` on a bare dialed transport (every one but udp and the push webhook) with no `params`
at all now returns the same 422 as params that carry no `target`: absent params are held to the check
as `{}`. Before, the create returned 201, the node logged `empty tcp target` and skipped the endpoint
forever, and its reachability never read. An edit is held the same way: one that brings no params is
checked against the stored ones, so it cannot leave a bare dialed endpoint without a target, and a
stored endpoint that already has none must be given one (`params.target`) the next time it is edited.
The node's skip log stays as defence in depth, and the boot audit still names stored endpoints that
fail the check. Regression test: `TestABareDialedEndpointWithNoParamsIsRefused` in `internal/storage`.
