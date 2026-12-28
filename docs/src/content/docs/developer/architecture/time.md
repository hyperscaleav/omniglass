---
title: Time
description: "How time is handled: the server's periodic loops that act on time passing and the timestamp rules every lane follows."
sidebar:
  order: 305
---

Everything else in the pipeline is push-driven: a sample arrives, and something reacts. Time is the one
input that **arrives as nothing**. "Ten minutes have passed", "it is 8am on Monday" and above all "the
data has stopped" produce no inbound message, so nothing would ever react to them unless the platform
manufactures the reaction itself. This page covers how the server does that and the rules every
stored instant follows.

## A loop per job

Time-driven work is a goroutine with its own interval and its own deadline per pass. Every one keeps its
state in Postgres rows, so a restart loses nothing. Where a job runs depends on what it does:

- **A queue tick** (the calc tick, the notification tick and its snooze sweep, the table row expiry)
  runs on every server, and every queued job is taken `FOR UPDATE SKIP LOCKED`, so servers share the
  work without doing any of it twice.
- **A singleton job** (sample retention, the rule reconcile, the receipt prune, the check-in age, the
  command queue health, the single sign-on re-check, the outbound heartbeat, the worklist nudge
  forwarder and the switch port discovery pass) must run once per deployment, so it runs on **the clock**.
- **A per-server loop** (the settlement sweep with its rule sweep stamp, the sweep ages, the orphan
  count flush) reads or writes the state of the server running it, so each server runs its own.

The clock is a firing engine for code-declared periodic jobs
([ADR-0419](/developer/architecture/decisions/adr-0419/)). Each job's lease is one row in the Postgres
`lease` table, so a job runs on one server at a time. The database's own clock judges every lease: a
contender takes it only when it is released or past its expiry, in one statement, so no two hosts' wall
clocks are compared, and the holder stops acting two thirds of the lease (30 s) after its last renewal, before
any contender may take over. Each taking increments the row's epoch, a durable fencing token that a job's own
writes can check, so a holder frozen past its lease cannot write after a takeover. A job that missed its time
runs once, never once per missed interval. A job on the clock is idempotent. A server that stops hands its
leases straight to a survivor; after a crash a survivor takes a job within the lease plus a step (about 40 s
at most). A job that is long-running, such as the worklist nudge forwarder, runs until its context ends, which
is when the lease is lost or the clock stops, so only the holder listens. A job whose own precondition fails on
a server returns `clock.Release`: the clock releases the lease without recording a finish and holds that
server off it for one lease, so a healthier server takes the job within a step. A job that does not run at
every boot keeps its due time on the row: a server restarted inside the hour keeps sample retention's recorded
due time. The same holds for the rule reconcile, the receipt prune, switch port discovery and the heartbeat: each
runs when due, not once at every boot. The clock does not hold up boot: each job retries until the database is
reachable. A fire's outcome
goes to the server component's log lines, not an event row.

| loop | every | where | what time passing does |
|---|---|---|---|
| event rule sweep, with command settlement | 5 s | each server | fires or clears a rule whose [sustain](/concepts/health-and-alarms/alarms-actions/#judged-as-samples-land) has run out on an input that reports only on change; settles or times out [commands](/concepts/telemetry/commands/) |
| rule reconcile | 1 min | the clock | re-judges each rule's newest sample, and every trend rule's window, healing a missed decision; reads only the samples past marks stored in Postgres |
| calc tick | 1 s | queue | evaluates the [system event rules](/concepts/health-and-alarms/alarms-actions/#the-system_event_rule) that are due, a streak whose sustain has run out included, and serves pending [calc rule](/concepts/rules/calculations/#how-a-calc-rule-runs) marks, and marks owners whose windowed input has aged out or whose fold is due: a [calendar window's rollover](#calendar-rollover) and a growing span, at least each minute; once an hour, five minutes after the hour ends, it announces the hour closed to the folds' kept hours ([ADR-3103](/developer/architecture/decisions/adr-3103/)), retried a minute on if its drain times out |
| notification tick | 2 s | queue | sends due [notifications](/concepts/health-and-alarms/alarms-actions/#delivery-the-notification-row) and their retries, and ends expired [snoozes](/concepts/health-and-alarms/alarms-actions/#snooze-silencing-an-alarm-for-a-while), announcing an alarm still raised |
| outpost check-in age | 15 s | the clock | writes each claimed outpost's `checkin-age`, which `outpost-silent` reads |
| heard age | 15 s | the clock | writes `heard-age-ratio` on each service that only pushes, which [`not-heard`](/concepts/fleet/relationships/#when-a-service-goes-quiet) reads |
| record presence | 15 s | the clock | marks records not reported for their `record_every` as missing, and writes `listed-by-service`, which [`not-listed-by-service`](/concepts/fleet/relationships/#when-a-service-stops-listing-something) reads |
| record match | 5 s | the clock | finds the component or system each record [matches](/concepts/fleet/relationships/#when-a-driver-matches-its-records), and proposes the link |
| command queue health | 15 s | the clock | writes each outpost's command queue health on its platform component |
| sweep ages | 10 s | each server | writes each server's `rule-sweep-age`, which `rule-sweep-stalled` reads |
| receipt prune | 1 h | the clock | deletes telemetry receipts past their horizon |
| sample retention | 1 h, or 1 min while a lane is behind | the clock | drops and summarizes what has passed its window ([storage](/developer/architecture/storage/#what-a-retention-pass-reports)) |
| single sign-on re-check | the provider's recheck interval | the clock | redeems each link's refresh token, each link claimed in Postgres first |
| outbound heartbeat | the heartbeat interval | the clock | sends one beat per deployment, after a [liveness check](/developer/architecture/self-monitoring/#what-an-alarm-inside-the-platform-cannot-see) |
| worklist nudge forwarder | on change | the clock, long-running | forwards each announced worklist change to its outpost |
| switch port discovery | 1 min | the clock | opens and withdraws proposed switch port dependencies, never an edge |

The pattern that makes absence visible is the **age**: rather than a timer that fires when something
stops, a loop writes how long it has been since something happened, as an ordinary metric, and an
ordinary event rule fires when the age passes a line. `outpost-silent` (a check-in older than 90 s) and
`rule-sweep-stalled` (a sweep older than 30 s) are built that way, so silence raises an alarm through
the same machinery as any other signal.

**A sustain is timed by the server's clock when it evaluates a sample**, never by the sample's own timestamp, so
an outpost whose clock runs behind neither skips nor stretches a sustain. Which sample is newest is still
decided by its timestamp.

### A system rule's sustain runs from tick to tick

The calc tick evaluates the [system event rules](/concepts/health-and-alarms/alarms-actions/#the-system_event_rule)
last, after its other work, so how late in the second it reaches them changes from tick to tick. If a
sustain ran from the moment a busy tick got there, the quiet tick exactly one sustain later would get
there a few milliseconds too soon, and the rule would wait a whole second more. So both ends of the
sustain use the time the tick **was due to start**
([ADR-3534](/developer/architecture/decisions/adr-3534/)):

- **Which tick.** The newest one due when the system rules are reached. After a tick that ran for
  seconds, the next one counts from the second it starts in, not from the ones it missed.
- **Whose clock.** The database's. A server uses its own clock only to measure how long ago its tick was
  due, and takes that from the database's time, so a server with a wrong clock still times a sustain
  right. The due times stay whole seconds apart until the two clocks drift by about 20 ms, or the
  database's clock is set. Setting the server's own clock does not move them.
- **Another server takes over.** The sustain keeps its start, and ends on the new server's first tick due
  at or after its end.
- **What it costs.** Between ticks the sustain is never short. Counted from the moment the first tick
  reached the system rules, it can end sooner by as much as that tick ran late: usually a fraction of a
  second, always about a second at most.

A component rule's sustain does not work this way: it runs from the moment its sample was evaluated.

## Instants and timezones

Every stored instant is a `timestamptz`: UTC, aware of its zone. A sample's `ts` is the producer's
clock; the server stamps its own clock where that matters (a sustain, a batch receipt).

### A metric's timestamp is whole milliseconds

A metric sample's `ts` carries no digits below the millisecond, on `metric` and `metric_declared`, from
the outpost to the stored row (#1526):

- **The outpost** truncates every metric sample's `ts` to the millisecond as a batch leaves its spool,
  so no probe or driver has to remember to.
- **The ingest** truncates again before the row lands, rather than refusing, so a spool replayed from an
  older outpost lands instead of failing its batch.

The reason is the clock, not the storage. An outpost's clock is NTP-synced to a few milliseconds, so
microsecond digits are noise, and a raw row and the compacted block that later holds it (millisecond
offsets, #1265) then agree exactly. Two samples of one series may land in the same instant: there is no
unique key on `(series_id, ts)` ([ADR-0061](/developer/architecture/decisions/adr-0061/)), and ids tell them apart. The
property, event and log lanes keep their timestamps as sent.

## Standard windows

A figure read "over a month" or "over the last 30 days" needs an exact span, and nobody should work one
out by hand. The built-in standard windows (`internal/window`, #3103) are a fixed vocabulary, each
resolving to one half-open span `[start, end)` at an instant:

| Window | Span at now |
| --- | --- |
| `last_<N><unit>` | the last N minutes (`m`), hours (`h`) or days (`d`, each 24 hours) ending now |
| `day` | the local day containing now |
| `week`, `week(<weekday>)` | the local week containing now, starting Monday, or on the named weekday |
| `month`, `quarter`, `year` | the local calendar period containing now |
| `previous(<window>)` | the span immediately before the window's |

`over(<window>)` is the window itself, the spelling a rule reads naturally in (`over(month)`). A
calendar window takes an IANA zone (UTC when none is given) and rolls over at its local boundary; a
rolling window has no zone and no boundary. A local day is 23 or 25 hours across a daylight-saving
change, and where a change skips midnight (`America/Santiago`) the day starts at the instant it lands
on. Consecutive spans meet exactly: one span's end is the next one's start. There is no catalog of
custom calendars (a fiscal year, a business week) yet.

A window is resolved at the database clock's now, so every replica reads one clock. A rule folding a
window ([calculations](/concepts/rules/calculations/#windows-and-folds)) and the
[windowed read](/developer/architecture/views/) both take their span from it.

### Calendar rollover

A fold's value changes when a window rolls over or slides, and no sample arrives to say so. The calc tick
is what runs it: each computation writes `window_due_at` in the rule's state, the sooner of the window's next
boundary and a minute on, and the tick re-marks every owner whose due time has passed, as it does for a
`window_seconds` input whose oldest sample is leaving. A rolling window and a calendar one still running
are due each minute, since their covered part grows; a `previous(...)` calendar window is closed and is
due at its boundary alone. So a figure reads its new period within a minute of the boundary, in the
rule's zone. It rides the calc tick, since the clock has no schedule register yet
([ADR-0419](/developer/architecture/decisions/adr-0419/), [ADR-3174](/developer/architecture/decisions/adr-3174/)).

## Storage

Time has no table of its own: each loop's state is the row it works on (a streak, a calc mark, a
notification, a snooze), on that subsystem's page.

## Limits today

- **The clock has no schedule-row register** (bookings, [#412](https://github.com/hyperscaleav/omniglass/issues/412)) or armed-timer register (for-duration alarms, [#430](https://github.com/hyperscaleav/omniglass/issues/430)) yet: a recurring digest has nothing to run on, and a calendar-window rollover rides the calc tick's one-minute due time ([ADR-3174](/developer/architecture/decisions/adr-3174/)) until they exist.
- **No staleness or unknown for data.** A sample value does not age into a `stale` state and there is no `unknown` for an input never observed. Silence is visible only through the age metrics above (`outpost-silent`, `rule-sweep-stalled`). Tracked in [#2608](https://github.com/hyperscaleav/omniglass/issues/2608).
