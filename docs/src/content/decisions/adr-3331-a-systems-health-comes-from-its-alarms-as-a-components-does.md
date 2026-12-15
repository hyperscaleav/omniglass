---
title: "A system's health comes from its alarms, as a component's does"
date: 2026-12-15
status: "Accepted"
summary: "One path decides health for components and systems: rules raise alarms, and alarms move health. A system's health is the worst of its open alarms, plus `incomplete` for a slot short of parts never put in. Two shipped per-slot rules, `slot-outage` (high) and `slot-degraded` (warning), are bound at the platform and changed through binding overrides; one system can override a slot's impact and quorum. Cause is `impacted` only when every alarm holding the system is a consequence of a root outside it. An upgraded install keeps slot counting until the slot rules have run on every marked system, then switches once."
refs: [3331, 3645, 3656, 3657, 50, 1002, 2895, 3102, 3200, 3363, 3624]
---

- **Date:** 2026-12-15 | **Status:** Accepted | **Pages:** [health](/concepts/health-and-alarms/health/), [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [standards](/admin-guide/catalog/standards/), [core entities](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled), [relationships](/concepts/fleet/relationships/#alarms)
- **Context:** A component's health has one source: its alarms
  ([#3331](https://github.com/hyperscaleav/omniglass/issues/3331)'s order of stages: values,
  rules, alarms, health, KPIs). A system's had two. Slot counting (a slot short of its quorum adds its
  impact) and system alarms (raised by system rules) both moved it, so two systems with the same fault
  could read differently depending on which path saw it. Slot counting cannot say "outage only if no
  display has a picture and a call is on", and the relationship model
  ([ADR-3624](/developer/architecture/decisions/adr-3624/)) lets child systems and services fill slots,
  which would have needed a third cause rule. The health-model ruling on #3331 (2026-12-14) and the
  architect's rulings on [#3645](https://github.com/hyperscaleav/omniglass/issues/3645) (2026-12-15)
  settle it.
- **Decision:**
  1. **One path.** Rules raise alarms and alarms move health, for components and systems alike. A
     system's health is the worst of its open alarms' health effects, or `incomplete` when nothing
     worse holds and a slot that counts is short of parts that were never put in; `healthy` when
     neither applies. The system's health read serves the recorded health, its `reason` names the
     alarm holding it, and `slots[]` stays as information.
  2. **Two shipped rules check every slot.** `builtin/slot-outage` (severity `high`) and
     `builtin/slot-degraded` (`warning`) are official system event rules that run once per slot,
     reading it as `each`. Each fires on a slot whose impact matches when fewer of its members are
     `satisfying` than its quorum and at least one assigned member is not. A member is `satisfying`
     unless it has an open outage-level alarm, so the rules read alarms, never `health`. Both have no
     sustains. Their levels are official and cannot be edited, so no edit leaves a rule without a
     level of its effect.
  3. **On everywhere, changed like any shipped rule.** The boot seed binds both at the platform, so
     they apply to every system, a one-off system included. A standard or a system turns them off or
     changes them through the binding overrides every rule has; the most specific binding wins.
  4. **One slot in one system.** A system can override a slot's `impact` and `quorum` beside its
     `expected_input`, each set and withdrawn on its own. Impact `none` drops the slot from the slot
     rules and from `incomplete` in that system alone. A quorum below 1 or above the slot's capacity is
     refused. The write needs `system:update`, is audited, and recomputes the system's health.
  5. **Cause says whether the trouble started outside.** A system is `impacted` when at least one open
     alarm holds it at its health and every such alarm is a consequence of a root outside the system.
     Otherwise it is `own`. Outside means not on the system, not on a member of it (in a slot or not),
     not on a system inside it at any depth, and not on a member of one of those. A system alarm's
     roots come from each failing member's open outage-level alarms, checked before `explains`; a
     per-slot alarm is a consequence of an outside root only when every failing member's root is
     outside, and it is rooted again whenever its failing set changes. The health row names the root
     of the earliest-opened holding alarm, `own` or `impacted`; a root alarm names itself.
  6. **Timing.** A system rule's alarm opens at the newest input change its rule read, never before
     its root opened and never before the system's last recorded alarm change, so no transition is
     written with a time before the one already recorded.
  7. **The switch.** A one-row table records when the boot seed first bound the slot rules. The upgrade
     marks every system with a slot of impact other than `none` due. Health keeps counting slots until
     no mark made at or before that time remains (a newer re-mark counts as drained), then flips once
     to alarms and recomputes every system and location. A fresh install starts switched.
  8. **A child system fills a slot by its alarms** (#3657). A slot holds components or systems; one
     that holds systems takes only the system's own children, and may name the standards they must be
     built to (none named accepts any). A child in a slot is `satisfying` unless it has an open
     outage-level alarm, the same test as a component, so health never moves health; its flip into or
     out of outage marks its parent for its rules. A child in no slot moves nothing. A rule reads a
     child's values through the slot, never its `health`. A child in a slot cannot be moved or deleted
     until it is taken out; putting it in or taking it out needs `system:update` on both systems.
- **Listed changes**, on purpose and each proved by a case in the parity test over the lab fleet:
  a root on a member inside the system reads `own`; a root on the system itself (one rule explaining
  another) reads `own`; an outside root makes any system alarm a consequence that reads `impacted`
  and does not page; a hand-written system alarm whose failing member is a root becomes its
  consequence and stops paging; the named root is the root of the earliest-opened holding alarm, and
  an `own` system whose member failed on its own now names that member's alarm; a location's row
  follows its systems'; system rule alarms are back-dated to their newest input change; slot alarms
  show in alarm lists and counts and write fired and cleared events.
- **Rejected:**
  - Generated rule rows per slot (the 2026-12-14 draft): a row per slot per standard to keep in step,
    with overrides refused. Two shipped rules changed through ordinary overrides do the same work.
  - A separate health engine that sets a system's state from rules over its children, with alarms
    only paging: two engines with two kinds of cause, while components stay alarm-driven.
  - Keeping slot counting and system alarms side by side: the two paths remain.
  - Counting every consequence as `impacted`: a system's own dead display would read as someone
    else's fault.
  - Switching at the migration: health would stop counting slots before any slot rule had run, and an
    upgraded fleet would read healthy for a tick.
- **Amends:** [ADR-0050](/developer/architecture/decisions/adr-0050/) (a slot no longer adds its
  impact directly; its slot rule's alarm does), [ADR-2895](/developer/architecture/decisions/adr-2895/)
  and #3102 (a system's cause is read from its alarms and whether their roots are outside it), and
  [ADR-3200](/developer/architecture/decisions/adr-3200/) (alarms and `incomplete` are a system's only
  health inputs). Built on today's tables; #3624 phase 4 moves slot fills into relationships.
