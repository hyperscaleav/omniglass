---
title: "The console follows state over its one live stream, and polling is guarded out"
date: 2026-11-26
status: Accepted
summary: "Each console tab holds one /views:watch stream. Beside the view bindings' rows it carries changed notices for the topics the page follows (a component, a system or, since #3579, an outpost), published on the tail's change lane after the write commits, resolved in scope at connect, and coalesced per topic. A notice is an invalidation: liveQuery refetches the typed route. A vitest guard bars polling from web/src, with a list of the files still polling that only shrinks. Diverges from the issue: the notices ride the tail's ring as a lane, not a sibling ring, and collection topics wait for a later slice."
refs: [2731, 2724, 1830, 2732, 3579]
---

- **Date:** 2026-11-26 | **Status:** Accepted | **Pages:** [UI](/developer/architecture/ui/), [API](/developer/architecture/api/), [views](/developer/architecture/views/), [outposts and reachability](/user-guide/collection/outposts/)
- **Context:** The console polled: 48 `refetchInterval` reads across 27 files, every 1 to 60 s. A
  component page made about 90 requests a minute, each an auth query and a data query, nearly all
  answering "nothing changed", and showed data up to 5 s old. ADR-1830 had already given each tab one
  multiplexed stream, carrying only ingest rows.
- **Decision:**
  1. **One stream per tab, widened, not a second one.** `/views:watch` takes `topics` (comma separated
     `kind:ref`, a component, a system or, since point 12, an outpost, at most 32) beside `bindings`,
     and either alone is a valid watch. A `changed` event names a topic a write moved:
     `{"topic":"system:<ref>","kind":"system","id":"<uuid>","op":"update","v":<seq>}`. It carries no data:
     the client refetches through the typed route it already reads, so authorization, redaction and the
     response's shape stay on that route. `/live` was not added: the watch already had the cursor, the
     resume, the scope and the per-user cap.
  2. **The change lane rides the tail.** A notice is a row on the tail's ring (`tail.LaneChange`), not a
     ring of its own, so a stream has one position: its event id resumes the bindings and the topics
     alike, and a position the ring no longer holds is a `reset` (with `topics: true`) for both. A
     notice publishes after the transaction that wrote it commits, never before: the write chokepoint
     notes the entity on its transaction's connection, and a pgx query tracer on every pool connection
     publishes what that connection noted when it sees the commit, and drops it on a rollback. That is
     the one place every transaction's commit is visible, whoever began it. In-process, as the tail is;
     not Postgres `NOTIFY`, which takes a commit-time global lock under write load.
  3. **The chokepoint is the health recompute.** Every write that moves a system's health, its slots or
     its members recomputes the system, so the recompute names the system (and each component it
     recomputes), whether or not the verdict moved: a slot assigned to a healthy member changes the
     page without changing the health.
  4. **Scope at connect, never a fleet-sized set.** Each topic needs its kind's read and resolves inside
     that read's scope at connect, as a binding's literal ref does: one out of scope reads the same as
     one that does not exist, so a stream never names an entity its caller cannot read. A stream holds
     the topics it named, not its caller's scope.
  5. **Coalesced per topic.** A stream names a topic at most once each 250 ms: the first notice goes
     out at once, the rest of a burst waits and goes out as the newest at the window's end. While one
     waits, no event carries the stream's position as its id, so a reconnect from any id misses no
     change and repeats none. Rows never wait (a storm across several topics could hold them for good):
     sent while a notice waits, a rows event carries its cursor only in its body, which is what a
     binding resumes from.
  6. **The console resumes from `topics_cursor`.** A reconnecting EventSource's `Last-Event-ID` resumes
     the topics, but the console passes `topics_cursor` instead, because `Last-Event-ID` would also move
     a newly joined binding past its history's cursor. A stream opened with no position refetches what
     was read before it opened, the one window a notice could not cover.
  7. **The hub owns the connection.** `liveQuery` (`web/src/lib/live.ts`) is `useQuery` with `topics`,
     refetching on a notice (debounced 250 ms) and on a reset. **Amended (#3446):** on Solid 2 it is
     `liveRead`, the router's `liveQuery` over the same hub, read with `useRead`
     ([ADR-3446](/developer/architecture/decisions/adr-3446/)); the hub and the stream are unchanged. The hub reconnects with jittered
     exponential backoff (1 s doubling to 30 s), closes the stream in a tab hidden 30 s and resumes it on
     focus, and refreshes every 30 s only while no stream delivers (a refused open, the per-user cap, no
     first event within 10 s behind a buffering proxy).
  8. **Stream hygiene.** Every SSE route sends `X-Accel-Buffering: no` and sets a 10 s write deadline
     before each send, so a client that stops reading ends the stream rather than parking its goroutine.
     The watch also sends `retry:` and, on server shutdown (`RegisterOnShutdown`), ends each stream with
     a final `mark`. The omnibot run is a POST no EventSource reconnects and AG-UI has no mark, so it
     takes the header and the deadline and keeps its own end.
  9. **The guard.** `web/src/polling-guard.test.ts` fails on `refetchInterval`, `setInterval`,
     `new EventSource`, and a `setTimeout` that reads or re-schedules itself, outside `lib/clock.ts`
     (the UI tick) and `lib/live.ts`. **Amended (#3446):** `lib/read.ts` is allowed too, since the
     shared read primitive holds the retry backoff and the timer behind a `refetchInterval`, which only
     the files on the allowlist may ask for
     ([ADR-3446](/developer/architecture/decisions/adr-3446/)). `web/src/polling-allowlist.json` names the files still polling: a
     file not on it that polls fails, and one on it that no longer polls fails, so the list only shrinks.
  10. **Notices publish only while a stream follows topics.** Change notices share the tail's ring, so
     a recompute storm (an alarm storm, a fleet-wide ingest) with no topic follower would land a commit per
     recompute and evict sample rows, resetting every chart binding's cursor. The hub counts the streams
     following topics (`FollowChanges`, taken before the stream's position so no later change is missed)
     and `PublishChanges` drops a notice while the count is zero. We chose this over a second bounded
     ring because it keeps one cursor per stream (point 2); while someone does follow topics, a storm still
     shares the ring, bounded by the one-notice-per-topic-per-window coalescing on the send side only.
     A notice dropped is remembered (`ChangesDroppedSince`), so a topics cursor resumed across one, the gap of a reconnect with no other page open, resets and the client refetches instead of trusting a silence.
  11. **A topic that stops resolving is dropped, not a refusal (#2734).** Resolving a topic at connect
     first refused the whole stream with that topic's 404, so a system deleted (or its name made
     ambiguous) while a page followed it dropped every other topic and binding on the tab to the hub's
     30 s fallback until the page left. The watch now drops a topic that does not resolve and names it in
     one `gone` event (`{"topics":["system:<ref>"]}`) after the opening `mark`, and the stream stays open.
     An absent, an ambiguous and an out-of-scope topic are the one answer, so nothing leaks. We chose this
     over the hub inferring the refused topic from a 404 because the stream, not the client, holds the
     scope. `liveQuery` refetches a gone topic's query once (its route answers the 404 the page already
     shows) and the hub leaves it off every later connection. A topics-only watch whose topics all drop
     opens and carries nothing. Bindings keep the 404: a binding's ref is part of what a chart reads.
  12. **The outpost topic (#3579).** `outpost:<name>` is a third topic kind, so an outpost's detail
     follows what it collects. It needs `outpost:read`, resolves in that read's scope (all or nothing, as
     an outpost is fleet-wide), and one that does not resolve is dropped and named `gone`, as point 11
     says. It is noted at three chokepoints. **What it collects:** every write that changes an outpost's
     worklist already announces the outpost to the bus (ADR-1945), so that announcement notes each
     outpost on the change lane too: an endpoint created, deleted or moved onto or off it, and a task
     derived or dropped. The announcement is a superset (a secret or a driver spec edit announces the
     outposts it might touch), which costs a page a spare refetch, never a missed one. **Reachability:**
     the property write notes the outpost collecting an endpoint whose `endpoint-reachable` row passed
     the transition guard, so a reachability that did not change notes nothing. **The outpost itself:**
     enroll, claim, an edit of its label, location or description, a tag set or removed on it, a delete,
     and a heartbeat that reports a different release. A heartbeat on the same release, and an
     endpoint's last-seen stamp, note nothing: either would fill the ring with stamps. Staleness is time
     passing, so no notice says it: the read carries the freshness window (`fresh_for_seconds`) and the
     console turns an endpoint stale on its own clock (`lib/clock.ts`). We noted at the worklist
     announcement rather than at each endpoint, placement and task write because it is already the one
     place every such writer names the outposts it touched (#1997); a write path added later is noted
     the day it announces.
- **Divergence from the issue:** the issue drew the change hub as a sibling of the tail ring; one ring
  keeps one cursor per stream (point 2). Collection topics (a scoped list, at most once a second) are not
  in this slice: the system page needs entity topics only, and #2732 tracks them.
- **Consequences:** the system page's health, slots, members and alarm history no longer poll; the
  remaining pages move in later slices, most requests saved first, each taking its files off the list.
  A second server does not see the first's notices, as with the tail. The heartbeat still makes one
  auth query a stream each 15 s; an in-memory access epoch is a follow-up.
