---
title: "The clock runs code-declared jobs on one server at a time, under a lease in JetStream KV"
date: 2026-12-05
status: Accepted
summary: "One firing engine, `internal/clock`, runs the platform's code-declared periodic jobs. Each job's lease is one key in the JetStream KV bucket `OG_CLOCK`, taken by create and renewed or taken over by compare-and-swap on the key's revision, which is also the fencing token. A contender takes a lease only after watching the same revision unchanged for the lease duration by its own monotonic clock, so no two hosts' wall clocks are compared. A job past due runs once (coalesce). Losing the bucket costs one early run, so every job on the clock is idempotent. Three registers are declared by origin: code-declared jobs (built), schedule rows (#412) and armed timers (#430). Sample retention is the first job"
refs: [419, 3218, 3216]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [time](/developer/architecture/time/), [workers](/developer/architecture/workers/), [scaling](/developer/architecture/scaling/), [where state lives](/developer/architecture/state-placement/)
- **Decision:**
  1. **One engine for code-declared periodic jobs.**
     - `clock.Register(Job{Name, Every, Run})` declares a job. `Run` returns the wait until its next run, and zero means `Every`, so a job with a catch-up wait (sample retention, a minute when a lane is behind) keeps it.
     - A job runs on the server that holds its lease and on no other.
  2. **The lease is one key in a JetStream KV bucket.**
     - The bucket is `OG_CLOCK`: history 1, file storage, a value at most 1 KiB, the bucket at most 1 MiB, one replica today. The bus cluster (#3267) raises the replica count and nothing in the clock changes.
     - A lease is taken by `Create` (it fails if the key is held) and renewed or taken over by `Update` on the key's last revision, a compare-and-swap through the bucket's leader (ADR-3216).
  3. **The fencing token is the KV revision of the write that took the lease.**
     - It is greater for each later taking of the same job while the bucket keeps its writes. A recreated bucket restarts it, and a bus crash can lose the newest writes (JetStream file storage syncs to disk every two minutes by default), so the revision can repeat.
     - A consumer that fences Postgres writes with it must therefore not rely on it alone: KV never decides an outcome alone (ADR-3216). No job fences a write with it yet.
  4. **Takeover never compares two hosts' wall clocks.**
     - A contender takes a lease only after watching the same revision unchanged for the lease duration (30 s by default) by its own monotonic clock.
     - The holder renews every third of the duration and stops acting, cancelling its running job, when it has not renewed for two thirds of it. The holder lets go before any contender may take over.
     - Every write a holder sends is cut off at its let-go deadline (two thirds of the lease after its last renewal was sent), and the holder wakes at that deadline, so a slow failing write cannot carry it past the point a contender may take over.
     - A pause longer than the lease (a frozen VM, a stopped process) can let a resumed holder's run overlap its successor's for a moment. Only a job that checks the fencing token in its own writes is safe from that, which is why every job on the clock must be idempotent.
     - A graceful stop releases the lease, so a survivor takes it at once. After a crash, failover is bounded by the lease duration plus one step (10 s).
  5. **A missed fire is coalesced.**
     - The holder writes `ran_at` and `next_at` on the key after each run. A new or restarted holder reads them, and a job past due runs once, never once per missed interval.
     - A due time comes from the previous holder's wall clock, so small skew shifts a run by the skew. A taker never trusts an inherited due time more than one interval ahead of its own clock, nor a last-run time in its future, so a host far ahead cannot hold a job off.
  6. **Losing the bucket costs one early run, never an outcome.**
     - The bucket holds only who holds a job and when it last ran, nothing derived from Postgres. A restore therefore has nothing to re-epoch (ADR-3216 point 5), and at worst a job runs once early or late.
     - If the bucket is lost the clock recreates it and each job runs once early. **Every job on the clock must be idempotent**: that is the rule for a code-declared job.
  7. **Three registers, split by origin.**
     - *Code-declared jobs* (built here): a periodic job the binary declares, missed fires coalesced.
     - *Schedule rows* (bookings, #412): an operator's row, a missed fire run only within its relevance window.
     - *Armed timers* (for-duration alarms, #430): a timer armed by a transition, fired late unconditionally.
     - The second and third are declared here and built by their first consumers.
  8. **A fire narrates itself in the platform component's log lines, not an event row.** The server platform component's housekeeping lane carries a fire's outcome.
  9. **Server-only.** Outpost credentials cannot reach the bucket: their grants are an allow-list with no `$JS` or `$KV` subjects.
  10. **Sample retention is the first job.** It runs as `sample-retention`, every hour with its one-minute catch-up wait. The pass is unchanged ([ADR-0417](/developer/architecture/decisions/adr-0417/)), but its schedule is now the clock's: it no longer runs at every boot. A server restarted inside the hour keeps the recorded due time, a graceful stop hands the lease straight to a survivor, and after a crash the first pass waits out the lease (about 40 s at most). Its behind-lane flags are re-read from the store each time a server takes the lease. The other loops keep running on every server and move in #3268.
  11. **The clock does not hold up the server's boot.** Each job's loop opens or creates the bucket itself and retries every step, so a server whose bus is not ready runs no job until it is, rather than refusing to start.
- **Context:** the server ran each periodic job as its own ticker loop, with no shared engine, no way for a second server to run a singleton job once, and no missed-fire policy, and each new background job added another loop. #3218 decision 2 put leases and ownership in JetStream KV, so the clock was built on the bus every server already embeds.
- **Known limit:** the bucket's size is not yet reported on platform health (#3279).
- **Not chosen:**
  - **A Postgres `clock_lease` row.** The first spec named it. Decision 2 of #3218 put leases and ownership in JetStream KV, one mechanism with keyed ownership (#3269), so a second lease store would split coordination across two systems. The Postgres row stays the named fallback if the bus were unavailable, and is not built.
  - **Comparing a lease's expiry to the local wall clock.** Two hosts' clocks disagree, so a skewed contender would take a live lease. Watching a revision stand still by one's own monotonic clock needs no agreement.
