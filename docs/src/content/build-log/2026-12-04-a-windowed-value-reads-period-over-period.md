---
title: "A windowed value reads period over period (#3173)"
date: 2026-12-04
refs: [3173, 3103]
---

The seventh slice of named windows (#3103) reads a figure against its previous period without a second
rule. A new views read, `GET /views/windowed-value`, takes an owner (a component or a system), a key (a
metric or a property, named as a calc rule's input names it), a standard window and an optional zone, and
answers both spans, the key's value as of the current span's end (or now) and of the previous span's end,
each with the instant it was recorded, and their change for a number. It is computed at read time from the
recorded series, as the architect ruled: nothing is stored and no output key is duplicated. A previous span
with nothing recorded before its end answers no previous and no change. A value is the newest sample before
the instant of any age, since a steady output is written only when it changes. The route is gated by
`view:read` and the owner kind's read, and the owner resolves inside that read's scope, an out-of-scope
owner the usual 404. The read is tier-aware: an observed metric's instants older than its raw samples come from its hourly
trend, a calculated metric's window that reaches past its raw retention is refused naming the limit, and
`covered_from` says the earliest instant the key's tier holds, so a pruned absence reads differently from a
never-recorded one. The as-of sample is a bounded read beside the newest-sample read, never a sort of a range.
