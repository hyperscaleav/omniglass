---
title: "Before 1.0, an outpost gets work only from a server on its own release"
date: 2026-12-08
status: Accepted
summary: "The server sends no worklist, commands or on-demand runs to an outpost on another release, saves none of its data, and says what to update to. Its components stay placed on it"
refs: [3403, 3319, 3402, 3221]
---

- **Date:** 2026-12-08 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [running in production](/deployment/production/)
- **Decision:** Until 1.0 the outpost-server messages carry no compatibility promise. An outpost sends
  its release; unless it matches the server's exactly, it gets no worklist, commands or on-demand
  runs, and the server saves none of its data: data from another release cannot be trusted to mean
  what this release reads it as. Its components stay placed on it, so they collect again the moment
  it is updated; unplacing them would make the operator place each one again.
- **Context:** Outposts from 0.1.0 cannot deliver to a later server, because #3319 changed how
  delivery is acknowledged. Nothing told the operator. Rejected: a protocol number apart from the
  release (it works only if someone raises it each time the messages change), warning without
  refusing (a pairing that cannot work would still be sent work), and keeping the data of an outpost
  that is refused work (half on, half off, and the data may be misread). A promise that mixed releases work
  is a decision for 1.0.
