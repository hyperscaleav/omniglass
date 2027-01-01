---
title: "A parent's outage explains its dependents' alarms, along every kind of dependency"
date: 2026-12-03
status: "Accepted, amended (#3697, #3737, #3741, #3752, #4132, #4166, #4170, #4510)"
summary: "A fourth dependency kind, signal, says a component's function depends on its upstream, with a role (media, audio, control) for wording (since #3752, a control edge explains no alarm); it holds nothing. An alarm whose upstream (any kind, transitively) is in outage is consequential (since #3737, only where that cause is defined): it names its root alarm (the nearest upstream in outage, a chain flattened to one root), stays its own row, and its notifications are written suppressed with a neutral reason, the root named at read time within the reader's scope, its clear only when its raise was. When the root clears, a consequence that cleared closes quietly, and one still failing once its rule's fire sustain has run since is promoted to a root and notifies. Health is severity plus a cause: each recorded transition carries own or impacted and the root it sits under, which is what #2607's availability reads."
refs: [2895, 3099, 3100, 3101, 3102, 3108, 2607, 1648, 1652, 2875, 1318, 2927, 3741, 3752, 4132, 4166, 4170, 4510]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [core entities](/concepts/fleet/core-entities/#connections-and-hosts-what-a-component-needs), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [health](/concepts/health-and-alarms/health/#health-carries-its-cause), [alarms](/user-guide/daily-work/alarms/#one-outage-not-a-storm)
- **Decision:** (#2895, the architect's rulings of 2026-12-03)
  1. **A signal kind beside power, host and path.** Each kind is defined by what it propagates
     ([ADR-1648](/developer/architecture/decisions/adr-1648/)).
     `path` is the management path: Omniglass reaches the component through the upstream, so the
     upstream's closed gate holds the dependent's polls
     ([ADR-1652](/developer/architecture/decisions/adr-1652/)).
     A `signal` edge says the component's function depends on the upstream, and holds nothing: the
     dependent stays reachable and its "no signal" is worth seeing. It carries a `role`, `media`,
     `audio` or `control`, required on this kind and refused on the others (a CHECK and a 422), for
     the explanation's wording only; every role behaves the same (**Amended (#3752):** a `control` edge explains
     no alarm, [ADR-3752](/developer/architecture/decisions/adr-3752/)). One pair may carry several kinds,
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
     ([ADR-1318](/developer/architecture/decisions/adr-1318/)),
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
  7. **Health is severity plus a structured cause** (#3102, architect, 2026-12-03). Each recorded
     health transition gains `cause` (`own` | `impacted`) and `root_alarm_id` (the root alarm's id, its
     component read through it, with no foreign key on that hot table, as `source_rule_id` has
     none), nullable columns on the health samples and NULL on a healthy row. `impacted` only when
     everything holding the owner at its health is a consequence: a component's alarms at the level
     of its health, a system's slots contributing its health (short only of impacted components), a
     location's children at its health. Something lesser beside it (a degraded own alarm, an
     incomplete slot under an outage) decides nothing.
     Mixed records `own` with the earliest root it also sits under. The worst-wins order is
     unchanged, and a change of cause or root at one value is a transition. A write that roots a dependent's
     open alarm (an outage's raise adopting it, the delivery tick rooting a queued raise) marks the
     dependent in `health_recompute_due` and the rule sweep recomputes it in a transaction of its
     own: waiting on its health locks while holding its alarm row would deadlock with an ingest
     holding them and clearing that row. The recorded edge lags the root's raise by a sweep. A text-only reason was rejected.
  8. **What #2607 reads, with no second record.** Experienced availability is the share of a window
     an owner's series reads `healthy`; attributable availability, `healthy` or `impacted`; minutes
     lost by root, the non-healthy stretches grouped by `root_alarm_id`, so one switch's outage is
     charged once across every room it took down. Rows recorded before causes read `own`. No SLO math
     is built here.
     **Amended (2026-12-28, #4170):** a component's and a system's changes are now also kept in
     `health_transition`, which no retention pass empties. #2607 reads them there once the readers move
     (#4171). A location keeps only the changes copied at the upgrade, because it stops having a health of
     its own (#4173). See [ADR-4170](/developer/architecture/decisions/adr-4170/).
  9. **The console.** The fleet queue groups consequences under their root, counted and opened in
     place; Why strips name the root ("upstream switch-1: Reachability lost since 14:02"); a health header reads
     "impacted by <root>", linked, within the reader's scope.
     **Amended (2026-12-25, #4050):** the header
     states health and facts only. The root is named on the alarm's row in the Alarms card, and the
     alarm's side panel links it. The API keeps `cause` and `root_alarm`.
  10. **A shipped port rule** (architect, 2026-12-03). `port-link-down`, an official event rule on
      `link-state`: `value == "down" && instance in component.dependent_ports`, 15 s sustain,
      `average` (the architect, 2026-12-04: a dark port is the switch's problem, so the switch reads
      degraded, not out; a ruling for High on 2026-12-03 was reverted), clearing on up or once
      nothing is declared on the port. An alarm about a port explains that port's dependents alone,
      whatever its level, so no level of port alarm roots anything on the switch's other ports (**Amended (2026-12-30, #4166):** it can
      now, through what is plugged into it, such as a power strip that also feeds the devices on the other ports,
      [ADR-4166](/developer/architecture/decisions/adr-4166/)). The
      queue lists the root above its consequences by correlation. Known gap: the root's severity
      can sit below its consequences' (an Average port under two High reachability alarms); the
      severity of a cause against that of its impact is designed next in #3108 (a root alarm ranks by the impact of its consequential alarms and names what it took down). The criteria environment
      gains `component.dependent_ports` (the component's ports a path dependency names), read in
      the statements that already read the component's name and type. A port with no dependent
      raises nothing: an unused port going dark is not a fault. **Amended (2026-12-29, #4165):** rules now read this list
      as `component.connection_ports.network.source` ([ADR-4165](/developer/architecture/decisions/adr-4165/)). A rule on the port's link is
      judged again for the port when a path edge naming it is created, accepted from a proposal or
      deleted, after the write commits, since a port whose link holds sends no further reading.
      A planned disruption that darkens a device darkens its switch port too, so the port rule's
      fire is held while every dependent declared on the port has an endpoint inside a planned
      disruption's hold, or reads up on every endpoint since the port last read down and within
      two minutes (back, the switch's walk not yet read; a device that read up before the port went
      down, reached another way, explains nothing:
      ADR-2927's hold, extended to the port; seen live on the corporate lab, where an outlet
      reboot raised two Port link down alarms before it, one of them 12 s after its device was
      back). Its alarm roots only what hangs off its port.
  11. **Planned disruption is not correlation.** A planned power action or reboot raises no alarm
     while its hold stands
     ([ADR-2927](/developer/architecture/decisions/adr-2927/)),
     so it never roots one.
- **Amended (#3357):** a promotion is the platform's act with an empty actor, so it writes no audit row and is no longer "audited as `promote`" ([ADR-3357](/developer/architecture/decisions/adr-3357/)). The alarm's `promoted_at` and its notification record it. Old rows stay.
- **Divergences and follow-ups:** discovery proposes `path` edges only
  ([ADR-2875](/developer/architecture/decisions/adr-2875/));
  proposing `signal` edges from routing data (a decoder's subscribed stream, a DSP's channel map)
  is the declared discovery rules of #3087, so `dependency_proposal` keeps its three kinds until then.
  **Amended (#4167):** the table is now `connection_proposal`, and its kinds are the connection kinds
  ([ADR-4167](/developer/architecture/decisions/adr-4167/)).
- **Rejected:** `function` or `service` as the kind's name (`signal` is AV's word for what flows);
  a role that changes behavior (one rule for every role keeps the correlation one function). **Amended (#3752):** the
  role `control` now does: it explains no alarm ([ADR-3752](/developer/architecture/decisions/adr-3752/)).
- **Amended (2026-12-16, #3697):** a system's cause is read from its own alarms: `impacted` only when every alarm
  holding it is a consequence of a root outside the system. A system alarm has an outside root only when
  every component alarm behind it does, and otherwise names the earliest inside root. The health row
  names the root of the earliest-opened holding alarm ([ADR-3331](/developer/architecture/decisions/adr-3331/)).
- **Amended (2026-12-17, #3737):** points 2 and 3 no longer hold as written. An upstream's outage explains an alarm below it only where
  that cause is defined, and not one that opened more than five minutes before it
  ([ADR-3737](/developer/architecture/decisions/adr-3737/)). An alarm raised by hand now always stands
  alone, so point 6's "a hand-raised one is due at the root's clear" no longer applies.
- **Amended (2026-12-18, #3633):** point 5 no longer holds as written. A root whose component the reader may not read is named by that component's name and label alone, with no id, message or times, and the console shows it as plain text ([ADR-3633](/developer/architecture/decisions/adr-3633/)).
- **Amended (2026-12-28, #3741):** point 3's flattening can miss an alarm another transaction holds. When an open alarm gets a
  new root and others still name it, their components are marked for the root check the rule sweep already runs, and
  they name the new root after it. They are not moved in the same step, so delivery locks no more alarm rows than before.
- **Amended (2026-12-28, #4132):** nor can a round see an alarm that has not committed yet. So when an alarm that named no
  open root moves under one, its own component is marked too, if something can sit behind it: a relationship leads down from
  it, of a kind a defined cause travels along. An alarm whose root has cleared counts, since one opening below it names it.
  The sweep checks a mark twice, the second time once every older transaction has ended, and finds the late alarm then. Not
  every alarm that moves is marked: 5,000 displays behind a switch would write 5,000 marks that find nothing.
- **Amended (2026-12-29, #4174):** the causes are correlation rules, and each has a time limit. An outage older than it
  explains nothing new, and among several at one distance the earliest wins only when it opened more than five
  minutes before the others. Point 3's check is wider too: a new outage also checks an open alarm that is already
  under another open root, as if the outage had opened first, so the order alarms open in does not change the answer ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
- **Amended (2026-12-31, #4510):** point 4 no longer holds as written. An alarm with a cause is held back only from
  people who can open the cause. Anyone else is told about their own component or system
  ([ADR-4510](/developer/architecture/decisions/adr-4510/)).
