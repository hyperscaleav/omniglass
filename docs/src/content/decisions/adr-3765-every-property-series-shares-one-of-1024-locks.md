---
title: "Every property series shares one of 1,024 locks"
date: 2026-12-28
status: Accepted
summary: "The lock that stops two batches storing one property change twice is one of 1,024 that all property series share, picked by the series' owner and taken in sorted order, instead of one for each series; so a batch never fills Postgres's lock table (amends ADR-0311 point 3)"
refs: [3765, 311, 1928, 3633]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [storage](/developer/architecture/storage/#ingest-lands-a-batch-in-one-transaction)
- **Decision:** property series share a fixed number of locks, 1,024, taken in sorted order (architect,
  2026-12-28). The owner's kind and id pick the lock, so all of one owner's series share one. A transaction
  takes all of its property locks at once, after its calc marks. The write of what a service lists takes its
  marks and property locks before the rows of the service's records, as a landing does.
- **Context:** a lock for each series made a batch of 5,000 owners hold more than 5,000 locks, and three batches of
  10,000 series failed with "out of shared memory" on a Postgres with its default settings. That table is
  shared, so any other write then running could fail too. The cost taken on is waiting: two batches whose
  owners share a lock land one after the other, though they write different series. Two batches of a hundred owners
  each nearly always do.
- **Side by side during an upgrade:** a server from before this change names its locks by series, so it and a newer
  one do not keep each other out. If both land the same new value of one series at the same instant, it can be stored
  twice, as two rows with one value. Nothing is lost, and it ends when the older server stops. The shipped
  chart stops the old server before it starts the new one.
- **Rejected:** picking the lock by the whole series, which spreads one component's report over many locks
  and makes two small batches meet by chance more often; and taking both the old and the new locks for one release,
  which keeps the old number of locks for that release.
