---
title: "A standard evaluates its slots together and raises an alarm on the system"
date: 2026-12-05
status: "Accepted, amended (#3224, #3697)"
summary: "An alarm may be owned by a system (amending ADR-0050): a standard rule, a new standard_rule row on the standard, evaluates the system's slots together over an environment generated from the standard (slot.<name>[\"<key>\"], exact key names in brackets checked at save), raises on the system naming its slots and the member it evaluated in each, and moves the system's health directly by its level's health effect beside the slots. A multi-member slot is evaluated once per member; a slot that is empty or on the choice not taken makes a rule that reads it not apply; clear means resolved, and a member leaving its slot clears its alarm as replaced. A system alarm is read under the system's read scope, each member named only within the reader's component read, and is routed by action rules like any alarm."
refs: [3200, 3204, 3205, 3206, 3207, 3208, 3209, 3210, 3211, 3212, 3213, 3175, 2895, 1002]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [health](/concepts/health-and-alarms/health/#a-systems-health-comes-from-its-alarms), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#the-alarm-a-stateful-entity)
- **Decision:** (#3200, the architect's approval of 2026-12-05, and the boundary ruled on #3175: a
  component alarm states a universal single-box truth; a condition that only means something because
  of how components are combined is evaluated by the standard over its slots and raised on the system.)
  1. **An alarm has an owner arc** (#3204), as event, sample and property value already do:
     `owner_kind` is `component` or `system`, exactly one of `component_id` and `system_id` is set (a
     CHECK), and one alarm per `(system, dedup_key)` is open at a time, as one per
     `(component, dedup_key)` is. A system alarm names the slots it is about in `alarm_slot`, with the
     member it evaluated in each (kept as an id, named at read time).
  2. **Its health path is direct.** A system takes the worst of its slot contributions and its own open
     alarms' severity `health_effect`; the recorded cause is `own`, or `impacted` when the alarm is
     itself a consequence. This amends [ADR-0050](/developer/architecture/decisions/adr-0050/), whose
     chain reached a system only through its slots: a system alarm is a new link beside slot
     impairment, not an impairment of the slots it names (the architect chose this over routing it
     through slot `impact`).
  3. **Read under the system's scope.** A system alarm rides `system:read`: the system's alarm list,
     its health report and, inside the fleet queue (still gated by `component:read`), the systems in
     the caller's system read. A member it names is named only where the reader's `component:read`
     admits it, the rule of #3040. Notifications follow the same arc (`notification.system_id`); a
     person is told, and a notification read, only where their system read admits the system.
  4. **A standard rule** (#3205) is its own `standard_rule` row on the standard (not an owner kind on
     `event_rule`: its environment, dispatch and owner differ), authored under `standard:update`. Its
     environment is generated from the standard when the rule is saved: `slot.<name>` (or
     `slot["<name>"]`) per declared slot, each key by its exact name in brackets (no snake_case), a
     property as its current value, a metric as its current number (Fred, 2026-12-05), one instance
     as `[<instance>]`, and the declarations `expected_input`, `route_instance` and `member`. An unknown
     slot or key, or a rule reading no slot, is refused at save with its line and column; the keys it
     reads on each slot are stored beside it (`standard_rule_read`) as the dispatch index.
  5. **Slot declarations** (#3206) are a small fixed set: `expected_input` on the slot with a per-system
     override that survives a change of the default, and `route_instance` on the system's assignment
     (set with `:setRoute`, under the staffing guard on both ends).
  6. **Preview is no oracle.** A preview binding holding a member outside the caller's component read is
     not evaluated for that caller (no outcome, one fixed reason), since a draft over the member's keys
     would otherwise read its values back.
  8. **Evaluating** (#3207). A standard rule is evaluated on a member's change of a key it reads and on a
     membership, declaration or rule change, never by a fleet sweep, each due system once per sweep
     tick however many samples landed. The landed batch writes nothing for it: a batch with no key any
     rule reads costs no statement (the process holds the key set, refreshed on its own rule writes and
     every tick, a key gained elsewhere re-marking the systems that read it), and one with such a key
     costs one read, the dispatch index from (component, key) to the systems whose rules read it, the
     systems held in memory until the batch commits. Raise and clear are conditional writes (one open
     alarm per identity; a clear only of an open alarm), so two overlapping evaluates never double-raise or
     lose a clear; a mark lost to a crash is caught by the tick's reconcile, which re-evaluates the systems
     whose members' read keys changed since its watermark. Evaluating is held per system behind
     `EvaluationHolder` (today this process holds every system, its epoch fixed at start). Multi-replica
     evaluating is the high-availability epic that absorbs #2617 and #419 under ADR-3216: it plugs
     JetStream marks and KV leases in behind `EvaluationHolder`, and this epic builds no JetStream seam
     (Fred, 2026-12-05). A cache may only save work: correctness is the persisted state (open alarms,
     streaks) plus the holder. A config change (a rule, a slot declaration, a membership) marks its
     systems in Postgres (`standard_rule_due`), atomic with the write: the ADR-0148 exception
     ADR-3216 names. A process learns another's rule keys on its next tick, and a key it gained marks
     every system whose rules read it, so a sample landed meanwhile is evaluated anyway.
  9. **Measured, not asserted** (#3207, this branch, a 12-core worker, Postgres 18 in a container):
     a changed property batch is 9 statements with no rule reading its key and 10 with one
     (the dispatch read; `TestABatchCarryingARuleReadKeyCostsOneRead` pins it), and writes no row for
     the rules. One rule's evaluation is 1.4 µs (11 allocations); one system evaluated with nothing changed
     is 1.1 ms, its reads; a burst that flips every member's signal (raising or clearing an alarm per
     system, health recomputed) costs 2.2, 4.8 and 17.7 ms of batch and 6.8, 5.9 and 5.8 ms of evaluation
     per system at 1, 10 and 50 systems. Evaluation is under 0.3% of a evaluation, so **no fingerprint
     cache**: it would save microseconds beside a millisecond of reads, and could only add a way to
     skip a transition. At 3,000 systems, with properties change-only, a evaluation follows a member's
     change of a read key: at one change per system per minute, 50 evaluations a second, about 55 ms of
     evaluating a second across the fleet, reads only, with a write only when an alarm raises or clears.
  10. **Correlation by declaration** (#3209): a rule's `explains` names the rules whose alarms its alarm
      roots on a slot and member both name, onto ADR-2895's root model (`root_alarm_id`, suppressed
      notifications, an impacted cause). A consequence whose root clears is re-rooted under another
      explaining alarm or promoted on the next evaluation of its system and announced as raised. A
      member's own component alarms raised in the same window are not adopted by a system root: they
      keep the dependency correlation they have (a follow-up).
- **Accepted, for now:** an author holding `standard:update` can save a rule over a member they cannot
  read and watch the system's alarm from their system read: the rule is itself a evaluation over that
  member. The architect accepted it as an author's privilege (2026-12-05); once #3180's owned variants
  land, authoring a rule will require `component:read` over the owner's scope.
- **Why:** A routing mismatch is the control processor and the projector disagreeing; neither is
  broken alone, and an alarm on either would tell the wrong team the wrong story. The room is what is
  broken, so the room carries the alarm and its health says so.
  7. **The fleet queue opens on either tier** (Fred, 2026-12-05): `GET /alarms` is gated
     `component:read` or `system:read` (a second stamp, `x-omniglass-alternate-permission`), and each
     row is read on its own tier, a component's alarm within component read, a system's within system
     read. **`alarm` and `notification` scopes resolve on both tiers**, each root matched against its own
     tier's chain (telemetry's precedent), so a system alarm is acknowledged (and its notification
     retried) under a grant scoped to the system. A system alarm is acknowledged at
     `POST /systems/{name}/alarms/{id}:acknowledge`, and snoozed on its identity (system, dedup_key) at
     `:snooze` and `:unsnooze` (#3211), `alarm_snooze` gaining the owner arc.
- **Divergences:** A system alarm is not correlated along component dependencies. Each system recompute reads its own open alarms, one
  statement per system on every alarm write that reaches it (the alarm cost pin moves from
  `16 + 5*S + 4*L` to `16 + 6*S + 4*L`).
- **Interim:** the `standard_rule` table, its routes and its evaluator are this decision's first cut.
  Under the architect's ruling of 2026-12-05 (one event rule primitive at every level, one evaluation
  pipeline for every rule kind), #3224 decides the storage standard rules converge into, and #3249
  replaces the evaluator. Rules already written are migrated forward, not lost.
- **Amended 2026-12-06 (#3224):** point 4's `standard_rule` is now `system_event_rule`, a namespaced
  catalog entry bound to standards and systems, writing system-owned events and opening the system's
  alarm only when it carries a severity; `/standards/{namespace}/{id}/rules` is retired into
  `/system-event-rules` and its bindings ([ADR-3224](/developer/architecture/decisions/adr-3224/)).
- **Amended (#3356):** point 8 says each due system is evaluated once per sweep tick. Systems are now
  evaluated on the pipeline's 1 s tick, and a pending streak's `due_at` makes a system due
  ([ADR-3359](/developer/architecture/decisions/adr-3359/)).
- **Amended (2026-12-16, #3697):** alarms are a system's only health input. Point 2's "beside the slots" is gone. A rule that
  reads the whole system runs once and reads the members as lists; a rule that reads one slot's member
  still runs once for each component in the slot ([ADR-3331](/developer/architecture/decisions/adr-3331/)).
