---
title: "A parent's outage explains its dependents' alarms, along every kind of dependency"
date: 2026-12-03
status: Accepted
summary: "A fourth dependency kind, signal, says a component's function depends on its upstream, with a role (media, audio, control) for wording; it holds nothing. An alarm whose upstream (any kind, transitively) is in outage is consequential: it names its root alarm (the nearest upstream in outage, a chain flattened to one root), stays its own row, and its notifications are written suppressed with a neutral reason, the root named at read time within the reader's scope, its clear only when its raise was. When the root clears, a consequence that cleared closes quietly, and one still failing once its rule's fire sustain has run since is promoted to a root and notifies."
refs: [2895, 3099, 3100, 3101, 1648, 1652, 2875, 1318, 2927]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [core entities](/architecture/core-entities/#dependency-edges-what-a-component-needs-apart-from-where-it-sits), [alarms and actions](/architecture/alarms-actions/#a-parents-outage-explains-its-dependents-alarms)
- **Decision:** (#2895, the architect's rulings of 2026-12-03)
  1. **A signal kind beside power, host and path.** Each kind is defined by what it propagates
     ([ADR-1648](/architecture/decisions/#adr-1648-a-disruptive-commands-hold-set-follows-dependency-edges)).
     `path` is the management path: Omniglass reaches the component through the upstream, so the
     upstream's closed gate holds the dependent's polls
     ([ADR-1652](/architecture/decisions/#adr-1652-a-path-upstream-holds-its-dependents-on-the-node)).
     A `signal` edge says the component's function depends on the upstream, and holds nothing: the
     dependent stays reachable and its "no signal" is worth seeing. It carries a `role`, `media`,
     `audio` or `control`, required on this kind and refused on the others (a CHECK and a 422), for
     the explanation's wording only; every role behaves the same. One pair may carry several kinds,
     and the cycle check stays per kind.
  2. **Correlation over every kind.** One pure function (`internal/correlate`) names a component's
     root: walking up every edge a level at a time, the first level holding an upstream in outage
     (an open alarm whose level's health effect is `outage`) decides, the earliest outage winning
     (then the smaller id); an upstream alarm that is itself consequential passes its root on, so a
     chain names one root, as ADR-1652 point 5 does for the hold. On a `path` edge naming a port, an
     alarm on the upstream whose instance is that port explains the dependent plugged into it. A
     cycle is finite and nothing on a component roots it. `alarm.root_alarm_id` records the answer
     (ON DELETE SET NULL: a root gone with its component leaves a root).
  3. **When it is judged.** At the raise, and, when an alarm that can explain others opens, for every
     open alarm downstream that names no root or names one downstream of the new outage (the chain
     flattening), nearest first. No time window: an outage when the child opens, or opened while it
     is open, is the whole rule. The delivery tick judges a queued raise again before sending, which
     closes the race of two raises committing together for the notification; the mark itself can
     lag that race until either alarm is judged again.
  4. **Suppression through the snooze primitive.** A consequential alarm's notifications are written
     `suppressed` at the queue seam
     ([ADR-1318](/architecture/decisions/#adr-1318-a-snooze-is-a-fact-about-an-alarms-condition-its-notifications-are-written-suppressed-and-its-end-tells-people-again)),
     with a neutral reason ("a consequence of an upstream outage"); the root is resolved through the
     alarm at read time and named only within the reader's scope, never denormalized onto the row,
     which its reader reads under the child's scope. Its raise always; its clear only when
     its raise was suppressed, so an alarm announced before its parent went down always has its
     clear told (architect, 2026-12-03). A raise still queued counts as told, so its clear is queued
     too; the delivery tick takes the older raise first and judges the clear again behind it.
  5. **Reads and scope.** Alarm and notification reads carry `root_alarm` (alarms also
     `consequential`); the root is named only
     when the reader's `component:read` admits its component, the rule of #3040.
  6. **The order of resolution** (#3101). A consequence stays one after its root clears until its
     own rule judges it again: a clear closes it, its audit naming the root and its notification
     suppressed when its raise was; still firing once the rule's `fire_sustain` has run, timed from
     the root's clear, with no clear pending on its series, it is promoted on the rule sweep (the
     test repeated after the alarm's row lock, in a statement of its own, and the write guarded on
     open and unpromoted, so a clear or another replica's promotion in between wins)
     (`promoted_at`), audited as `promote`, and announced as raised through the queue seam, as a
     snooze's end is (architect, 2026-12-03). The sweep, not the next sample, so an input that sends
     no further sample is judged too. A hand-raised one is due at the root's clear. Another open
     outage upstream re-roots it instead. `root_alarm_id` stays on a promoted alarm as history; it
     explains others as a root. No time window beyond the rule's own sustain.
  7. **Planned disruption is not correlation.** A planned power action or reboot raises no alarm
     while its hold stands
     ([ADR-2927](/architecture/decisions/#adr-2927-a-planned-disruption-holds-the-reachability-fire-not-the-probe)),
     so it never roots one.
- **Divergences and follow-ups:** discovery proposes `path` edges only
  ([ADR-2875](/architecture/decisions/#adr-2875-a-switch-port-is-a-path-dependency-and-discovery-proposes-edges-an-operator-decides));
  proposing `signal` edges from routing data (a decoder's subscribed stream, a DSP's channel map)
  is the declared discovery rules of #3087, so `dependency_proposal` keeps its three kinds until then.
- **Rejected:** `function` or `service` as the kind's name (`signal` is AV's word for what flows);
  a role that changes behavior (one rule for every role keeps the correlation one function).
