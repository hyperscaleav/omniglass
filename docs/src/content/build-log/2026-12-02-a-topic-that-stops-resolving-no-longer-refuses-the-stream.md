---
title: "A topic that stops resolving no longer refuses the tab's live stream (#2734)"
date: 2026-12-02
refs: [2734, 2731]
---

A page that follows a system which is then deleted (or whose name becomes ambiguous) used to refuse
the tab's whole `/views:watch` stream at the next reconnect, dropping every other topic and binding to
the hub's 30 s fallback refresh. The watch now drops a topic that does not resolve for the caller and
names it in a `gone` event after the opening `mark`; every other topic and binding stays live. An
absent topic and an out-of-scope one still read the same. `liveQuery` refetches the gone topic's query
once, so the page shows its route's answer, and the hub leaves the topic off later connections.
Recorded in [ADR-2731](/architecture/decisions/#adr-2731-the-console-follows-state-over-its-one-live-stream-and-polling-is-guarded-out) point 11.
