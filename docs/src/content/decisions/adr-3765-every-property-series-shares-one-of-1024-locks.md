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
- **What the waiting costs when many big batches land at once:** measured with batches that share no owner, one
  property on each owner, each value new (one machine, 12 cores, 2 runs of 40 rounds, medians). One server lands at
  most four batches at a time.

  | Batches at once | Owners in each | One lock for each series: one landing | Shared locks: one landing | One lock for each series: values a second | Shared locks: values a second |
  |---|---|---|---|---|---|
  | 1 | 200 | 33 and 37 ms | 36 and 37 ms | 6,030 and 5,380 | 5,602 and 5,352 |
  | 4 | 5 | 3 and 3 ms | 4 and 5 ms | 5,159 and 4,950 | 4,701 and 4,143 |
  | 4 | 100 | 24 and 26 ms | 34 and 33 ms | 15,002 and 14,077 | 9,351 and 9,646 |
  | 4 | 200 | 51 and 52 ms | 61 and 66 ms | 14,896 and 14,378 | 10,285 and 9,811 |
  | 4 | 500 | 113 and 117 ms | 148 and 149 ms | 17,186 and 16,569 | 10,498 and 10,229 |
  | 8 | 200 | 65 and 67 ms | 105 and 106 ms | 22,365 and 21,726 | 10,739 and 10,570 |

  So big batches that arrive together no longer speed each other up as much: the most that lands is about 10,000
  values a second, where it was about 15,000 with four at once and 22,000 with eight. For scale, the evaluation
  bench's fleet of 3,000 systems sends about 535 samples a second, metrics included. More locks would not
  help: with ten times as many, two batches of 200 owners would still meet nearly every time, and a stock Postgres
  has room for about 6,400 locks in all.
- **The write of what a service lists is short:** it writes 100 owners in a transaction, where it wrote 1,000.
  At 1,000 it held about 640 of the 1,024 locks for a tenth of a second at a time, so landings that had nothing to
  do with the service waited. Measured on a service that lists 5,000 owners (one machine, 4 cores, a new database
  for each column, the median of 3 runs). For a landing, it is the time that the slowest one in 20 took at least:

  | | Lock for each series, 1,000 at a time | Shared locks, 1,000 | Shared, 250 | Shared, 100 | Shared, 50 |
  |---|---|---|---|---|---|
  | One transaction holds its locks | 74 ms | 102 ms | 29 ms | 14 ms | 9 ms |
  | A landing of 1 owner, during a pass | 7 ms | 101 ms | 31 ms | 8 ms | 6 ms |
  | A landing of 100 owners, during a pass | 16 ms | 120 ms | 51 ms | 28 ms | 25 ms |
  | The whole pass, on its own | 1,247 ms | 1,276 ms | 1,435 ms | 861 ms | 1,081 ms |
  | The whole pass, while landings of 100 owners run | 754 ms | 768 ms | 984 ms | 1,234 ms | 2,075 ms |

  The cost shows only while big landings run all the time: the pass then takes longer, because it waits for them more
  often. 50 at a time saves the landings 2 or 3 ms more and makes that pass much longer, so it is 100. The passes on
  their own ran first, on a new database, where a pass of large writes is slower than it is later. So compare the
  numbers along a row, not down a column.

  Each of these writes finds the relationships of its own 100 owners by index. Before, it read the service's whole
  list each time, so the rows a pass read grew much faster than the list. Rows of `manages_relationship` read in one
  pass, and the time of a pass on its own (the medians of 2 runs, same setup as above):

  | Records of one service | Rows, whole list each time | Rows, by index | Pass before | Pass after |
  |---|---|---|---|---|
  | 1,000 | 25,050 | 7,036 | 181 and 181 ms | 176 and 189 ms |
  | 5,000 | 275,014 | 30,012 | 784 and 912 ms | 767 and 899 ms |
  | 20,000 | 5,064,034 | 283,232 | 4,175 and 4,840 ms | 3,917 and 4,251 ms |
- **Side by side during an upgrade:** a server from before this change names its locks by series, so it and a newer
  one do not keep each other out. If both land the same new value of one series at the same instant, it can be stored
  twice, as two rows with one value. Nothing is lost, and it ends when the older server stops. The shipped
  chart stops the old server before it starts the new one.
- **Rejected:** picking the lock by the whole series, which spreads one component's report over many locks
  and makes two small batches meet by chance more often; and taking both the old and the new locks for one release,
  which keeps the old number of locks for that release.
