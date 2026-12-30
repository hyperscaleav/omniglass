---
title: "A value says who reported it and what it is about"
date: 2026-12-23
status: Accepted
summary: "Every value, event and log line a service reports about a record stores its source (the service, and the record it named) and its subject (the component or system the record is linked to). With no link the subject is empty and the row is kept, with its history, under the record. Making a link gives the record's stored rows their subject from the link's start on. Ending one leaves the past where it is. Purging one takes back what came through it. Reads and rules stay as they were."
refs: [3820, 3624, 3739, 3760, 3778, 3889, 3773, 3840, 3879, 3987, 1282, 2865]
---

- **Date:** 2026-12-23 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#who-reported-a-value-and-what-it-is-about), [collection](/concepts/collection/#shared-api-collection-one-component-many-owners), [storage](/developer/architecture/storage/#a-services-records)
- **Context:** a service, such as a meeting platform, reports values about things it knows by its own ids. We
  call each one a record. A link says which of our components or systems a record is. Before this, a record's
  values were stored only once it was linked. Until then the service kept the latest of each, with no
  history, so a week of waiting for an approval was a week of lost history. A value on a linked component
  already named the service it came through ([ADR-3739](/developer/architecture/decisions/adr-3739/)), but
  not the record, so a wrong link could not be undone. Two designs were built and measured. The first kept
  every value on the service, and had each read of a component work out the links and their dates. The second
  is this one.
- **Decision:** (#3820)
  1. **A value stores its source and its subject.** The source is the component that reported it, and for a
     service the record it named. The subject is the component or system it is about. Most values are about
     the component that reported them. A driver says when a value is about something else, by the record it
     names.
  2. **A link is what allows a service's values to name a subject.** Nothing else can: not a push, not the
     service, not an older batch. A landing reads the link again in its own transaction and is worked out
     afresh when it changed.
  3. **With no link the subject is empty.** The row belongs to the record: it is kept with its full history,
     no page of the thing it describes shows it, and no rule evaluates it. Someone who may update the service
     sees the record on its unmatched list, and its log lines on the service's Logs.
  4. **Making a link gives the stored rows their subject,** from the time the link starts, which is when the
     match first proposed it ([ADR-3889](/developer/architecture/decisions/adr-3889/)). Rows from before stay
     with the record. The current values change hands in the link's own transaction, so they show at once. The
     rest follow in the background, a bounded part at a time, and another server finishes if this one stops.
  5. **Rules on current values do not wait. Rules that look back do.** While a component's or a system's rows
     are still changing hands, a rule over a window, a rule on a value's age, and a calc rule over a window or a
     fold do not evaluate it. They evaluate it once the rows have moved.
  6. **Ending a link leaves the past where it is.** New values have no subject. An alarm or a streak that stood
     on the record's value alone clears, with the reason `link_ended`. One that had already run its time raises
     first. The end waits for the evaluations in flight, so none can raise from a value it read before the end.
  7. **Purging an ended link takes back what came through it,** since it was never true. The rows go back to the
     record with their history, and the next link starts where the wrong one did. Closed alarms stay as they
     were ([#3987](https://github.com/hyperscaleav/omniglass/issues/3987)).
  8. **A value counts as current while its own record's link stands.** Two records of one service on one
     component are two sources, and one ending leaves the other's value standing.
     **Amended (#4369):** a calc rule and a system rule read by this too. Before, they went on with the ended
     record's value. The change that ends a link, or deletes a service, now writes down in `value_lost` each
     type the owner has no value of any more, by instance: outlet 3 can be lost while outlet 1 is not. Working the loss out
     later, from the rows of ended links, was turned down. A purge or a delete takes those rows away, and an old
     ended link would be blamed for a value that is missing for another reason. A calculated value stays stored,
     and `ended_through` says up to when it is over. A windowed or folded input reads history, so it keeps what
     the record sent while it was linked until the window has passed it.
     Two links of one owner that end at the same moment are taken one after the other, so the second one sees
     that nothing is left. A service with live links is deleted with every other link held still.
     **Amended (#4369, architect ruling, 2026-12-29):** point 6 used to ask whether an alarm stood on the
     record's value alone. Now a system rule or a calc rule that read the value is evaluated again on what is
     left. If the rule still fires, the alarm stays open, and it closes when what is left recovers. If it does
     not, its cause is gone and it clears. A part of the expression that needs the lost value is unknown: it is
     never true, or false, for want of the value. `a || b` is true when `a` is, and `a && b` is not without `b`.
     A clear criteria that needs the lost value does not hold the alarm open. An alarm closes as `link_ended`
     when the loss closes it, and as `resolved` when what is left recovers later: the firing's `kept_at` says when
     it was last seen to stand without the value. This is only for a value in `value_lost`. One that is missing
     for any other reason holds the rule as before, and so does a mix of the two, since the rule can't tell what
     the missing one would say.
     **Amended (#4369, architect ruling, 2026-12-30):** a rule that reads a list of components leaves out one whose
     value went with its link, and works from the rest. It is never unknown. Treating the whole list as unknown was
     turned down: an average over three would close its alarm while the two left are still hot. The cost is taken
     on purpose: "fewer than 2 are OK" can open because one was unlinked. With every component unlinked the list
     is empty, and is evaluated as a list over the whole system that nothing reports to always was: `any` is
     false, `count` is 0, `all` is true. An alarm the shorter list closes says `link_ended`. A rule that reads
     one member by its number, such as `members[1]`, can find none there once a component is left out. That part of
     the rule is unknown, and the alarm closes unless another part still fires. That holds only while the link is
     why. When another component in the lists had a value and has none now for a reason that is no link's, the rule
     waits, as it does with no link ended. A component that never had the value is not missing it, since a list over
     a system holds components of every kind. A row in `value_lost` goes once anything gives the value again.
     The `members` of a system's calc rule leave one out the same way when the rule reads the value it lost, but
     not when the rule asks `.has` for it: that rule already says what to do without a value.
     A calc rule's state keeps which inputs were gone this way. An input that still had a value after a link
     ended, and has none later, did not lose it to that link, so the rule waits as it always did.
  9. **Deleting a service deletes everything it reported,** and the console, the API and the CLI say first how
     many components and systems lose history. It is a count with no names, since some may be outside what the
     person may read. That a person learns how many there are outside their access is accepted: leaving them out
     would say less is lost than is, and a refusal that gave no number would not say whom to ask. It takes the right to edit every one of them, `component:update` or `system:update`, as
     purging a link takes it on both ends. With any outside that, the delete is refused and says how many. The
     delete checks this itself, once nothing more can be reported or linked, so a link approved after the
     warning counts. Deleting an outpost takes its platform component, so it takes the same right: the right
     to delete outposts says nothing of the components and systems that component reported about.
  10. **A record never linked goes whole** once the service has not reported it for the metric or property
      retention window, whichever is longer: its values, events and log lines. A record that is linked, or ever
      was, keeps what any component keeps.
  11. **The upgrade moves no stored value.** A metric series is given its record where the service only ever had
      one link to that component or system. Older properties, events and log lines do not name their record, so
      purging a wrong link does not take those back.
      **Amended (#4186):** version 0.3.0 counted only the links that were left at the upgrade, so what a
      deleted or moved one had reported was named after the one still there. A later migration reads every
      link there was from the audit log, and takes the name off where there was another, or where the log does
      not go back far enough to say. When in doubt a value names no record and stays where it is. A link does
      not take its last reported time from such a value either. A value that names no record is the current
      one only while a link of its service stands that was already there when the value was reported. Before,
      any link did, so linking a third record in place of a wrong one brought an old value back as the current
      one, and its alarm with it. The cost is taken knowingly: a value older than its link is not current after
      the upgrade, and an alarm on it closes, until the service next reports. A column that marks only the
      values this upgrade is unsure of was turned down, since older properties had the same trouble.
- **Why this one:** both designs were tried first, and both passed the same tests. Each trial was run against
  the version before it on a fleet of 3,000 systems and 4,263 records. The two were compared with the version
  before in separate runs:

  | In the trial, against the version before | Values stay on the service | Source and subject |
  | --- | --- | --- |
  | Database time to land values | +21.5% | -2.1% |
  | Database time for calculated values | +8.5% | -5.9% |
  | Server CPU | +1.8% | -4.7% |
  | Lines added | about 4,700 | about 1,600 |

  The finished build was then run on the same fleet, three times for 600 seconds against six runs of the version
  before. It does more than the trial did, and still costs about what the version before does:

  | The finished build, against the version before | Change |
  | --- | --- |
  | Database time to land values | -0.6% |
  | A typical landing | -1.1% |
  | The slowest 1% of landings | -4.6% |
  | Database time for calculated values | -1.0% |
  | Database time for the rule sweep | -5.2% |
  | Server CPU | +0.3% |
  | Written to the database's log | +3.5% |

  The rule results were the same in every run.
- **What it costs:** the database writes a little more, since a value a service reports names its record and is
  found by it. A change of link rewrites stored rows, so it takes longer the more history there is, and
  everything worked out from a value has to hear when its subject changes. That list is kept beside the code
  that changes one, and a test fails when a new store is on neither side of it. A link on a record whose values
  are still moving for the change before waits for them.
- **Rejected:**
  - Keeping values on the service and following the link on every read. Every reader had to change, and every
    landing paid for it.
  - Putting the record's id into the value's `instance`. A part of a record keeps the real instance, and long
    text in an index is what made the first design's landings slow.
  - Guessing the record of older rows where a service had several links to one component. A wrong guess would
    hand a value to the wrong thing at the next purge.
  - Refusing to delete a service that has history, or copying it out first.
- **Consequences:** a record's parts are not told apart beyond their instance
  ([#3840](https://github.com/hyperscaleav/omniglass/issues/3840)). How long a record stays on
  the unmatched list is a setting of its own, seven days by default. The architect ruled on 2026-12-28 that the
  history keeps the windows in point 10 ([#3773](https://github.com/hyperscaleav/omniglass/issues/3773)).
