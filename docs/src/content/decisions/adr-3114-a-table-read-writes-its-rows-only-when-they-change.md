---
title: "A table read writes its rows only when they change"
date: 2026-12-04
status: Accepted
summary: "A live table row's last observed time is its table's latest complete read (table_read.read_at), derived on read, so a read that sees the rows the read before saw writes its one table_read row and no table_instance row. A row is written only on a transition: it appears, goes missing (stamped last observed at the read before), returns, or ends (stamped with its table's latest read when it ends live). A landing batch records all its table reads in three statements at most: the complete reads, the failed reads, the alarm holds. Amends ADR-2877 point 4"
refs: [3114, 2877, 2886, 2887, 2888, 2891, 2865]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [metrics and properties](/architecture/properties/), [commands](/architecture/commands/)
- **Decision:** (#3114) Amends [ADR-2877](#adr-2877-an-instance-names-the-row-its-observer-is-its-source-and-a-missing-row-ends-after-its-tables-expiry)
  point 4 as built by #2886 and #2887.
  1. **Last seen is the table's.** A row is live while it is neither missing nor ended, and a live
     row's last observed time is its table's latest complete read, `table_read.read_at`, which saw
     it. `table_instance.last_observed_at` is kept and stamped only on a transition: now when the
     row appears or returns, the read before (the table's `read_at` as it stood before this read)
     when it goes missing, its table's latest read when an operator or a table that is no longer
     read ends it live. Expiry acts on missing rows alone, whose stamp is exact. Every reader reads a
     row's last observed time through one expression (`lastObservedSQL`: the table's `read_at` for a
     live row, the row's own stamp otherwise) and its presence off `missing_since` and `ended_at`,
     so each gets the answer it got when every read restamped the row. The settle gate
     ([ADR-2877](#adr-2877-an-instance-names-the-row-its-observer-is-its-source-and-a-missing-row-ends-after-its-tables-expiry)
     point 10, #2891) compares issue plus the delay against the latest read of a table that saw the
     instance live, the same instant the restamp held.
  2. **Kept the column, derived on read, over a nullable column.** Nulling a live row's stamp would
     need a backfill of every live row and a dropped constraint for no reader's gain: both shapes
     need the table's `read_at` beside the row. The cost is that a live row's raw column is the time
     it last became live (left as it was, never restamped), so a reader must never take it as last
     seen; the expression is the one way in.
  3. **One batch, three statements.** A landing batch records its table reads in at most three
     statements whatever it carries: one for its complete reads (the `table_read` upserts, the rows
     new to their tables, the rows back, and the live rows a read lacks marked missing, all one
     statement whose CTEs read the tables as they stood before it), one for its failed reads (each
     marks its table stale unless a complete read of the same table follows it in the batch, and a
     table already stale is not rewritten), and one for the alarm hold lines of the components
     read, judged on the batch's final state. A live row a read saw is not written or locked.
     Of two complete reads of one table in a batch the later stands, as before.
  4. **Why batching the restamp alone is not enough.** One `UPDATE` over every observed row would
     cut the statements but not the writes: Postgres writes a new row version (and leaves a dead
     one) for every row an update changes, so the cost is the rows changed, not the statements
     issued. Only not changing the row removes it, which is why last seen moves to the table.
  5. **Identified tables are untouched.** An identified table
     ([ADR-2865](#adr-2865-the-ucc-platform-answers-the-real-room-and-device-shapes) point 3)
     accounts for no complete read, so it has no `table_read` or `table_instance` rows for this to
     change; its follow-up is #3076.
- **Why:** every complete read restamped every row it saw: one new tuple and one dead one per live
  row per poll, so a fleet's instance tables (switch ports, LLDP and forwarding tables, UCC
  peripherals) cost the database by size times poll rate rather than by change, and each read ran
  three statements of its own. Write volume is the architect's main concern at scale
  (2026-12-04). The before-and-after on a 300-system lab is in the PR (#3114).
