---
title: "The PDU's outlets collect as outlet-state instances, their history carried forward (#2891)"
date: 2026-11-29
refs: [2891, 2877]
---

The ninth slice of the table-instances epic, ADR-2877 point 10. **The Ferrite PDU's outlets are a
table.** The simulated PDU serves its outlet table as a subtree read as each request arrives, one row
per outlet its state holds, and the shipped `ferrite-pdu-snmp` driver walks the table's state column
in an `outlets` poll beside its status poll, so each outlet lands as `outlet-state` at its outlet
number, the row's OID index, observed by the snmp endpoint. The driver contract now holds a walk to
its device: every emit reading a column must come back at every row the agent serves, walked a
second time apart from the collector, and the complete read must name exactly those rows.

**BREAKING CHANGE: the four per-outlet types retire.** `outlet-1-state` .. `outlet-4-state` leave the
catalog for one `outlet-state`. A one-time migration (`20261129154749`) carries each of their rows
onto `outlet-state` at instance `N`, its time, value and observer kept, so a series
runs on unbroken when the driver's next walk lands on it. A rule reading an old type reads
`outlet-state` held to `instance == "N"` (a short-form criterion lowered first), its version bumped;
an alarm it held open closes with the reason "re-keyed by ADR-2877", its firings and streaks go, and
it raises afresh at the outlet's key on the next sample. Each old type nothing names any more is
deleted (checked explicitly, since the property rows would cascade), a calc rule reading one keeps
it but is not carried over, and a fresh database gains nothing from the migration.

**Switching an outlet off still holds only what it feeds.** The outlet switch test now waits on
`outlet-state[2]` reading off from the PDU's snmp walk while the fed sensor's endpoints are held,
so the hold never stops the read that shows the switch.

**Still ahead.** `outlet-off` and `outlet-on` stay fire-and-forget: settling on `outlet-state` needs
an intended value, and a command type cannot yet name the value it sets. The console's instance
table (#2889) and the PoE switch's ports (#2892).
