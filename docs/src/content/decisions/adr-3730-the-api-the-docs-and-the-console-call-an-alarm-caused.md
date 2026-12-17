---
title: "The API, the docs and the console call an alarm caused"
date: 2026-12-17
status: "Accepted"
summary: "An alarm that an upstream outage explains is a caused alarm everywhere. The alarm field consequential is now caused, and the held-back reason reads caused by an upstream outage."
refs: [3730, 2895, 3100, 3671]
---

- **Date:** 2026-12-17 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [health](/concepts/health-and-alarms/health/), [glossary](/reference/glossary/)
- **Decision:** the API, the docs and the console use one word for an alarm an upstream outage explains: caused. The alarm and health fields `consequential` are now `caused`; `root_alarm`, `promoted_at` and the health `cause` keep their names. The glossary term is "caused alarm", and the docs lint refuses "consequential". The reason stored on a held-back notification reads "caused by an upstream outage: its root alarm notifies for it", and one backfill migration rewrites the rows an earlier release wrote with the old sentence. This is a breaking rename: there are no production installs yet, so no alias is kept.
- **Context:** the console already said "caused", while the API and the concept pages said "consequential" for the same thing, so a reader of both had to learn two words (#3730). Earlier decisions keep the word they were written with, including [ADR-2895](/developer/architecture/decisions/adr-2895/).
