---
title: "A table on an unreachable endpoint reads stale, not live (#2908)"
date: 2026-12-02
refs: [2908, 2887, 2877]
---

A table's `stale_since` came only from a read that ran and failed (#2887). An endpoint its gate holds
shut (the probe read it down twice, a disruptive command, a path upstream) attempts no read at all, so
no failure landed, the table stayed fresh, and a PDU unplugged in the lab left all four outlets reading
live while their last observed time aged.

The instance read now derives the staleness from the gate the outpost published
(`endpoint-rejection`): a table is stale from the earlier of its stored failure and the earliest
reason the gate holds, never from before the complete read that confirmed its rows. The rows stay live,
since a missing row needs a complete read without it (ADR-2877), and the console's existing stale
notice shows from the same field. When the gate opens the table reads fresh again; the next complete
read confirms the rows. A refusal (auth, a changed host key) names no instant in the published gate, so
it does not mark a table here.
