---
title: "Health changes are kept for good, in a table of their own"
date: 2026-12-28
status: "Accepted"
summary: "Every change to a component's or a system's health is a row in `health_transition`, kept for as long as the owner exists. No retention pass deletes from it. The database numbers the rows, and that number is their order. A stored time is what the server's clock said, and nothing changes it. A reader takes the earliest time among a row and its owner's later rows, so no stretch is negative after a clock step. Until the readers move, one statement writes the same row there and to the `health` series on the property lane. An upgrade copies every row the property lane holds, as it is. A location's old rows are copied, and nothing new is written for one."
refs: [4170, 3331, 4171, 4157, 4173, 801, 50, 417]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [health](/concepts/health-and-alarms/health/#health-is-recorded-as-a-transition), [storage](/developer/architecture/storage/#retention-what-is-kept-and-for-how-long)
- **Context:** health was a series on the property lane, so the 90-day property window deleted it. Nobody could ask
  how a system did last year. [ADR-0050](/developer/architecture/decisions/adr-0050/) had turned a history table down
  as a second copy, but it did not weigh that the first copy goes away.
- **Decision:** (#4170, the first slice of [#3331](https://github.com/hyperscaleav/omniglass/issues/3331))
  1. **A table of its own.** `health_transition` has one row each time an owner's health, cause or root alarm
     changes. The owner is a component, a system, a location, or the fleet, which has no id. Nothing writes a fleet
     row yet.
  2. **Rows live as long as their owner.** They go when it is deleted. No retention pass or prune touches them, and
     tests hold that.
  3. **The database's number is the order.** A write holds its owner's lock while it takes one, so an owner's rows are
     numbered in the order they happened.
  4. **A stored time is never changed.** It is what the server's clock said, right or wrong. A clock can be ahead or
     behind, and at the time nobody can tell which.
  5. **One rule reads the times back.** A row's time is the earliest stored time among it and its owner's later rows.
     The rule is in one place, `healthHistory` in `internal/storage`, and every reader uses it.
  6. **One statement writes both records.** The health write adds the same row, with the same time, to
     `health_transition` and to the property lane. Every page and API still reads the property lane. They move in
     [#4171](https://github.com/hyperscaleav/omniglass/issues/4171).
  7. **An upgrade copies what there is.** Every recorded row is copied as it is, in the order it was written. Later
     rows are numbered above the copied ones.
  8. **A location gets no new rows.** A location is to have no health of its own
     ([#4173](https://github.com/hyperscaleav/omniglass/issues/4173)), so only its past changes are copied. How its
     health is worked out and shown does not change here.
- **What a reader sees after a clock step:**
  - **The clock was ahead for one change.** That change reads as happening when the next one did. Nothing else moves.
    While it is still the newest row, it reads as the time ahead that was stored.
  - **The clock was behind for one change.** Every row before it that is stored later reads as that same early time.
    The rows still hold their own times, so correcting the one bad row puts them all right.
- **For the readers' slice ([#4171](https://github.com/hyperscaleav/omniglass/issues/4171)):**
  - **A read over a range cannot pick rows by stored time alone.** A row with a wrong time can be stored outside the
    range it belongs to.
  - **Two ids bound the read.** They are the owner's last row stored at or before the start, and its last row stored
    before the end. No row after the second can move a time inside the range. `healthHistory` reads this way.
  - **The index is the owner, then `id`, with `ts` stored in it.** The read walks it back from the newest row to the
    start of the range, so an old range costs more than a recent one.
    For one owner with 10,000 rows, in a table of 2 million, the last 30 days took 0.3 ms, 30 days from nine years ago
    took 2 ms, and all ten years took 18 ms.
  - **The lab's seeding check still reads `property`.** `LandSeededHealth` finds an earlier seed by the `source` on
    its rows there, and `health_transition` has no such column. That check needs a new home before `property` stops
    holding health.
- **Rejected:**
  - **A time never earlier than the row before it.** One row stored years ahead would give every later change that
    same time, and the true times would be lost.
  - **Setting rows later than now back to now.** When the clock is behind, now is what is wrong, and one change would
    write over the owner's whole history.
  - **Sparing `health` from the property prune.** It keeps the rows, but health stays a value that rules
    can read and people can mistake for a reading, which #3331 is there to end.
  - **A second statement for the new row.** The hot path would pay a round trip for each batch, and a later edit could
    split the two records.
- **Amends:** [ADR-0050](/developer/architecture/decisions/adr-0050/), item 3.
