---
title: "Before 1.0, an outpost gets work only from a server on its own release"
date: 2026-12-08
status: Accepted
summary: "The server sends no worklist, commands or on-demand runs to an outpost on another release, and says what to upgrade to. The outpost keeps collecting what it had, and its telemetry is still taken"
refs: [3403, 3319, 3402, 3221]
---

- **Date:** 2026-12-08 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [running in production](/deployment/production/)
- **Decision:** Until 1.0 the outpost-server messages carry no compatibility promise. An outpost sends
  its release; unless it matches the server's exactly, it gets no worklist, commands or on-demand
  runs. Telemetry the server can read is still taken: history is kept.
- **Context:** Outposts from 0.1.0 cannot deliver to a later server, because #3319 changed how
  delivery is acknowledged. Nothing told the operator. Rejected: a protocol number apart from the
  release (it works only if someone raises it each time the messages change), and warning without
  refusing (a pairing that cannot work would still be sent work). A promise that mixed releases work
  is a decision for 1.0.
