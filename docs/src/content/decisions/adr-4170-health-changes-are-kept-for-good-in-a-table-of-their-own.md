---
title: "Health changes are kept for good, in a table of their own"
date: 2026-12-28
status: "Accepted"
summary: "Every change to a component's or a system's health is a row in `health_transition`, kept for as long as the owner exists. No retention pass deletes from it. The database numbers the rows, and a row is never earlier than its owner's last one. Until the readers move, one statement writes the same row there and to the `health` series on the property lane. An upgrade copies every row the property lane holds. A location's old rows are copied, and nothing new is written for one."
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
  3. **The database's number is the order.** A write holds its owner's lock while it takes one. A row takes the later
     of the clock and its owner's last row, so a clock that steps back leaves no stretch of negative length.
  4. **One statement writes both records.** The health write adds the same row, with the same time, to
     `health_transition` and to the property lane. Every page and API still reads the property lane. They move in
     [#4171](https://github.com/hyperscaleav/omniglass/issues/4171).
  5. **An upgrade copies what there is.** Every recorded row is copied in the order it was written. A row a clock
     step left too early takes the latest time its owner had reached, and the Postgres log says how many did.
  6. **A location gets no new rows.** A location is to have no health of its own
     ([#4173](https://github.com/hyperscaleav/omniglass/issues/4173)), so only its past changes are copied. How its
     health is worked out and shown does not change here.
- **Consequence:** after a clock steps back, a component's or a system's new row on the property lane carries the time of the row before
  it too. Before, it carried the wrong clock's time and could sort ahead of that row.
- **Rejected:** sparing `health` from the property prune. It keeps the rows, but health stays a value that rules can
  read and people can mistake for a reading, which #3331 is there to end. Also rejected: a second statement for the
  new row, since the hot path would pay a round trip for each batch, and the two records could be split by a later edit.
- **Amends:** [ADR-0050](/developer/architecture/decisions/adr-0050/), item 3.
