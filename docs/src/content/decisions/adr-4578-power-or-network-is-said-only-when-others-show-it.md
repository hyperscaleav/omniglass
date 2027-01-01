---
title: "Power or network is said only when other components show it"
date: 2027-01-01
status: Accepted
summary: "A component that stops answering says nothing of why. The shipped rules name lost power only when what else that component powers has stopped and another on its network still answers. Otherwise the reason is Upstream down. A rule's when reads the two lists live, the one exception to saving values as an alarm opens."
refs: [4578, 4174, 4197]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [expressions](/concepts/rules/expressions/), [rules and severity](/admin-guide/automation/rules/#correlation-rules)
- **Decision:** (#4578)
  1. **A `when` reads two lists of each event's component:** `powers`, what runs on its power alone (no second feed and no
     battery), and `network_peers`, the others on its switch. A member is `down`, it stopped answering, or `answers`, it
     has answered all along, or neither when nobody checked it since the outage began. Nothing is proven by neither.
  2. **Two shipped rules speak of power.** `upstream-power-lost` is `all(related_event.powers, .down) && any(related_event.network_peers, .answers)`.
     `upstream-down`, new, is `none(related_event.powers, .answers)`. `all()` of an empty list is false, as a rule is
     compiled, so an empty list proves nothing.
  3. **Of two rules that fit, the one whose `when` reads more is named,** and a person's own rule wins a tie with a
     shipped one. So the sharper reason is said when it holds, and nobody has to set a priority.
  4. **The reason is checked again** while the alarm is within the rule's time limit and the cause is open, by the rule
     sweep. It only gets sharper, and nobody is told again. An alarm that no rule fits any more comes apart and is told.
     The lists are not read as an alarm opens: a shipped rule claims nothing from an empty one, and a person's rule
     that reads one waits for the sweep.
  5. **The lists are read live, not saved.** This is the exception to [ADR-4197](/developer/architecture/decisions/adr-4197/)
     point 6. That point keeps a value from changing what a rule said of an alarm. Here what other components show is
     the thing being asked, and it arrives after the alarm opens. They are read once for a whole check, only when a rule
     that reads a list can apply, and never for an alarm that has closed: a preview of those counts them as not saved.
  6. **A component is not put down to lost network on one it powers.** A switch on a PDU that carries the PDU's
     network is not why the PDU stopped: the PDU is the root, whichever opens first, while a rule about power fits
     the switch. This narrows ADR-4174 point 8, which gives a loop to the alarm that opened first.
  7. **A caller is told no rule** when the reason was read off a component they may not open.
- **Context:** a PDU that lost power and a PDU that lost its network both stop answering, and so does what they power. The
  one rule that spoke of power claimed it whenever the PDU and the display were both down.
- **Rejected:** each scenario of #4578 was run, in every order the alarms can open, against other forms.
  Requiring only that nothing the PDU powers reads up (`!.down`) failed seven of them, a switch nobody monitors among
  them. `answers` meaning reads up now, without asking whether it stopped since, failed power coming back. A fallback
  with no `when` failed a display that failed alone while the PDU's port was dark. Claiming power only when the PDU
  powers two or more failed three of the cases the issue gives as power lost. Rules bound to a PDU product are
  ruled out by the issue: what shows lost power is the same for every product.
- **Limits:** a PDU that powers one component, with a peer still answering, reads that component's own failure as lost
  power if the PDU's network port goes dark at once. A PDU that powers its own switch, where only the switch dies,
  groups under the PDU as `upstream-down` unless something else it powers still answers. A person's rule that claims
  on what is missing, such as `none(related_event.network_peers, .answers)`, is true while nothing has been checked,
  and its reason stays. Nor does a rule that reads a list replace a reason a shipped rule that reads none gave.
