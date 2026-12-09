---
title: "Before 1.0, an outpost works only with a server on the same minor version"
date: 2026-12-08
status: Accepted
summary: "Server and outpost apply one rule: major and minor must match, a patch may differ, a development build matches only itself. An outpost on another is paused: no work, and the server accepts none of its data, which the outpost holds. Its components stay placed on it"
refs: [3403, 3319, 3402, 3221, 3413]
---

- **Date:** 2026-12-08 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [running in production](/deployment/production/)
- **Decision:** Until 1.0 the outpost-server messages may change in any minor release. Server and
  outpost apply one rule (`collection.Compatible`): two tagged releases work together when their major
  and minor match, so a patch may differ; a development build works only with itself. The outpost sends
  its version and the server names its own, so each side checks for itself. An outpost on a version
  the server does not work with is paused: it gets no worklist, commands or on-demand runs, and the
  server accepts none of its data, answering "paused" so the outpost holds each batch rather than
  drop it. It keeps collecting with the work it had, and its components stay placed on it. The console
  shows it as a red "upgrade required"; an outpost only a patch apart works, and its version shows in
  yellow as a reminder (`collection.ReleaseDiffers`). Changing the
  promise at 1.0 (only a major release breaks) is a change to that one rule.
- **Context:** Outposts from 0.1.0 cannot deliver to a later server, because #3319 changed how
  delivery is acknowledged. Nothing told the operator. Rejected: a protocol number apart from the
  release (it works only if someone raises it each time the messages change), warning without
  refusing (a pairing that cannot work would still be sent work), an exact release match (a patch
  changes no message), saving the data of an outpost that is refused work (it may be misread), and
  dropping it (the data is lost). The held data is in memory and lost when the outpost restarts, which
  an update does (#3413). A promise that mixed releases work
  is a decision for 1.0.
