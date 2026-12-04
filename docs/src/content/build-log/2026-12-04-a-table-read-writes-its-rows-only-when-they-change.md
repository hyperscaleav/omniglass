---
title: "A table read writes its rows only when they change (#3114)"
date: 2026-12-04
refs: [3114, 2877]
---

Every complete table read restamped every row it saw, one dead tuple per live row per poll, and ran
three statements per read. A live row's last observed time is now its table's latest read, derived
on read, so a steady table writes one `table_read` row and no `table_instance` row, and a batch
records all its table reads in at most three statements
([ADR-3114](/architecture/decisions/#adr-3114-a-table-read-writes-its-rows-only-when-they-change)).
`TestASteadyTableReadWritesNoRow`, `TestABatchRecordsItsTableReadsInAConstantNumberOfStatements` and
`TestTheSettleGateConfirmsOnAReadThatRewritesNoRow` pin it.
