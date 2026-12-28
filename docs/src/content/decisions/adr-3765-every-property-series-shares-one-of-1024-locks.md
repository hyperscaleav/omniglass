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
- **The write of what a service lists is short:** it writes 100 owners in a transaction, where it wrote 1,000.
  At 1,000 it held about 640 of the 1,024 locks for a tenth of a second at a time, so landings that had nothing to
  do with the service waited. Measured while a pass wrote 5,000 owners (one machine, 4 cores; the slowest one in 20
  landings took at least this long):

  | | Lock for each series | Shared locks, 1,000 at a time | Shared locks, 100 at a time |
  |---|---|---|---|
  | One transaction holds its locks (median) | 78 ms | 115 ms | 15 ms |
  | A landing of 1 owner | 6 ms | 105 ms | 8 ms |
  | A landing of 100 owners | 15 ms | 141 ms | 32 ms |
  | The whole pass, no landings beside it (median) | 729 ms | 804 ms | 1,016 ms |

  Each of these writes finds the relationships of its own 100 owners by index. Before, it read the service's whole
  list each time, so a pass over ten times the records read a hundred times the rows. Rows of `manages_relationship`
  read in one pass, and the time of a pass (median of 5):

  | Records of one service | Rows, whole list each time | Rows, by index | Pass before | Pass after |
  |---|---|---|---|---|
  | 1,000 | 25,050 | 7,036 | 176 ms | 167 ms |
  | 5,000 | 275,014 | 30,012 | 1,992 ms | 2,056 ms |
  | 20,000 | 5,064,034 | 283,232 | 3,828 ms | 3,341 ms |

  250 at a time kept the pass at 804 ms, but the two landings took 29 and 48 ms. 50 at a time brought them to 6 and
  27 ms, and the pass to 1,417 ms.
- **Side by side during an upgrade:** a server from before this change names its locks by series, so it and a newer
  one do not keep each other out. If both land the same new value of one series at the same instant, it can be stored
  twice, as two rows with one value. Nothing is lost, and it ends when the older server stops. The shipped
  chart stops the old server before it starts the new one.
- **Rejected:** picking the lock by the whole series, which spreads one component's report over many locks
  and makes two small batches meet by chance more often; and taking both the old and the new locks for one release,
  which keeps the old number of locks for that release.
