---
title: "What caused what is a rule people can see"
date: 2026-12-29
status: Accepted
summary: "The three causes in the code are three shipped correlation rules in a table. Each can be switched off, each has a time limit of ten minutes, and each grouped alarm names the rule, its direct cause and the relationship between them. The API says why an alarm is grouped, or why it is not. A rule that cannot be asked links nothing, and people are told."
refs: [4174, 2895, 3737, 3752, 3869, 4196, 3635, 3638, 4166, 4197, 4198, 4574, 4591]
---

- **Date:** 2026-12-29 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [alarms](/user-guide/daily-work/alarms/#one-outage-not-a-storm), [rules and severity](/admin-guide/automation/rules/#correlation-rules)
- **Decision:** (#4174)
  1. **A correlation rule is a kind of rule of its own.** It names an event, a related event, the
     relationship that joins their two components, and the longest time between them. There is one small list
     for the whole platform. A rule is never bound to a product, a component or a system.
     **Amended (#4591):** a rule names a list of events and a list of related events, and any one of one pairs
     with any one of the other ([ADR-4591](/developer/architecture/decisions/adr-4591/)).
  2. **The three causes in the code are now three shipped rules:** `upstream-down`, `switch-port-down` and
     `source-down`. Like a shipped action rule, only the switch of a shipped rule is the operator's, and an upgrade
     keeps the choice. An operator's own rule is off until it is switched on.
     **Amended (#4574):** `upstream-down` is three rules now, each with its own switch: `upstream-power-lost`,
     `upstream-network-lost` and `host-down`. The name says what was lost, and turning one off leaves the other
     two on. With all three on, an outage groups the same alarms as before. No release had the old name, so
     nothing carries an old choice over.
     **Amended (#4578):** `upstream-down` is a shipped rule again, for lost power that nothing shows was power
     ([ADR-4578](/developer/architecture/decisions/adr-4578/)).
  3. **A rule has a time limit, and the three ship with ten minutes.** This is the one change in what they do.
     An alarm may still be noticed up to five minutes before its cause, and never more than the limit. The root it
     names is held to the five minutes alone. The limit
     holds all the way up a chain: the strictest rule on the way decides. An outage older than the limit also
     stops the search there.
  4. **An alarm keeps how it was linked:** its direct cause, the rule and the relationship. The API answers
     "why was this grouped?" and "why was this not grouped?", with the first thing about each rule that did not
     fit. A reader who may not open the cause's component sees its name and label and not the rule, as
     [ADR-3869](/developer/architecture/decisions/adr-3869/) says. A relationship to a component they may not open is left
     out, and so is anything a rule found there.
  5. **A key that nothing reads yet is refused, by name.** These are `when`, `event_type`, `caused`, the side
     `downstream`, and `cause: false`. Taken and ignored, one would link alarms its writer meant to keep apart.
     **Amended (#4166):** `caused` and the side `downstream` are read now, together
     ([ADR-4166](/developer/architecture/decisions/adr-4166/)). **Amended (#4197):** `when` is read now, and
     `type: caused_by` replaces the `cause` switch ([ADR-4197](/developer/architecture/decisions/adr-4197/)). **Amended (#4198):** `event_type` is read
     now, on a `related_to` rule only ([ADR-4198](/developer/architecture/decisions/adr-4198/)).
  6. **When a rule cannot be asked, there is no link.** An error or a read that takes too long leaves the
     alarm on its own, and people are told. An alarm must never be lost because a rule was slow.
     **Amended (#4413):** the check is not dropped. The alarm that opened, or whose raise was being told, is marked, and the rule sweep runs
     its check again, for up to fifteen seconds, with a pause that doubles from five seconds to five minutes.
     The pause runs from when a check gives up. One sweep runs at most 1,000 of them, and when one is due the
     new ones go with it, in the order the alarms opened, so point 8 holds for them too. While the pause after
     a failed second try lasts, none runs, so new alarms do not run the failed checks early. A check that
     only met an alarm other work was writing has not failed: it runs again five seconds later. The mark goes once the check works or the alarm has closed. A read
     of 20,000 alarms takes about half a second, so a check that runs past five seconds means a stalled or
     loaded database. Fifteen seconds gives it three times as long and stays at half of the thirty seconds
     after which a sweep that has not finished raises the server's own alarm. A server from before this
     change takes such a mark for an ordinary one and drops it, which during a rolling upgrade leaves those
     alarms as they were before.
  7. **The rest stays in code:** walking from one component to the next, passing through one that has no alarm,
     never going in a loop, choosing between several causes, naming one root for a chain, moving to a new
     root, and holding alarms back during a planned reboot.
  8. **The same outage gives the same answer whichever alarm opens first.** Between two causes at the same
     distance, one that opened more than five minutes before the other wins. Closer than that, their order is only
     the order they were noticed in, so a component that stopped answering wins over a port, and then the
     component's own id decides. In a real loop of dependencies, the alarm that opened first stays the root.
     **Amended (#4166):** what a dark port is under does not hang on the order, unless the connections loop,
     and the alarm on the port a component is plugged into gives way to any other cause the walk finds, however much
     nearer the port is, while the rule `connected-component-down` is on
     ([ADR-4166](/developer/architecture/decisions/adr-4166/)). **Amended (#4578):** a component is not put down to
     lost network on one it powers, so a PDU whose management port is on the switch it powers is the root
     whichever opens first ([ADR-4578](/developer/architecture/decisions/adr-4578/)).
- **How it is read:** a server keeps the rules that are on in memory, already made into the one statement that
  reads a round's alarms. That statement also reads a number that goes up with every write to the rules.
  When the number is not the one the server holds, it reads the rules again. So a change counts from the next
  alarm on every server, and no alarm reads the rules from the table.
- **Context:** a person could not see why two alarms were grouped, or stop it. The causes also had no limit: a
  display with two power supplies was put under a power strip that died a month before, and nobody was told.
- **Rejected:** a cause as a field of an event rule, since it speaks of two events and not one. Binding a
  rule to a product, since a cause that holds for one display holds for all. Checking the open
  alarms, or only the ones a rule grouped, as soon as that rule is switched off, changed or deleted. The architect
  ruled on 2026-12-28 that a rule is previewed before it changes any open alarm, and the preview is [#4197](https://github.com/hyperscaleav/omniglass/issues/4197).
  **Amended (#4197):** it is built, and an open alarm keeps to the rules it opened under
  ([ADR-4197](/developer/architecture/decisions/adr-4197/)).
