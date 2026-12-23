---
title: "Only omniglass migrate changes the schema; everything else refuses a database that is behind"
date: 2026-12-08
status: Accepted
summary: "`server`, `bootstrap`, `token`, `set-password` and `seed-dev` check the schema and apply nothing. An empty or older database is refused with a message to run `omniglass migrate`, so an upgrade is stop, migrate, start"
refs: [3402, 1289, 3221, 3273, 19, 3946]
---

- **Date:** 2026-12-08 | **Status:** Accepted | **Pages:** [container image](/deployment/container-image/), [running in production](/deployment/production/), [scaling](/developer/architecture/scaling/)
- **Decision:** `omniglass migrate` is the only command that applies migrations. Every other command
  that opens the database refuses one with a pending migration, as it already refuses a newer one
  (#1289). The lab's own one-off seed still migrates, after it has refused any database that holds
  data and is not a lab's. The boot seed still runs when the server starts (#3273 moves it under the
  migration lock).
- **Context:** Each of those commands migrated before it did anything else, so minting a token with a
  new binary could change the schema under a running old server. Upgrades stop the world for now, so
  a separate step costs little; the chart already runs it as an init container. Rolling upgrades are
  #3221. Rejected: keeping the automatic migration behind a flag (two ways to upgrade, and the unsafe
  one stays reachable).
- **Amended (#19):** a database Omniglass makes for itself gets its tables in the same step, whichever
  command made it ([ADR-3946](/developer/architecture/decisions/adr-3946/)). Nothing holds that database yet: no
  data, no running server, no older version. Every later change to it is still `omniglass migrate`, and
  `migrate` refuses while the server that owns it is running.
