---
title: "The console words a fire-and-forget command by its report (#1711)"
date: 2026-12-02
refs: [1711, 1630]
---

#1630 made a fire-and-forget command (`reboot`) wait on its outpost's execution report within a ten
minute delivery window, but the console still worded it as waiting on the next observation of its
target. Now a delivered one says the outpost has it and its report of carrying it out settles it, a
timed-out one names its delivery window, its countdown reads "delivery window closes in", and its
arc's third step reads "Carried out" rather than "Answered". The arc no longer special-cases
`settled_by: issue`, a value the server stopped writing in #1630. The words live in
`web/src/lib/commands.ts`, derived from `settle_mode`.
