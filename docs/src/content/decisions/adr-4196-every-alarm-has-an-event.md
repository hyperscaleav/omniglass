---
title: "Every alarm has an event"
date: 2026-12-28
status: Accepted
summary: "Every alarm names the event that opened it: a rule's fire event, or `alarm-raised` when a person raised it. One save writes the alarm, its event, its cause and its notifications, in that order. Turning a severity on writes no second event: the alarm names the one from when the rule fired"
refs: [4196, 4174, 1159]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/), [events](/concepts/telemetry/events/), [properties](/concepts/telemetry/properties/), [alarms](/user-guide/daily-work/alarms/), [event types](/admin-guide/catalog/events/), [ADR-0145](/developer/architecture/decisions/adr-0145/), [ADR-0161](/developer/architecture/decisions/adr-0161/)
- **Decision:** An alarm names the event that opened it, in `alarm.opening_event_id`.
  1. **A person's raise writes `alarm-raised`, and the clear of that alarm writes `alarm-cleared`.** Both
     say who did it. A rule's alarm keeps its rule's own events and gets neither, even when a person
     clears it. Only a person's raise or clear may write the two types: a rule, a push and a command
     are refused, as they are for a command's own events.
     The two names are now reserved. An operator's own type of either name takes no more events, and a
     rule that wrote one is moved to `rule-fired` or `rule-cleared` by the upgrade, so it keeps raising
     its alarms. Events already written keep their type.
  2. **One save writes, in this order: the alarm, its event, its cause, its notifications.** So whatever
     chooses a cause can read the event. The event's id is drawn before either row is written, so each
     can name the other with no extra update.
  3. **An alarm opened late names the event from when its rule fired.** Turning a severity on for a rule
     that already fired writes no second event, as [ADR-0145](/developer/architecture/decisions/adr-0145/)
     point 5 rules. The firing keeps the id of its event (`fire_event_id`). A firing from before the
     upgrade is matched to its event by its rule and time. If it never had one, its event is written
     then, dated when the rule fired.
  4. **An alarm that opens always has its event.** If a system rule's own event type is refused, the
     event is written as `rule-fired`. The rule still opens its alarm, as it did.
  5. **Alarms from before the upgrade may name no event,** and every reader copes. The clear of a
     hand-raised one writes no event, since no event opened it.
  6. **The event behind an open alarm is kept.** The only events cleaned up today are those of a
     service's record no link ever claimed, and no alarm names one. When events get a retention
     setting (#1159), it must skip an event an open alarm names.
- **Context:** Correlation rules (#4174) read events to choose an alarm's cause, so an alarm with no event
  could not be one they read. A hand raise wrote only an audit row, and an alarm opened by a severity
  edit named nothing. Rejected: finding the event by its `alarm_id`, which a late alarm's event does
  not carry and which would need its own index on a large table; writing the event first and the alarm
  second, which needs an update to name the alarm; and a second event for a late alarm, which would
  put two starts in one firing.
