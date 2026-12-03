---
title: "The probe budgets layout shift on load only (#1973)"
date: 2026-12-03
refs: [1973]
---

The `fix-a-refused-probe` walkthrough scored 0.107 against the 0.1 layout-shift budget, but after
the load shift was fixed the remainder came about nine seconds in, after the final Save, when live
data the operator caused landed under an open drawer and the metrics grid grew. Reserving height
does not hold that, and it is not the page jumping while it loads. Per the architect's ruling, the
probe now scores layout shift per page load: it keeps each shift entry with its time, marks the
first input the replay makes on a document, and scores only the shifts before it (`loadShift` in
`web/e2e/digestlib.mjs`). A walkthrough's `goto` step starts a new load and a new score; the digest
names the step in the finding. Regression tests in `web/src/probe-digest.test.ts`: a load shift
under budget followed by a user-caused shift passes, and a load shift over budget still fails.
