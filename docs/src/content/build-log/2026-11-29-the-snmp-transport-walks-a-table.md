---
title: "The snmp transport walks a table, one instance per row (#2853)"
date: 2026-11-29
refs: [2853, 2877]
---

The fifth slice of the table-instances epic, ADR-2877 points 3, 7 and 8 over SNMP. An snmp poll
declares `walk` on its request, the column OIDs of one table, and the outpost walks each by GETBULK to
the end of its subtree. Every row is an instance of each emit reading a column, named by a declared
name column of the same row (`instance: { oid: <ifName> }`) else by its OID index, through the one
namer a JSON table's rows already took, so the empty-name fallback and `<name>#<index>` hold alike.

**Bounds.** A walk stops at the end of each column, at its row cap (`max_rows`, 10,000 by default and
100,000 at most) and at the poll's timeout, which the whole walk shares. Past the cap it lands the rows
read before it and faults naming the cap; a timeout, a refusal or an agent's error is a fault naming
the column, never an empty table. Only a walk that reached the end of every column is a complete read,
riding the task group's `table_read` as a JSON table's does, so liveness counts a walk poll as a table
and a row the walk loses is no longer live after the next complete walk. Every GETBULK counts on the
outpost's request tally, and one endpoint's walks run one at a time.

**Two reads in one task.** A `get` beside the `walk` reads its scalars on its own: either read can
fault while the other lands.

**The simulator.** `snmp.Table` (sim/surface/snmp) is the ifTable row pattern, each column OID with a
row's index as its suffix, its rows a function over the family's state read as each request arrives,
so the simulated agent's GETNEXT and GETBULK walk the rows of their moment. The real-wire test walks
such a table through a real outpost and consumer as rows come and go.

**Still ahead.** What a row the walk loses becomes (missing, then ended after its table's expiry) and
the per-owner instance cap are #2887; the simulated PoE switch serves its ports through `snmp.Table`
(#2892).
