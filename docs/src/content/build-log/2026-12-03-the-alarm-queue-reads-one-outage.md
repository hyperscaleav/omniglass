---
title: "The alarm queue reads one outage, and health says it is impacted (#3102)"
date: 2026-12-03
refs: [3102, 2895, 2607]
---

Health is severity plus a structured cause. The health samples gain `cause` (`own` or `impacted`) and
`root_alarm_id`, written by the rollup on every non-healthy transition; a change of cause is a
transition, and the raise that roots a dependent's alarm recomputes the dependent in the same ordered
chain. Pure functions in `internal/health` decide a component's, a system's and a location's cause.
The health reads carry `cause` and `root_alarm` (scrubbed to the reader's component read) on the
explanation and each transition, and the health explanation's alarms carry their root. The console
groups consequences under their root in the fleet queue (a count that opens them in place), names the
root on each Why strip row, and reads "impacted by <root>" beside a health badge. No SLO math: the ADR
records how #2607 reads experienced and attributable availability and minutes lost by root from the
stored shape. A raise now costs a net two statements more than before the epic.

Review fixes: a component whose alarm an outage adopts, or the delivery tick roots, is marked in
`health_recompute_due` and recomputed by the rule sweep, rather than recomputed while its alarm row is
held; the cause is decided by what holds the owner at its health, so an incomplete slot under an
outage no longer reads own; the health header's since-when counts from the start of the current
health, past a change of cause; the cause columns carry no foreign key or index on the hot series.
