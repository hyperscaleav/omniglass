---
title: "A system due mark is a row per write, and the reconcile waits for open landings"
date: 2026-12-15
status: Accepted
summary: "A system's due mark is a row per write, and an evaluation deletes only the marks it sees, so a mark from a landing not yet committed outlives it. The reconcile moves its watermark only past ids whose transactions have all ended, read from Postgres snapshots, so a row that commits after a higher id is still read"
refs: [3650, 3590, 3207, 3535, 3652]
---

- **Date:** 2026-12-15 | **Status:** Accepted | **Pages:** [state placement](/developer/architecture/state-placement/), [alarms and actions](/concepts/health-and-alarms/alarms-actions/)
- **Decision:** Two changes to how a system's event rules are marked due, so an alarm is never lost
  when two servers share the work:
  - **A due mark is a row per write** (`system_event_rule_due` keyed by system and a mark id). A write
    adds its own row and never skips one because a mark is already there. An evaluation deletes the
    marks it can see, each from a write already committed, before it reads the members' values. A
    mark from a write still open is not seen, so it outlives the evaluation and the next tick reads
    that write's values. No mark write or spend waits on another.
  - **The reconcile's watermark trails the open transactions.** A pass takes a
    transaction id, then reads the newest property id and the snapshot's xmin in one statement. It moves
    the watermark to a pass's newest id only when a snapshot's xmin is at or past the transaction id of
    the pass after it: every transaction that could own a row at or below that id has ended. The rows a pass reads above the watermark
    are noted, so the next pass skips them and reads only the late ones. The watermark never trails
    the newest id by more than 100,000 ids, so a long-open transaction cannot grow a pass.
  - **The component rule reconcile moves its floor the same way** (#3652). It used to reread from the
    older of its last two marks, so a sample whose write stayed open longer than one pass was never
    evaluated. Its floor now moves only as the same snapshot check allows, on the property and metric
    lanes alike, with the same 100,000-id cap. It keeps no list of rows it already read: a pass evaluates
    each series in memory, so reading one more pass of ids costs only that scan.
- **Context:** #3590's test failed about one CI run in eight once #3584 made calc outputs write a
  property row every second. Two holes lined up (#3650). A landing for a system another server held
  wrote its mark with `on conflict do nothing`, a no-op when an old mark was there; the holder could
  spend that old mark and read the values before the landing committed, so the new value was never
  evaluated. And the reconcile, the backstop for a lost mark, moved its watermark to the newest id,
  but an id is taken when the insert runs and seen only at commit, so a landing still open when a
  higher id committed fell below the watermark for good.
- **Rejected:** keeping one row per system and turning the write into `on conflict do update`. That
  is correct (the evaluation's delete waits for the landing to commit), but it adds a row-lock wait
  between every landing and evaluation of the same system, and this code has already had deadlocks
  over mark rows (#3375). A row per write costs at most one mark row per sample row, only for systems
  another server holds, and none on a single server. For the watermark, rereading a fixed overlap of
  ids (what the component reconcile's two marks did before #3652) was rejected: a transaction open
  longer than the overlap is still missed, and the snapshot gives the exact bound for the cost of one more short statement a pass.
- **Amended (#3645):** a single server writes mark rows too. A system's health now comes from its rules,
  so a write that its members' samples do not cover marks it in Postgres on any server: a value on the
  system itself, a value on a child system its parent's rules read, and a member or child system going
  in or out of outage. The cost named above, a row per sample for systems another server holds, is
  unchanged for a member's own samples.
- **Amended (#3710):** the bound was the snapshot's xmax. That is one past the newest transaction that has
  finished, so on a quiet server an open landing could be the newest transaction of all, its id equal to
  xmax, and be taken as ended. A pass's own transaction id is above every one already given out.
- **Amended (#4588):** a system has no parent. A child system here is one that fills a slot, and the rules that read it are those of the system whose slot it fills ([ADR-4588](/developer/architecture/decisions/adr-4588/)).
