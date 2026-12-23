---
title: "A service's values stay with the service, under the record they describe"
date: 2026-12-21
status: Accepted
summary: "A service keeps every value, event and log line it reports about a record on itself, under the record, whether a relationship names the record or not. Which component the record describes is the relationship, and a read of that component takes the service's rows through it: live relationships for current values, each relationship's own time for history and rule windows. Rules on the component evaluate the record's values as its own. A record linked to a system still lands on the system. Deleting the service deletes that history, after a warning that counts the components that lose some. Reverses how #3778 stored a matched record's values, and moves the values it stored."
refs: [3820, 3634, 3739, 3760, 3778, 3781, 3773, 3839, 3840, 1282, 2865]
---

- **Date:** 2026-12-21 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#where-a-records-values-are-stored), [collection](/concepts/collection/#shared-api-collection-one-component-many-owners), [storage](/developer/architecture/storage/#a-services-records), [drivers](/admin-guide/catalog/drivers/#records-and-record-keys-one-answer-about-many-owners), [fleet](/user-guide/basics/fleet/), [messaging](/developer/architecture/messaging/)
- **Context:** before this, a matched record's values were stored on the component it described, naming the
  service as the component they came through ([ADR-3739](/developer/architecture/decisions/adr-3739/), as
  [#3778](https://github.com/hyperscaleav/omniglass/pull/3778) built the match of
  [ADR-3760](/developer/architecture/decisions/adr-3760/)). An unmatched record kept only its latest values
  (ADR-3760, point 10). So a record had no history until it was linked, and a record that moved from one
  component to another left its values split between them, with no one place that held them all. A switch
  already keeps what it reports about each port on itself, under the port. The architect ruled on 2026-12-21
  that a service's records work the same way
  ([ADR-3781](/developer/architecture/decisions/adr-3781/), decision 5).
- **Decision:** (#3820)
  1. **Data stays where it was reported.** A service keeps what it reports about a record on itself, with the
     record's key and value as the instance (`<key id>:<value>`, the key by its id, which a rename does not
     change). A record is its key and its value, so a room `7` and a device `7` of one service keep apart.
     This holds for metrics,
     properties and events, linked or not, so an unmatched record now keeps its history. A log line is kept
     under its record when the record is linked to a component, which reads it there. Any other line, about a
     system or a record nothing is linked to, is the service's own and shows on its Logs, as before: kept
     under a record that no component reads, it would show nowhere. A sample
     that names a part of the record (a room's camera) is kept under `<key id>:<value>/<part>`.
  2. **The relationship says what it describes, by time.** A read of a component takes the service's rows
     through the relationships that name it. A current value reads through the live ones, whatever the row's
     time, since a property is a state that still holds. History (series, events, log lines) and a rule's
     window read through every relationship, live or ended, and only inside each one's time. So a record that
     moves leaves each component's past where it was, and nothing is copied. A value dated before its
     relationship began is not in the component's history or a rule's window: it is still on the service.
  3. **It reads as it always did.** A row read this way has no instance of its own and names
     `<service>/<endpoint>` as its source, with the service as the component it came through, so the origin
     line, `managed_by` and the service's own reported lists read the same as before.
  4. **Rules follow the relationship.** The evaluator sends a record's values to the component its live
     relationship names and evaluates them as the component's own. A value of a record no live relationship
     names is evaluated by no rule, on the service or anywhere else. Ending a relationship ends the streaks the
     record held on the component, in the same transaction, after acting on any whose sustain has already run
     out, as the sweep would. Then each of those rules is evaluated again without the record, as a release
     does, so an alarm that stood on the record's value alone clears (reason `link_ended`). Deleting the service ends each of its
     live relationships the same way before the delete takes them, and so does deleting an outpost, for its
     platform component. The links end in transactions of their own, before the one that removes the service,
     and in parts when there are many, so no one transaction holds more than a fixed number of locks and none
     holds the service's row while it waits on another component's. Each part writes an audit row for every
     link it ends, and every refusal the delete can make comes before the first part, so a refused delete ends
     no link. A link is ended, not deleted, until the service goes, so a delete that stops half-way leaves the
     history whole, and running it again finishes it.
     Making a relationship marks the record's series due and wakes the component's calc rules, so they read its current value at the next pass.
     **Deleting the service deletes the history it kept,** and with it what the components its records
     described show of it, through live relationships and ended ones (ruled by the architect, 2026-12-22).
     The rows are the service's own, so they go as any component's do. Copying them out to each component
     would bring back the split this decision ends, and refusing the delete would leave no way to remove a
     service. So the person is warned first: the console, the API and the CLI say how many components lose
     history, a count with no names, since some may be outside what the person may read. To keep the
     history, end the relationships and keep the service. Deleting an outpost takes its platform component,
     so it warns the same way. The upgrade itself loses nothing.
  5. **A part is not read through yet.** A sample about a part of a record stays on the service under
     `<key id>:<value>/<part>` and does not show on the component. A managed command's reply about a part still lands
     on the component, naming the service, as before.
  6. **A record linked to a system still lands on the system.** Only links to components changed.
  7. **Each link change is audited as before:** a person's or a token's write leaves its audit row in the same
     transaction, and every change leaves a relationship history row. A match writes no audit row, as
     ADR-3760 says.
  8. **What was stored the old way moves.** A migration puts each value the server had stored on a component
     from a service back on the service, under the record: the same rows, values and times. It moves a
     component's values only when the service has had exactly one relationship to it, still live, so every
     value is that record's. Where there were more, the rows do not say which record each came from, so they
     stay on the component and still read as its own. A value dated more than five minutes ahead stays too,
     with the whole metric series or property it is of, since it would outrank the next component's
     reports (point 10). Parts, rule output and a metric series whose new key is
     already taken stay too, so no two series merge (of two series that would share a key, the older one,
     by id, moves). A relationship that began after its record's first moved value is dated back to that
     value, so the component's history keeps it. That change leaves one `updated` row in the relationship's
     history and no audit row: it is a data move, not a person's act. What the server had worked out from
     the rows moves with them or is marked to be worked out again: when each property was last seen, the
     time-in-state rollup, and the hours a calc rule keeps.
  9. **A service's own reads leave its records out.** Its identity, its own values and their history, its
     events, its log lines and its instance lists skip every row at an instance that is one of its records
     (a live or ended relationship's, or one it has kept a row under, noted in `kept_record` by its key and value, which outlasts
     the unmatched list and a purged relationship) or a part of one. The upgrade notes there every record a
     relationship named, so a moved record's rows stay out even once deleting the component its
     relationship linked to takes the relationship. The retention pass lets a note go only once the service
     holds nothing under the record (point 11). Those rows show in its reported lists and its unmatched records,
     each held to the reader's scope of the component. A purged relationship takes its record's rows off
     both: they stay stored on the service, under the record, and no page reads them, since no relationship
     says what the record described.
  10. **A record's time is held to the server's clock.** A row kept under a record and dated more than five
     minutes ahead lands at arrival, as an outpost's probe key does (ADR-0161): one record's rows are one
     series that moves from component to component, so a row dated ahead would outrank the next
     component's real reports until its date came. The cap goes by where a row lands, so a
     push that names a record's instance itself is held to it too. It holds new rows only: a row an older
     release stored with a time ahead keeps it, since history is kept as it was written, and the upgrade
     leaves such a row on the component it was about.
  11. **What was kept under a record never linked ages out whole.** Once the service has not reported the
     record for a kind's retention window, its values of that kind go, the last one too, with what was worked
     out from them. When nothing is left its note goes. The window runs from the last report of any kind, not
     from the last change. A record a relationship names or ever named, an ended or purged one too, keeps its
     last values, as a component's own do, and so does one that waits for approval. Events have no window,
     so they stay.
- **Rejected:**
  - Keeping the copy on the component and adding history for unmatched records beside it. Two places would hold
    one record's values, and a move would still split them.
  - A new table of links with their own times. The manages relationship already has a start and an end, and
    is never edited in place, so it is the link.
  - Clipping a current value to the relationship's start. A property that has not changed since before the
    relationship would never show on the component.
  - Guessing which record an old row came from where a service had several relationships to one component.
    A wrong guess would file a value under another record, so those rows stay as they were.
  - Moving the rows onto the components when their service is deleted, or refusing the delete. See point 4.
- **Consequences:** calc rules that fold a component's values over time (a sum over hours, time in a state)
  and event rules on log lines do not follow the relationship yet
  ([#3839](https://github.com/hyperscaleav/omniglass/issues/3839)), and the Relationships page says so. Parts
  read through the relationship come with [#3840](https://github.com/hyperscaleav/omniglass/issues/3840). An
  unmatched record of a service that goes quiet stays on its list past seven days, and an unmatched record's
  events stay for good ([#3773](https://github.com/hyperscaleav/omniglass/issues/3773)).
