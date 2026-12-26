---
title: "A system's health comes from its alarms, as a component's does"
date: 2026-12-16
status: "Accepted"
summary: "One path decides health for components and systems: rules raise alarms, and a system's health is its worst open alarm. Three shipped rules, `component-outage` (High), `component-degraded` (Average) and `system-incomplete` (Warning, no change to health), run once for a system and are bound at the platform (amended by #3756: a service in a slot has rules of its own). A slot's quorum decides when a fault matters, so a spare covers it; quorum 0 makes a slot optional; a component in no slot always counts. Warnings change no health. Slot impact and the `incomplete` health state are gone. What is installed decides which setup of a choice is in use. An upgraded install keeps each system's last health until the new rules have run."
refs: [3331, 3645, 3656, 3657, 3697, 3648, 50, 1002, 2895, 3102, 3200, 3363, 3624, 3756]
---

- **Date:** 2026-12-16 | **Status:** Accepted | **Pages:** [health](/concepts/health-and-alarms/health/), [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [standards](/admin-guide/catalog/standards/), [core entities](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled), [relationships](/concepts/fleet/relationships/#alarms)
- **Context:** A component's health has one source: its alarms
  ([#3331](https://github.com/hyperscaleav/omniglass/issues/3331)'s order of stages: values,
  rules, alarms, health, KPIs). A system's had two. Slot counting (a slot short of its quorum added
  its impact, and a slot short of parts never put in read `incomplete`) and system alarms both moved
  it, so two systems with the same fault could read differently depending on which path saw it. An
  earlier cut of this decision kept slot counting and ran two shipped rules once for each slot, with
  the slot's impact choosing the rule. That kept a second place to say what a fault means. The
  architect redirected it on 2026-12-16 ([#3645](https://github.com/hyperscaleav/omniglass/issues/3645),
  [#3697](https://github.com/hyperscaleav/omniglass/issues/3697)): a system's health should work the
  way a component's does, and a change in meaning should be a change to a rule.
- **Decision:**
  1. **One path.** Rules raise alarms and alarms move health, for components and systems alike. A
     system's health is its worst open alarm, and `healthy` when none affects health. Nothing else
     moves it.
  2. **Three shipped rules, run once for the system.** `builtin/component-outage` raises a High alarm
     when a component has an alarm that means outage and its slot has fewer working components than
     its quorum. `builtin/component-degraded` raises an Average alarm when a component has an alarm
     that means degraded and its slot has fewer healthy components than its quorum.
     `builtin/system-incomplete` raises a Warning when any slot has fewer components than its quorum.
     (**Amended (#3756):** a service in a slot has two rules of its
     own at Average, and the two component rules leave services out,
     [ADR-3756](/developer/architecture/decisions/adr-3756/).)
     Each opens at most one alarm on a system. *Working* means no open alarm with the effect outage.
     *Healthy* means no open alarm with the effect outage or degraded. Both are counted from alarms,
     never from `health`, and the rules match on the alarm's effect, so a severity level someone adds
     counts too.
  3. **Quorum decides when a fault matters.** While a slot has its quorum, a fault in it shows on the
     system's page and raises no alarm on the system, so a spare covers a fault. A component in no slot
     always counts, since nothing covers for it. Quorum can be 0, which makes a slot optional: neither an
     empty slot nor a fault in it raises an alarm. A quorum above the slot's capacity or below 0 is
     refused. One system can override a slot's quorum beside its `expected_input`, each set and
     withdrawn on its own.
  4. **Warnings change no health,** on a component or a system. The shipped Warning level's health
     effect is `none`. `incomplete` is no longer a health state: it is the third rule's Warning. It
     counts the components put in a slot, working or not, so one fault never raises both kinds of alarm.
     Old `incomplete` rows stay in the health history as they were.
  5. **Rules run on the system, not on a slot.** A rule reads `members`, `unslotted`, `slots`,
     `slot.<name>` (with `satisfying`, `healthy`, `quorum` and `members`) and `system["key"]`. A
     hand-written rule that reads one slot's member still runs once for each component in that slot. A
     rule in force at the platform may not name a slot, since none is on every system. `health` is never
     an input, by any path.
  6. **What is installed decides which setup of a choice is in use.** A choice holds groups of slots,
     called setups, and a system uses one. The setup with the most slots filled (working or not) is in
     use, then the one with the most working slots, then the one declared first. A fault never hands
     the choice to another setup, and a component in the setup not in use does not count.
  7. **Changed like any shipped rule.** A standard or a system turns a rule off or changes what it
     checks. The closest setting wins: system, then standard, then platform. To say "this component is
     dead, but the system is only degraded", lower that component's alarm to Average, or make the slot
     optional and write a rule on the standard that raises Average.
  8. **An alarm names only the faults that raise it,** each a component or a child system, with its
     slot when it has one. A dead spare in another slot is not named.
  9. **Cause says whether the trouble started outside.** A system is `impacted` when at least one open
     alarm holds it at its health and every such alarm is a consequence of a root outside the system.
     Otherwise it is `own`. Outside means not on the system, not on a member of it (in a slot or not),
     not on a system inside it at any depth, and not on a member of one of those. A system alarm is a
     consequence of an outside root only when every component alarm behind it has an outside root;
     otherwise it names the earliest inside root, and is chosen again when the set changes.
  10. **Timing.** A system rule's alarm opens at the newest input change its rule read, never before
      its root opened and never before the system's last recorded alarm change, so no health change is
      written with a time before the one already recorded. A person's write that causes the alarm (a
      component leaving a slot, an override withdrawn, a rule edited) is a floor too, so losing a spare
      never dates an outage to when the first component failed. The shipped rules wait for nothing.
  11. **On upgrade, each system keeps its last recorded health until the new rules have run.** Every
      system is evaluated against the shipped rules before health stops counting slots, so no system
      reads healthy by mistake in between. A one-row table records the switch. The switch then
      recomputes every component, system and location once, in sets. The switch waits at most 15
      minutes after the shipped rules are bound, so one system that cannot be evaluated never holds
      health for the rest. Such a system keeps its last recorded health until its rules run. A fresh
      install starts switched.
  12. **A child system fills a slot by its alarms** (#3657). A slot holds components or systems. A child
      in a slot works unless it has an open alarm that means outage, the same test as a component, so
      health never moves health. A child in no slot moves nothing.
      **Amended (#3755):** a slot is filled through membership, and any system may fill a slot on any
      other, not only a child of it. The test above is unchanged: a system in a slot works unless it
      has an open alarm that means outage.
      **Amended (#3756):** a service fills a slot through its manages relationship instead, and never
      becomes a member ([ADR-3756](/developer/architecture/decisions/adr-3756/)).
- **Listed changes on upgrade,** each proved by its own case in the before-and-after test over the lab
  fleet: a slot short because a component failed reads by that component's alarm, not by impact; a slot
  that had impact `none` no longer hides a fault until its quorum is set to 0; a component in no slot now
  moves its system; an Average alarm now degrades its system unless its slot still has enough healthy
  components; a Warning no longer degrades a component or a system; an `incomplete` system reads
  `healthy`, or what its alarms say, and opens a Warning; a root on a member inside the system, or on the
  system itself, reads `own`; an outside root makes any system alarm a consequence that reads `impacted`
  and does not page; a hand-written system alarm whose failing member is a root becomes its consequence
  and stops paging; a location follows its systems; system rule alarms are dated at their newest input
  change.
- **Rejected:**
  - **Rules that run once for each slot** (the first cut of this decision). It needed `per_slot`, `each`
    and one alarm for each slot, and it left slot impact as a second place to say what a fault means. One
    run per system, with the slots as values a rule can read, does the same work in one model.
  - **Slot impact picking the rule.** A fault's meaning belongs to its alarm's level and to the slot's
    quorum, not to a third setting. Impact is removed without conversion. The cost is real: a lab slot
    that read "dead, but only degraded" now reads an outage until its alarm is lowered or its slot is
    made optional.
  - **`incomplete` as a health state.** An empty slot is not a fault, but a health value ranked between
    `healthy` and `degraded` was one more state every surface had to draw and every rule had to treat
    apart. A Warning shows the gap and moves nothing.
  - **Any fault taking the system down whatever its quorum.** A system with a spare would then read as
    broken, and redundancy would mean nothing.
  - **A separate health engine that sets a system's state from rules over its children,** with alarms
    only paging: two engines with two kinds of cause, while components stay alarm-driven.
  - **Counting every consequence as `impacted`:** a system's own dead display would read as someone
    else's fault.
  - **Switching at the migration:** health would stop counting slots before any rule had run, and an
    upgraded fleet would read healthy for a tick.
- **Amends:** [ADR-0050](/developer/architecture/decisions/adr-0050/) (a slot no longer adds its impact),
  [ADR-2895](/developer/architecture/decisions/adr-2895/) and #3102 (a system's cause is read from its
  alarms and whether their roots are outside it), [ADR-3200](/developer/architecture/decisions/adr-3200/)
  (alarms are a system's only health input), and [ADR-0146](/developer/architecture/decisions/adr-0146/)
  (the standard site reads the system as lists). Supersedes
  [ADR-0122](/developer/architecture/decisions/adr-0122/) (`incomplete`) and
  [ADR-2459](/developer/architecture/decisions/adr-2459/) (a component in no slot now counts). Built on
  today's tables. **Amended (#3755):** slot fills now hang on membership rows (`slot_fill`).
  **Amended (#3756):** or on a manages row, for a service
  ([ADR-3756](/developer/architecture/decisions/adr-3756/)). A system with empty slots reads
  healthy while its Warning is open, until a "not in service" state arrives
  ([#3648](https://github.com/hyperscaleav/omniglass/issues/3648)).
