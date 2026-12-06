---
title: "Control-plane requests are taken by one server, and the command pull claims its rows"
date: 2026-12-05
status: Accepted
summary: "On a shared bus the worklist, heartbeat, command pull, command status and the sim list's reply are queue subscriptions, so one server takes each request; a subject whose handler only fills per-server memory that every server's API reads (the sim hits, the sim list's registry record) stays a plain subscription. The command pull claims its rows FOR UPDATE SKIP LOCKED, so a retry on a second server never holds a second claim on a command."
refs: [3266, 3218, 81]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [messaging](/developer/architecture/messaging/), [production](/deployment/production/)
- **Decision:**
  1. **One rule per subject.** A handler that writes to Postgres or replies is a queue subscription in the
     one group `omniglass-server`, so one server takes each request: the worklist pull, the heartbeat, the
     command pull, the command status and the sim list's reply. A handler that only fills this server's
     in-memory state, which the API on every server reads, is a plain subscription, so every server hears
     it: the sim hits and the sim list's registry record. The sim list is both, so it is subscribed twice.
  2. **The command pull claims its rows.** The stamp that marks commands dispatched takes the due rows
     `FOR UPDATE SKIP LOCKED` and re-checks the pull's own due rule on the locked row, in the same
     statement, and the pull delivers only the rows it claimed. Two pulls for one outpost at once (a retry
     landing on a second server) hold at most one claim per command between them, whether or not the queue
     group routed both requests to one server. A claimed command whose reply never reaches the outpost (a
     request that timed out, a server lost after its commit) is redelivered after the redelivery wait (30 s),
     and the outpost's memory of each command's outcome makes the repeat harmless. A pull that loses the claim
     returns without the command; if the winner's reply was lost (the outpost's request had already timed
     out), the command waits out the redelivery wait. That is the accepted cost: a rare timeout race now costs
     latency where it used to cost a harmless duplicate.
- **Context:** [ADR-0081](/developer/architecture/decisions/adr-0081/) named the worklist and heartbeat consumers
  singletons by construction and deferred their HA fork (queue groups versus worklist reassignment) to the
  day a second server existed. [ADR-3267](/developer/architecture/decisions/adr-3267/) is that day: on a shared bus a
  plain subscription delivers every request to every server, so an outpost got one reply per server and one
  heartbeat write per server. Queue groups resolve the fork: they need no assignment table and need no
  state to hand over when a server stops: any server takes the next request. A server that stops drops any
  control-plane message already buffered to it (a heartbeat, a command status); the outpost's next heartbeat,
  and the command's redelivery with the outpost's outcome memory, recover it. Worklist reassignment was rejected as state to keep and move for no gain,
  since any server can build any outpost's worklist from Postgres. The queue group alone does not make the
  command pull safe: a pull the outpost retries after a timeout can reach a second server while the first
  is still stamping, and a read followed by an unlocked mark claims the command twice, so the claim is the
  guarantee and the queue group the economy. A queue group for the sim hits was rejected because it would
  leave all but one server's registry without them, and the console on that server would read a simulator
  as silent.
- **Amended (#3303):** the command status no longer drops with a stopping server. [ADR-3300](/developer/architecture/decisions/adr-3300/) makes it a request the server answers after it has recorded it, in this queue group, and the outpost sends it again until it is answered; the queue group and the claim stand.
