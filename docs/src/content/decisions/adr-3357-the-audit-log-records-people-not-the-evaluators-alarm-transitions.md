---
title: "The audit log records people, not the evaluator's alarm transitions"
date: 2026-12-07
status: Accepted
summary: "An alarm the rule evaluator opens or clears on its own writes no audit row, since the alarm row and its fired and cleared events record it; every alarm change a person makes still writes one naming them. The alarm timeline reads events for evaluator transitions and audit rows for people"
refs: [3357, 3340]
---

- **Date:** 2026-12-07 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [audit trail](/concepts/access/audit/), [alarms](/user-guide/daily-work/alarms/), [ADR-1318](/developer/architecture/decisions/adr-1318/), [ADR-2877](/developer/architecture/decisions/adr-2877/), [ADR-2895](/developer/architecture/decisions/adr-2895/)
- **Decision:** Amends [ADR-0145](/developer/architecture/decisions/adr-0145/): an alarm's timeline is
  still its events plus its audit rows, but a raise or clear whose actor is the system (the evaluator's,
  an empty actor) writes no audit row. The alarm row and the rule's fired and cleared events record it,
  and the timeline reads those. Every change a person or their token makes keeps its row naming them: an
  acknowledge, a snooze, a hand-raised alarm, a manual clear, and an open or clear a rule edit causes
  (the editor is the actor). Old audit rows stay; nothing is deleted or migrated, only new evaluator
  transitions stop writing them. The same holds for the platform's own snooze end and
  promotion of a consequence, whose actor is empty too.
- **Context:** The evaluation bench (#3340) showed the audit insert, a full JSON image of the alarm, as
  one more write per transition on the hot path, duplicating the event the same transaction writes. The
  audit log answers who changed what; an evaluator's transition has no who. A clear that ended an
  instance (#2888) carried its reason and sentence in the audit image, so that cause now rides the rule's
  clear event (attribute `reason`, and the sentence as its message), which the timeline already reads,
  and the alarm row itself (a nullable `cleared_reason`), so a rule with no clear event type keeps it
  too; the timeline reads a clear line from the row when neither an event nor an audit row recorded it. Rejected: keeping the row and batching it (#3351 batches the
  remaining writes), and tagging evaluator rows so a reader filters them, which keeps the write cost.
