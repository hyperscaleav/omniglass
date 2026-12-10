---
title: "The console reads through router query() and liveRead, followed with useRead"
date: 2026-12-10
status: Accepted
summary: "On Solid 2 the router's `query()` is the console's only read cache and TanStack Query is gone. A component follows a read with `useRead`, which applies each answer from an effect so a read in flight holds nothing else on the page. Live reads are `liveRead` over the tab's one stream; writes call `revalidate`"
refs: [3446, 2595, 2731, 2742]
---

- **Date:** 2026-12-10 | **Status:** Accepted | **Pages:** [UI](/developer/architecture/ui/)
- **Decision:** The console runs on Solid 2 and router 2. Every server read is a router `query()`
  declared in `web/src/lib/` next to its fetch function, and the router's cache is the only one: an
  answer is kept while a component reads it, five seconds after, and three minutes for the back and
  forward buttons. A live read is `liveRead` (`web/src/lib/live.ts`), the router's `liveQuery` over the
  tab's one `/views:watch` stream and its `ViewHub`, unchanged ([ADR-2731](/developer/architecture/decisions/adr-2731/)).
  A component follows either with `useRead` (`web/src/lib/read.ts`), which hands it plain fields (the
  data, the error, pending, in flight). A write calls `revalidate` with the key or the start of the keys
  it changed; a write that already knows the answer (a sign-in) sets it with `setRead`. TanStack Query
  and `@solidjs/testing-library` are removed.
- **Context:** TanStack Query and the testing library do not run on Solid 2, and Solid 1 and 2 cannot
  run side by side, so the switch is one change (#2595 proved it). The architect ruled to accept the router's
  cache defaults and add no cache layer of our own: a page opened again by a link after five seconds
  reads again, where TanStack showed the old answer while it did.
- **Why an effect, not an async memo under `<Loading>`:** the issue drew reads as a `createMemo` under
  `<Loading>` and `<Errored>`. In Solid 2 a memo waiting on a fetch holds every other update made in the
  same moment (a tab click, a filter, the title) until the fetch lands, and a boundary replaces a
  surface's own loading, error and denied states with one fallback. `useRead` applies each answer from
  an effect, which waits on its own (`read.test.tsx`, "holds nothing"), so every surface keeps the
  states it drew before. A write that knew its answer sets it with `setRead` (`query.set`, then telling
  the readers) rather than the issue's `action()`, because the console's writes are plain calls to the
  generated client, not router form actions.
- **Kept from before:** a failed read is tried three more times with backoff, never a refusal (#2442);
  a read is read again when the tab comes back into view, unless its answer is younger than its
  `staleTime` or it opts out; a page still on the polling allowlist keeps its `refetchInterval`, which
  `useRead` runs only while the tab is visible.
- **Divergence from the issue:** the issue moved the 24 files still polling onto `liveRead` in this
  change. The stream's topics name a component or a system only (`internal/api/views_topics.go`), and
  the reads still polling (alarms, rules, the inbox, platform health, simulation, notifications) have
  no topic, so moving them needs server topics, which #3446 puts out of scope. The architect ruled they
  keep polling as they do today, through `useRead`, and leave the allowlist one page at a time under
  #2778 to #2785 (epic #2742).
