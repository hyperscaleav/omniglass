---
title: "Power or network is said only when other components show it"
date: 2027-01-01
status: Accepted
summary: "A component that stops answering says nothing of why. The shipped rules name lost power only when what else that component powers has stopped and another on its network still answers. Otherwise the reason is Upstream down. A rule's when reads what is upstream and downstream, two steps out, live: the one exception to saving values as an alarm opens."
refs: [4578, 4174, 4197]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [expressions](/concepts/rules/expressions/), [rules and severity](/admin-guide/automation/rules/#correlation-rules)
- **Decision:** (#4578)
  1. **A `when` reads what is around each event's component.** `event.component` and `related_event.component` each
     have `upstream` and `downstream`, and under each what the relationship carries, by the connection catalog's protocol names, plus `power`
     (`ac_power` and `poe` together). Each is a list with one entry for each connection. An entry has `down`, it stopped
     answering, `answers`, it has answered all along, `has["<key>"]`, it reports that key, and `upstream` and
     `downstream` once more. Neither `down` nor `answers` means nobody checked it since the outage began, and nothing is
     proven by it. Two steps is the most. A third step, or a name not in the catalog, is refused as the rule is saved.
  2. **Two shipped rules speak of power.** Both start from what runs on the cause's power alone:
     `let fed = filter(related_event.component.downstream.power, len(.upstream.power) == 1 && !.has["battery-charge"])`.
     `upstream-power-lost` is then `any(fed, .down) && all(fed, .down) && any(related_event.component.upstream.network, any(.downstream.network, .answers))`.
     `upstream-down`, new, is `none(fed, .answers)`. The language's `all()` of an empty list stays true: the rule says
     `any()` itself. Where `upstream-power-lost` was switched off, `upstream-down` arrives switched off.
  3. **Of two rules that fit, the one whose `when` reads more is named,** and a person's own rule wins a tie with a
     shipped one. So the sharper reason is said when it holds, and nobody has to set a priority.
  4. **The reason is checked again** while the alarm is within the rule's time limit and the cause is open, by the rule
     sweep. The limit runs from the later of the raise and the event time, and alarms are checked in the order they
     opened. It only gets sharper, and nobody is told again. An alarm that no rule fits any more comes apart and is told.
     The lists are not read as an alarm opens: `upstream-power-lost` claims nothing from an empty one,
     `upstream-down` fits it, and a person's rule that reads one waits for the sweep, also where a rule that reads
     none grouped the alarm as it opened. With `upstream-down` off, nothing groups a power outage as it opens, so the
     sweep asks `upstream-power-lost` of the alarms that stand alone too.
  5. **The lists are read live, not saved.** This is the exception to [ADR-4197](/developer/architecture/decisions/adr-4197/)
     point 6. That point keeps a value from changing what a rule said of an alarm. Here what other components show is
     the thing being asked, and it arrives after the alarm opens. They are read once for a whole check, only the steps and
     keys the enabled rules name, only when a rule that reads one can apply, and never for an alarm that has closed: a preview of those counts them as not saved. When a root clears, the alarms under it
     are checked again with the lists read, one read for alarms that share components. Without the lists,
     `upstream-down` would group an alarm again even though a component the cause powers was just seen answering.
  6. **A component is not put down to lost network on one it powers.** A switch on a PDU that carries the PDU's
     network is not why the PDU stopped: the PDU is the root, whichever opens first, while a rule about power fits
     the switch. This narrows ADR-4174 point 8, which gives a loop to the alarm that opened first.
  7. **A caller is told no rule** when the reason could have been read off a component they may not open: any
     component a step or two out, along the paths that rule or any rule in force names, from any component on the way
     from the alarm's up to its cause. Which rule was named turns on what all of them read, so this also covers an alarm named by a rule that reads no
     list, where a rule that reads one is on the same value and protocol.
- **Context:** a PDU that lost power and a PDU that lost its network both stop answering, and so does what they power. The
  one rule that spoke of power claimed it whenever the PDU and the display were both down.
- **Rejected:** two lists made for the shipped rules, what a component powers and its peers on the network. They
  answered the scenarios, but a person could ask nothing else, and each new question would need a new list. Also
  rejected, each run against the scenarios of #4578 in every order the alarms can open: requiring only that nothing the
  PDU powers reads up (`!.down`) failed seven of them, a switch nobody monitors among them. `answers` meaning reads up
  now, without asking whether it stopped since, failed power coming back. A fallback with no `when` failed a display
  that failed alone while the PDU's port was dark. Claiming power only when the PDU powers two or more failed three of
  the cases the issue gives as power lost. Rules bound to a PDU product are ruled out by the issue: what shows lost
  power is the same for every product.
- **Limits:** a PDU that powers one component, with a peer still answering, reads that component's own failure as lost
  power if the PDU's network port goes dark at once. A PDU that powers its own switch, where only the switch dies,
  groups under the PDU as `upstream-down` unless something else it powers still answers. A person's rule that claims
  on what is missing, such as `none(related_event.component.upstream.network, .answers)`, is true while nothing has been checked,
  and its reason stays. Nor does a rule that reads a list replace a reason a shipped rule that reads none gave. A
  cause that answers counts among what is on its own switch. A member shows `down`, `answers` and `has`, not its
  values (#4596).
