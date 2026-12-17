# The query check

For a diff that changes what the code asks of Postgres: a query, a lock, an index, a migration, or
the Go loop around one. The fleet is the size to judge by: 3,000 systems, 30,000 components,
thousands of alarms open at once below one switch.

Name the path first, and how often it runs. A **frequent path** is ingest (a landing), the
evaluation tick, the rule sweep, the notification worker, an outpost check-in, or a list the console
polls. A path that runs once (a boot read, an operator's single write to one row) can cost more, and
most of what follows does not matter there.

Then ask, for each changed statement and each changed loop:

1. **Does it run once per item?** A statement inside a loop over rows, alarms, components or keys,
   or a function called in such a loop that runs one. Follow the call: the statement is often a
   file away. One statement for the whole list is the pattern (`unnest($1::uuid[])`).
2. **What does each of those runs read?** Ask this of every statement that runs once per item, the
   ones with a good reason included. A run that goes through the whole list to take one makes the
   work grow with the square of the list: 10 times the items, 100 times the rows.
   - **Start with the query that picks the next item** (`where due ... order by ... limit 1` in a
     loop). An index on its filter does not save it: while 5,000 wait, 5,000 match. Only an index
     in the order it sorts by lets it stop at the first row, so compare the two column by column; an
     expression such as `coalesce(...)` in the order, or a column the index lacks, means it reads
     and sorts them all. Picture the whole list waiting, not a quiet tick.
   - Then each read inside the loop that finds its row by a column no index leads with. A partial
     index serves only a query that carries its condition.
   - The pattern is to read the list once, up to a limit, and take each item by its key.
3. **What does it lock, and for how long?** One advisory lock per item fills a table of about 13,000
   that every connection shares. A row locked at the start of slow work stays locked to the end of
   it. Read first, decide, then lock and write in one statement.
4. **Which index serves it?** Each filter, join and foreign key on a table that grows. Name the
   index and the column it leads with. An index nothing uses costs every write.
5. **What bounds it?** A read with no limit, or one that reads the whole history to answer about
   now.
6. **Could Postgres price it high enough to compile?** A recursive walk or a join of several growing
   tables on a frequent path: compiling costs about 50 ms a call, however small the answer.
7. **Does a migration hold a big table?** A rewrite, an index built without `concurrently`, or a
   backfill in one transaction on a table that grows with the fleet.

**Blocking:** the statements, the locks, or the time locks are held grow with the size of the fleet
on a frequent path, or a statement that runs once per item reads the whole list each time. Write the
failure with numbers: how many items, how many statements, locks or rows.
**Advisory:** everything else, such as the same growth on a path that runs rarely, an unused index,
or a missing limit on a table that stays small.

**Not a finding:**

- one short transaction per item, when each item has to succeed or fail alone and the code says why.
  This excuses the transactions, never what each one reads: question 2 still applies
- a loop over a list the code bounds (a page, a batch of fixed size, the severity levels)
- a time in milliseconds you estimated. Count statements and rows, and leave times to the measurement
- a plan you guess Postgres will pick. Say which index is missing, or say nothing

The author's side is `make query-cost`, which measures the path
([ship-slice](../../ship-slice/SKILL.md#pre-ship-checklist-run-it-do-not-assume)). The `query-cost`
check asks the PR body for it, so a missing measurement is not yours to raise.
