---
title: "A correlation rule lists the events on each side"
date: 2027-01-01
status: Accepted
summary: "`event` and `related_event` are each a list. Any entry of one pairs with any entry of the other, under the rule's one time limit, relationship and type. `same_port` moves to the entry it is about, and a grouped alarm, a preview and an explanation name the pair that matched."
refs: [4591, 4174, 4197, 4198, 3759]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [rules and severity](/admin-guide/automation/rules/#several-events-in-one-rule), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms)
- **Decision:** (#4591)
  1. **Each side is a list** with at least one entry, and no most: every entry of one is paired with every entry of
     the other. Any event on one side pairs with any event on the other. The order
     of a list means nothing, and an event is listed once on a side.
  2. **A setting about one event stays on its entry:** `alarm_effect`, `caused` and `same_port`. `same_port` leaves
     `relationship`: it goes on the entry for the component at the upstream end of the connection, where the port is.
  3. **A `caused_by` rule still groups alarms,** so every entry names the value an alarm rule reads. A refusal names the
     entry, such as `related_event 2`.
  4. **The pair that matched is kept** on a grouped alarm and shown on it, in a preview and in the answer to why an alarm
     stands alone. It is the pair of the first step from the alarm, where a cause passes through another component.
  5. **One rule is still one rule:** one name, one switch, one time limit and one `when`. Of two pairs or two rules that
     fit, which is named does not depend on the order of a list.
  6. **One link per event per rule** for `related_to`, as before, to the nearest event any entry names.
- **Context:** one idea, such as "an outlet off or a dead PDU explains a component that went quiet or lost its link",
  took several rules.
- **Limit:** the one `when` is asked of every pair and cannot tell which event of a list happened. Two events that need
  different checks still need two rules.
- **Upgrade:** each saved rule and each earlier form of a rule becomes a list of one. The audit log is not rewritten: a row
  written before the upgrade keeps the shape a rule had then.
  An open grouped alarm gets the pair its rule named where that pair is what it and its cause are about, else none.
  A cleared one keeps none. Going back keeps the first entry of each list.
- **Rejected:** a list of pairs, which makes the writer spell out every combination. A name for the event in `when`, which
  is a change to the expression language and can be added later without changing the lists.
