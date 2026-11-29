---
title: "A records poll without an identity reads a table, one instance per row (#2886)"
date: 2026-11-29
refs: [2886, 2877]
---

The fourth slice of the table-instances epic, ADR-2877 points 3, 8 and 11. A JSON poll that reads
`records` with no `identity` reads a table on its own component: each record is a row, and each row an
instance of every emit's type, the endpoint that read it in `source`.

**Naming a row.** `instance: { jsonpath: id }` on the poll names each row by a field of its record;
with none, a row is named by its index in the read. A name that is missing, empty, out of bounds or a
transport's falls back to the index with one fault counting the rows, and two rows sharing a name land
as `<name>#<index>` with a fault naming the duplicate. A poll declaring both `identity` and `instance`
is refused naming both, and an identified poll fans out exactly as before (#1386).

**Liveness.** A complete read (its records reached, not capped) rides its task group as `table_read`,
the rows it saw. The server keeps each table's latest complete read and the rows it has seen, and a row
instance is live while that read saw it and its poll still reads the table: a read that no longer lists
a row takes it out of every owner-level read, its history kept, and a read listing it again resumes its
series. An empty table is a read of no rows; a failed or capped read changes nothing.

**Still ahead.** The SNMP walk adopts the same rows (#2853). What a row the read lacks becomes, missing
since that read and ended after its table's expiry, and the caps on rows and instances, are #2887; the
rows a read no longer sees are kept with their last observed time for it.
