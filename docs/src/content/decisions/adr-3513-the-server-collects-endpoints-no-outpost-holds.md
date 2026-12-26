---
title: "The server collects endpoints no outpost holds, with no outpost row"
date: 2026-12-10
status: Accepted
summary: "An endpoint with no outpost is collected by the server by default. The server is a placement, not an outpost, and it has no outpost row: a blank outpost already means the server, as it does for a webhook. Settings turn it off and set whether it may reach private ranges"
refs: [3513, 3511]
---

- **Date:** 2026-12-10 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [outposts and reachability](/user-guide/collection/outposts/), [quick start](/getting-started/first-ten-minutes/)
- **Decision:** The server collects by default. An endpoint with no outpost (`outpost_id` null) and a
  transport other than a webhook is collected by the server while `collection.server_enabled` is on.
  An endpoint can also be pinned to the server on purpose (`endpoint.pinned_to_server`, only with no
  outpost and never on a webhook). The server is a placement, not an outpost, and there is **no
  outpost row for it**: nothing is stored in the outpost or credential tables, and nothing is
  seeded. It runs the same collection engine in its own process. The routing rules live in one
  place: the server-collection helpers in `internal/storage/server_collection.go`
  (`collectorTokenSQL`, `collectedBySQL`, `sameCollectorSQL`, `collectedByIDSQL`, `collectorNameSQL`)
  and the Go function `CollectorOf`. The routing token `_server` is a constant that those rules map to "endpoints with a
  null outpost". Outpost names cannot contain an underscore, so it cannot collide with a real name.
  Rows the server writes carry a null outpost or collector, as webhook data already does. The server
  logs in to the bus under that token with a random secret made at start, kept in memory only, so no
  principal exists and nothing is logged. Its heartbeat, queue figures and command health land on the
  server's own platform component. A clock lease means one replica runs it at a time. Two settings in
  the `collection` namespace turn it off (`server_enabled`, default on) and say whether it may reach
  private address ranges (`server_private_ranges_allowed`, default allowed). The server's engine
  always dials through an address guard: loopback, link-local and cloud metadata addresses and the
  server's own interface addresses (read at each engine start) are never dialed, and the private ranges follow `server_private_ranges_allowed`, which applies to a running
  server within about 15 seconds. An outpost has no guard, but for one rule
  both keep since [ADR-4076](/developer/architecture/decisions/adr-4076/): no host name for a simulated address.
- **In a cluster:** the engine runs on one server at a time, the holder of the `server-collection`
  lease. Command health is read on a separate lease (`command-health`), so with more than one server
  its figures can land on the platform component of a server that is not running the engine. This is
  a known limit, tracked in #3263.
- **Upgrading:** before this change an endpoint created with no outpost was collected by nothing.
  After it, the server dials every endpoint with no outpost (except webhooks), with the credentials
  attached to it. To review those endpoints first, turn `collection.server_enabled` off before you
  upgrade, check which endpoints have no outpost, then turn it on.
- **Context:** A new install had to enroll and run an outpost before anything was collected, which is
  the wrong first ten minutes for a tool that meets devices where they are. The first build gave the
  server a hidden outpost row (`built_in`, the reserved name `_server`) so the engine and the
  telemetry tables kept one identity model. It was rejected in the same slice. The hidden row cost
  three bugs found in review (a read that hid its name made run now refuse, the picker's sentinel
  option broke Add Component, and the row showed up in platform reads that count outposts), an
  11-query sweep to filter it out of every read of the outpost table, and it put a standing risk on
  every future outpost feature, which would each need to remember the row. A blank outpost already
  means the server for webhook data, whose collector is null, so the model needed no new idea. Placement
  is resolved at query time, so there is no backfill and clearing a pin needs no migration. Rejected:
  a hidden outpost row (above), a visible "server" outpost (one more thing an operator can break),
  and a separate in-server collector (a second engine to keep in step).
