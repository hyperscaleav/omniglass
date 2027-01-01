---
title: "A related_to rule links two events and changes nothing else"
date: 2027-01-01
status: Accepted
summary: "A correlation rule of type `related_to` shows two events on each other, one of which may have opened no alarm. It never groups, holds back a notification or moves health. A pass on the server's clock makes the links, so landing an event and opening an alarm do no matching."
refs: [4198, 4174, 4197, 3638, 3759]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [rules and severity](/admin-guide/automation/rules/#correlation-rules), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#two-events-that-are-related)
- **Decision:** (#4198)
  1. **It is only shown.** A link is its own row. Nothing that groups alarms, tells people or works out health reads it.
  2. **Only this type reaches further.** `related_to` may name a registered event type, and may ask for two events in the
     same system in place of a connection. `caused_by` may do neither: grouping on a looser match could hide a real fault.
  3. **Same system includes the same component,** in a system or not. A component in two systems matches events of both.
     A connection is followed one step.
  4. **One link per event per rule, to the nearest one before it** by the time the server received them, never a sender's
     time. With none before it, the nearest received after it, within the rule's time limit and never more than five
     minutes, as a cause may be noticed after what it caused. A later pass only replaces a link with a better one, so the
     order the two are seen in does not change the answer.
  5. **A pass on the server's clock makes the links,** about every five seconds. Landing an event and opening an alarm do
     no matching. One pass runs at a time across servers, and a rule holds one link per event by a key in the database.
  6. **A rule links the events received since it was last switched on or changed.** The other side may be older, as far
     as the time limit looks.
  7. **A link stays** when its rule is changed, switched off or deleted, under the name the rule had. It goes when either
     event or alarm goes. A service's event that moves to another component takes its end of the link with it.
  8. **Someone who may not open the other end is told its component's or system's name and label,** as a hidden cause is
     named ([ADR-3869](/developer/architecture/decisions/adr-3869/)): no id, time, type, severity, message or rule. One
     entry stands for all its events, so their number does not show. One function decides this for every read. The
     architect ruled it on 2027-01-01, in place of the first cut's telling them nothing.
- **Amends** [ADR-4197](/developer/architecture/decisions/adr-4197/) point 11: `caused_by` is no longer the only type.
- **Context:** an operator who sees that one fault often follows a firmware change wants to see the two together, without
  claiming one caused the other.
- **Rejected:** matching as each event lands, which would add work to every event for a feature that changes nothing
  urgent. A link as a kind of cause with grouping turned off, since every read of a cause would then have to skip it.
