---
title: "A plain label waits for the review in flight instead of failing the check (#2839)"
date: 2026-12-02
refs: [2839]
---

A label other than `review:deep` re-reads the reviewer's verdict in its own concurrency group. Added seconds
after a PR opened (the demo flow adds `run:demo`), it read the PR's reviews before the first review existed,
blocked, and left a failed `agent-review` run on a head whose real review went green. The `plan` job now waits
for the review run in flight (`agent-trust.sh settle`, 40 minutes at most) and reads the verdict after. Chosen
over ending the run neutral or skipped (a second check run of the same name on the head, whose effect on the
required check is not ours to settle) and over not starting the run (the workflow trigger cannot filter by label,
so it would be a skipped run all the same). A head with no review and no run on the way to one still fails.
