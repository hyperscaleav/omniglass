---
title: "The clock runs code-declared jobs on one server at a time, under a lease in Postgres"
date: 2026-12-05
status: Accepted
summary: "One firing engine, `internal/clock`, runs the platform's code-declared periodic jobs. Each job's lease is one row in the Postgres `lease` table, taken, renewed and released by single statements judged by the database's own clock, and its epoch (incremented on every taking, durable) is the fencing token. A job past due runs once (coalesce). A job returns `clock.Release` to give its lease up and let a healthier server take it. Every job on the clock is idempotent. Three registers are declared by origin: code-declared jobs (built), schedule rows (#412) and armed timers (#430). Sample retention is the first job. Amended (#3301): the lease store moved from the JetStream KV bucket `OG_CLOCK` to Postgres"
refs: [419, 3218, 3216, 3301]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [time](/developer/architecture/time/), [workers](/developer/architecture/workers/), [scaling](/developer/architecture/scaling/), [where state lives](/developer/architecture/state-placement/)
- **Decision:**
  1. **One engine for code-declared periodic jobs.**
     - `clock.Register(Job{Name, Every, Run})` declares a job. `Run` returns the wait until its next run, and zero means `Every`, so a job with a catch-up wait (sample retention, a minute when a lane is behind) keeps it.
     - A job runs on the server that holds its lease and on no other.
  2. **The lease is one row in Postgres.** (Amended, #3301: it was a key in a JetStream KV bucket.)
     - The `lease` table holds, per job, the holder, the epoch, the expiry, and when the job last ran and is next due. The clock reaches it through the Storage Gateway, and its API (`New`, `Register`, `Start`, `Stop`, `Fire`) did not change; only `Config` takes a lease store in place of JetStream.
     - Every decision is one SQL statement judged by the database's `now()`. A lease is taken when it has no row, is released (empty holder), or its expiry is past; it is renewed only by the holder under the epoch it took it with; a release empties the holder and keeps the epoch and the job's times.
  3. **The fencing token is the lease's epoch.** (Amended, #3301.)
     - Each taking increments the epoch and a release keeps it, so it is durable and strictly increasing across takings, restarts of the server and restarts of Postgres. `Fire.Token` carries it.
     - A consumer that fences a write checks the epoch in its own transaction: a holder frozen past its lease and resumed after a takeover fails the check. No job fences a write with it yet.
  4. **Takeover is judged by one clock, the database's.** (Amended, #3301: it was "never compares two hosts' wall clocks", done by watching a revision stand still.)
     - A contender and a holder never compare their own clocks: the expiry is stamped and read by the database's `now()` in the claiming statement, so skewed hosts agree on who holds a lease.
     - The holder renews every third of the duration and stops acting, cancelling its running job, when it has not renewed for two thirds of it, by its own monotonic clock. The holder lets go before any contender may take over.
     - Every database call a holder makes is cut off at its let-go deadline (two thirds of the lease after its last renewal was sent), and the holder wakes at that deadline, so a slow failing call cannot carry it past the point a contender may take over.
     - A pause longer than the lease (a frozen VM, a stopped process) can let a resumed holder's run overlap its successor's for a moment. Only a job that checks the epoch in its own writes is safe from that, which is why every job on the clock must be idempotent.
     - A graceful stop releases the lease, so a survivor takes it at once. After a crash, failover is bounded by the lease duration plus one step (10 s).
  5. **A missed fire is coalesced.**
     - The holder records `ran_at` and `next_at` on the row after each run, both by the database's clock (the wait is sent, `next_at` is `now()` plus it). A new or restarted holder reads them, and a job past due runs once, never once per missed interval.
     - A taker never trusts an inherited due time more than one interval ahead, nor a last-run time in the future, so a row written under a skewed clock cannot hold a job off. The clamp is part of the taking statement.
  6. **Losing the table costs one early run, never an outcome.**
     - The table holds only who holds a job and when it last ran, nothing derived from Postgres, so a restore has nothing to re-epoch beyond the epoch's own durability, and at worst a job runs once early or late. **Every job on the clock must be idempotent**: that is the rule for a code-declared job.
  7. **Three registers, split by origin.**
     - *Code-declared jobs* (built here): a periodic job the binary declares, missed fires coalesced.
     - *Schedule rows* (bookings, #412): an operator's row, a missed fire run only within its relevance window.
     - *Armed timers* (for-duration alarms, #430): a timer armed by a transition, fired late unconditionally.
     - The second and third are declared here and built by their first consumers.
  8. **A fire narrates itself in the platform component's log lines, not an event row.** The server platform component's housekeeping lane carries a fire's outcome.
  9. **Server-only.** Outpost credentials have no route to the lease table: an outpost's only door to the database is the bus, whose grants name no lease subject.
  10. **Sample retention is the first job.** It runs as `sample-retention`, every hour with its one-minute catch-up wait. The pass is unchanged ([ADR-0417](/developer/architecture/decisions/adr-0417/)), but its schedule is now the clock's: it no longer runs at every boot. A server restarted inside the hour keeps the recorded due time, a graceful stop hands the lease straight to a survivor, and after a crash the first pass waits out the lease (about 40 s at most). Its behind-lane flags are re-read from the store each time a server takes the lease.
  11. **The clock does not hold up the server's boot.** Each job's loop retries every step until it can reach the database, so a server whose database is briefly unreachable runs no job until it is, rather than refusing to start.
  12. **A job can give its lease up.** (Added, #3301.)
     - A `Run` that returns `clock.Release` asks the clock to release the job's lease, record nothing as finished (the row keeps its last run and next due time), and not seek that lease again for one lease duration by the server's own monotonic clock, so a healthier server takes the job within a step.
     - A job returns it when its own precondition fails on this server, such as the heartbeat's liveness gate. A run cancelled by a lost lease or a stop is never read as a release.
- **Context:** the server ran each periodic job as its own ticker loop, with no shared engine, no way for a second server to run a singleton job once, and no missed-fire policy, and each new background job added another loop. The clock was first built on a JetStream KV bucket (#3218 decision 2). The architect's round 4 on #3218 (2026-12-06) removed JetStream: leases, ownership and epochs live in Postgres, judged by the database clock, so the bus is core publish-subscribe only and the deployment has one store whose clock decides.
- **Not chosen:**
  - **A JetStream KV bucket (the original decision).** It needed a quorum of bus members to hold a lease, a monotonic-watch takeover to avoid comparing wall clocks, and a revision token that a recreated bucket or a crash could repeat. One statement against the database every server already needs gives a single judge of time and a token that survives restarts.
  - **Comparing a lease's expiry to the local wall clock.** Two hosts' clocks disagree, so a skewed contender would take a live lease. The database's clock is the one both read.
  - **Advisory locks.** A session lock vanishes with its connection with no durable epoch, so it cannot fence a write after a takeover.
