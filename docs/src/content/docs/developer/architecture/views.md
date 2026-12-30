---
title: Views
description: "How the read side for consumers no route was written for is built: a view binding reads samples inside the caller's scope, its history then its live tail from one cursor."
sidebar:
  order: 310
---

A page built into the console reads through typed routes written for it. A dashboard widget pointed at
any system, an agent's question, or a script's chart has no route written for it in advance, so it
reads through a **view binding**: the scoped read of the sample store, with its history at
`POST /views:run` and its live rows at `GET /views:watch`. A third read, `GET /views/windowed-value`,
answers one key period over period without a binding ([below](#a-value-period-over-period)).
All three are in the [API reference](/reference/api/); this page is how they behave.

## Bindings: the scoped read of the sample store

A binding names four things:

- **a primitive**: `metric` or `property`, answered as a series per entity, key and instance; or
  `event` or `log`, answered as rows, newest first, a page at a time;
- **an entity selector**: literal `refs` (names, uuids or dotted addresses), or a `kind` (component or
  system) and a filter (a system's members, a product's components, a system type's systems);
- **the keys**: the metric, property or event type names to read;
- **a range**: `from` and `to`, or `window_seconds` back from now.

An optional `step_seconds` answers a metric or property as an epoch-aligned grid of buckets instead
of raw points. A metric bucket carries `count`, `min`, `max`, `avg` and `last`, so the renderer picks
the aggregate. A step that is a whole number of hours and reaches past raw retention reads the older
hours from the hourly trends ([storage](/developer/architecture/storage/)).

A read too large to answer whole (past 200 entities, 20,000 raw points or 5,000 buckets) is a 422
naming the limit, never a silently truncated answer.

## History and live meet at a cursor

Every sample the server lands is also committed, in the same write, to an in-memory **tail**: an
ordered log of recent commits with a cursor (`internal/tail`). `/views:run` reads every binding from one
snapshot and answers the cursor it was taken at; `/views:watch` takes each binding with its cursor and
streams only what came after. A sample is in the history or on the stream, never both and never
neither, which is what a live chart needs to stay right without a reload.

One stream carries up to 32 bindings, as server-sent events:

- a `rows` event carries each binding's new rows, its id the cursor after them;
- a `mark` event moves an idle stream's position every 15 seconds;
- a reconnect that sends its last id back (`Last-Event-ID`) resumes every binding with nothing repeated;
- a `reset` names a binding whose cursor the tail no longer holds, and ends the stream, so its reader
  runs the history again.

The same stream carries **changed notices** for the `topics` a watch names
([ADR-2731](/developer/architecture/decisions/adr-2731/)). A topic is `kind:ref`, one of three kinds:

| Kind | Needs | A notice says |
| --- | --- | --- |
| `component:<ref>` | `component:read` | its health was worked out again (every alarm, slot and member change does that), or an alarm it lists was acknowledged, snoozed or unsnoozed, or its snooze ran out |
| `system:<ref>` | `system:read` | the same, for the system |
| `outpost:<name>` | `outpost:read`, all-scope | an endpoint was created on it, deleted from it, or moved onto or off it; an endpoint's reachability changed; or the outpost itself changed (enrolled, its label, location or tags, the release it reports) |

An outpost topic is never noted by a heartbeat or by an endpoint's last-seen stamp, and a reachability
that did not change writes nothing, so steady collection sends no notice at all. Whether an endpoint is
stale is time passing, not a write: the page works it out on its own clock.
A write lands a notice on the tail's change lane once its transaction commits, and a `changed` event
names the topic, at most once each 250 ms per stream. It carries no data; the reader refetches the route it reads.
The topics resume from the stream's last event id (`topics_cursor`, or `Last-Event-ID`), and one the
tail no longer holds is a `reset` with `topics: true`.
A topic that does not resolve (its entity deleted, its name now shared by several, or out of the
caller's scope, which the stream cannot tell apart) does not refuse the watch: the stream drops it,
names it in one `gone` event after the opening `mark`, and keeps every other topic and binding live.
The reader refetches what shows the topic once, its route answers why, and stops following it.

A property value that is read again and has not changed stores nothing and moves no topic, only the time it was
last observed. A watch that shows that time names the topic in `observed` too (`component:<ref>` or
`system:<ref>`, each also in `topics`, so it takes no topic of its own)
([ADR-4433](/developer/architecture/decisions/adr-4433/)). The server then says `observed`, naming the
topic, when one of its property values is read again, at most once each 30 seconds a topic. A metric
that is read again sends none. A system topic also
hears its members' values, those the caller may read, and names only the system. It carries no value
and no time; the reader reads again the route it already reads. An `observed` event has no id and does
not resume: one that is missed only leaves an age older than it is until the next read of the value.
The word reaches every server over the bus, and each keeps only what its own open streams follow.

The tail holds the newest 4,096 commits or 64 MiB of rows, and nothing older than two minutes, whichever
is least, so a burst cannot grow it without bound and a quiet hour does not fill it. The two minutes are the
resume window:
the console's hub retries within 30 seconds and a watch that ends at its lifetime reconnects at once, so a
stream that comes back inside the window resumes with no gap, and one that was away longer gets a `reset` and
reads history again. The 64 MiB counts what the ring holds, each commit's slice at its capacity. It is the server's own ingest landing: a value a rule or a calc derives is not on it,
and a second server does not see the first's commits.

## A value, period over period

`GET /views/windowed-value` reads one key on one owner this period against the last, from the samples
already recorded: the owner (`kind` component or system, and `ref`), the `key` (a name or id, a property
looked for first and then a metric, as a [calc rule](/concepts/rules/calculations/) names an input), a
`window` and an optional IANA `zone`. The window is one of the standard windows (`last_30d`, `month`,
`previous(week)`, ...) and a calendar one resolves in the zone (UTC when none is given). `default` is
refused with a 422 at `window`: it names a rule owner's default window, which a calc rule resolves per
owner through the variable cascade, so a read names the window it means.

The answer carries the window as it was read (its canonical form and zone), `now` from the database
clock, the `current_span` and `previous_span` (each `start` inclusive, `end` exclusive, the second ending
where the first begins), and:

- `current`: the key's value on the owner's aggregate instance as of the earlier of the current span's
  end and now: the newest observed or calculated sample at or before it, with the instant it was recorded;
- `previous`: its value as of the previous span's end, the newest sample before it;
- `change`: `current` minus `previous`, present only for a number with both.

A value is the newest sample before the instant whatever its age, because a steady value is recorded only
when it changes: a value last written before the previous span began still held at its end. A text or bool
key has `current` and `previous` and no `change`. Nothing is stored for the read and no rule computes twice.

What a key can answer for is what its storage tier still holds, and `covered_from` is the earliest instant
it does: an absent `previous` for an instant before `covered_from` was pruned, one after it was never
recorded. A metric's samples come through the series read, and an observed metric's older instants come from
its hourly trend, the last value of the newest hour that ended by the instant (`from_trend`, its `at` the
hour's start), so its reach is `retention.trend_days`. A calculated metric is not trended, so a window whose
spans reach past its raw retention (`retention.metric_days`, or the type's own) is a 422 naming the limit, for
example that `month` reaches 63 days while the samples are kept 14. A property reaches back as far as
`retention.property_days`.

The read needs `view:read` and the owner kind's read, and the owner resolves inside that read's scope, an
owner outside it the same 404 as one that does not exist.

## Scope

All three routes need `view:read`. `/views:run` and `/views:watch` also need, for each binding and each
component or system topic, its kind's read (`component:read` or `system:read`) and resolve inside that read's
[scope](/concepts/access/identity-access/). An outpost topic needs `outpost:read` with an all scope, as an
outpost is fleet-wide. `/views/windowed-value` needs the read of its one owner's kind and
resolves that owner inside the same scope, an owner outside it the same 404. A filter
selector resolves to the entities the caller can see; a literal ref outside the scope is the same 404
as one that does not exist. A topic outside the scope is the same `gone` event as one that does not exist.

A stream resolves its selectors once, when it opens, so it is bounded to keep that answer fresh: it
ends after 15 minutes, and on each 15 second heartbeat it rechecks its caller, ending once the session
no longer resolves or the caller's grants changed. The client reconnects from its cursor at once, and
the reconnect authenticates and resolves again. One user holds at most 16 watches open, 1,024 across
the server; past either, opening one is a 429.

## Who reads through it

- **The console**: `createViewBinding` (`web/src/lib/binding.ts`) reads a binding's history through
  the router's read cache and subscribes it to the tab's one hub (`web/src/lib/live.ts`), which opens as few
  watches as hold the page's bindings and its topics. Platform health's sparklines are bindings, and
  the system page's health, slots and members follow its topic through `liveRead`
  ([UI](/developer/architecture/ui/)).
- **The CLI**: `omniglass view run` and `omniglass view watch`, generated from the routes.
- **A dashboard**: each widget of a [stored dashboard](/developer/architecture/dashboards/) keeps the
  binding it reads by, and whoever opens it runs that binding in their own scope.
- **An agent**: `run-views` on the [MCP tools](/reference/mcp/) catalog, under the agent's token and
  scope like any other call.

## Limits today

- **No named or saved views.** A consumer sends the whole binding query each time to `POST /views:run`. There is no shipped or operator-saved view to run by id. Tracked in [#2051](https://github.com/hyperscaleav/omniglass/issues/2051).
- **No fleet query tool.** An agent reaches the binding through its generated `run-views` tool, with no dedicated fleet query tool or analytics skill over it. Tracked in [#2050](https://github.com/hyperscaleav/omniglass/issues/2050).
