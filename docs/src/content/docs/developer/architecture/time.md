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

Time-driven work runs as independent loops on each server, each a goroutine with its own interval and
its own deadline per pass. Every one keeps its state in Postgres rows, so a restart loses nothing, and
every queued job is taken `FOR UPDATE SKIP LOCKED`, so replicas share the work without doing any of it
twice.

| loop | every | what time passing does |
|---|---|---|
| event rule sweep, with command settlement | 5 s | fires or clears a rule whose [sustain](/concepts/health-and-alarms/alarms-actions/#judged-as-samples-land) has run out on an input that reports only on change; settles or times out [commands](/concepts/telemetry/commands/) |
| rule reconcile | 1 min | re-judges each rule's newest sample, and every trend rule's window, healing a missed decision |
| calc tick | 1 s | drains pending [calc rule](/concepts/rules/calculations/#how-a-calc-rule-runs) marks, and marks owners whose windowed input has aged out or whose fold is due: a [calendar window's rollover](#calendar-rollover) and a growing span, at least each minute; once an hour, five minutes after the hour ends, it announces the hour closed to the folds' kept hours ([ADR-3103](/developer/architecture/decisions/adr-3103/)), retried a minute on if its drain times out |
| notification tick | 2 s | sends due [notifications](/concepts/health-and-alarms/alarms-actions/#delivery-the-notification-row) and their retries, and ends expired [snoozes](/concepts/health-and-alarms/alarms-actions/#snooze-silencing-an-alarm-for-a-while), announcing an alarm still raised |
| outpost check-in age | 15 s | writes each claimed outpost's `checkin-age`, which `outpost-silent` reads |
| sweep ages | 10 s | writes each server's `rule-sweep-age`, which `rule-sweep-stalled` reads |
| sample retention | 1 h | drops and summarizes what has passed its window ([storage](/developer/architecture/storage/#what-a-retention-pass-reports)) |

The pattern that makes absence visible is the **age**: rather than a timer that fires when something
stops, a loop writes how long it has been since something happened, as an ordinary metric, and an
ordinary event rule fires when the age passes a line. `outpost-silent` (a check-in older than 90 s) and
`rule-sweep-stalled` (a sweep older than 30 s) are built that way, so silence raises an alarm through
the same machinery as any other signal.

**A sustain is timed by the server's receipt of each sample**, never by the sample's own timestamp, so
an outpost whose clock runs behind neither skips nor stretches a sustain. Which sample is newest is still
decided by its timestamp.

## Instants and timezones

Every stored instant is a `timestamptz`: UTC, aware of its zone. A sample's `ts` is the producer's
clock; the server stamps its own receipt where that matters (a sustain, a batch receipt).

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
rule's zone. It rides the calc tick, ahead of the shared schedule
[#419](https://github.com/hyperscaleav/omniglass/issues/419) will give every loop
([ADR-3174](/developer/architecture/decisions/adr-3174/)).

## Storage

Time has no table of its own: each loop's state is the row it works on (a streak, a calc mark, a
notification, a snooze), on that subsystem's page.

## Limits today

- **Separate loops.** Each time-driven job is its own loop with its own interval, and there is no shared schedule or timer store: a recurring digest has nothing to run on, and a calendar-window rollover rides the calc tick's one-minute due time ([ADR-3174](/developer/architecture/decisions/adr-3174/)) until one exists. Tracked in [#419](https://github.com/hyperscaleav/omniglass/issues/419).
- **No staleness or unknown for data.** A sample value does not age into a `stale` state and there is no `unknown` for an input never observed. Silence is visible only through the age metrics above (`outpost-silent`, `rule-sweep-stalled`). Tracked in [#2608](https://github.com/hyperscaleav/omniglass/issues/2608).
