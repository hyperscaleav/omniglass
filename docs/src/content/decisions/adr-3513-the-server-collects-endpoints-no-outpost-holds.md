---
title: "The server collects endpoints no outpost holds, as one hidden built-in outpost"
date: 2026-12-10
status: Accepted
summary: "An endpoint with no outpost is collected by the server by default. The server is a placement, not an outpost, but it runs as one hidden built-in outpost row because the engine and the telemetry tables key on an outpost identity. Settings turn it off and set whether it may reach private ranges"
refs: [3513, 3511]
---

- **Date:** 2026-12-10 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [outposts and reachability](/user-guide/collection/outposts/), [quick start](/getting-started/first-ten-minutes/)
- **Decision:** The server collects by default. An endpoint with no outpost (`outpost_id` null) is
  collected by the server, and an endpoint can be pinned to the server on purpose. The server is a
  placement, not an outpost: nobody lists it, enrolls it, edits it or deletes it. It runs the same
  collection engine in its own process as one hidden built-in outpost row (`outpost.built_in`, the
  reserved name `_server`), because the engine and every telemetry table key on an outpost identity.
  The row is boot seed. It is never listed or read through the API, CLI, MCP or console, and never
  offered in a picker. The server mints its own credential at start, so no enrollment token is handed
  out. A clock lease means one replica runs it at a time. Two settings in the `collection` namespace
  turn it off (`server_enabled`, default on) and say whether it may reach private address ranges
  (`server_private_ranges_allowed`, default allowed). A webhook endpoint is unchanged: the server
  already receives it, and it never resolves to the built-in outpost. The server's engine always
  dials through an address guard: loopback, link-local and cloud metadata addresses are never
  dialed, and the private ranges follow `server_private_ranges_allowed`, which applies to a running
  server within about 15 seconds. An outpost has no guard.
- **Context:** A new install had to enroll and run an outpost before anything was collected, which is
  the wrong first ten minutes for a tool that meets devices where they are. Making the server a real
  outpost row would have put it in every outpost list and picker. Giving the engine a second identity
  model would have split the telemetry tables. A hidden row keeps one model and one engine. Placement
  is resolved at query time (`coalesce` of the endpoint's outpost and the built-in), so there is no
  backfill and clearing a pin needs no migration. Rejected: a separate in-server collector (a second
  engine to keep in step) and a visible "server" outpost (one more thing an operator can break).
