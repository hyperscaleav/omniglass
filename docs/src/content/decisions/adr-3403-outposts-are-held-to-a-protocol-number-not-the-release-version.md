---
title: "An outpost is held to a protocol number, not to the server's release version"
date: 2026-12-08
status: Accepted
summary: "Outposts send a protocol number and their release version. The server sends no work or commands to a number it does not speak, and still takes the telemetry. A different release on the same number works normally"
refs: [3403, 3402, 3221]
---

- **Date:** 2026-12-08 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [running in production](/deployment/production/)
- **Decision:** The outpost-server messages carry a protocol number, 1 today, apart from the release
  version. It goes up only when the messages stop being compatible. The server refuses worklist and
  command pulls on a number it does not speak, naming both. Telemetry is still taken: history is kept,
  and a message the server can read does no harm.
- **Context:** Upgrades stop the server ([ADR-3402](/developer/architecture/decisions/adr-3402/)), and
  outposts sit at many sites, so they cannot all be upgraded in the same window. An outpost holds
  unsent data only in memory, so forcing a restart during the window would lose it. Rejected: holding
  outposts to the server's minor or major release (it refuses outposts whose messages still work, and
  promises a release policy that does not exist yet).
