---
title: "A table read declares what its rows are (#3092)"
date: 2026-12-03
refs: [3092, 3061]
---

`validateRow` now refuses a poll that reads a table (an snmp walk, or records with no identity) and
declares no `row`, with a message naming the poll and the fix, so the console always has a noun to
group a table's instances by. A poll that reads no table, an identified table, or static instances may
still omit it. The seeded drivers already declared it; the driver-spec and admin drivers pages say it
is required on a table read.
