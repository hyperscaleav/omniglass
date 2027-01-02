---
title: "An outlet switched off is the cause of what it feeds"
date: 2027-01-02
status: Accepted
summary: "An outlet that reads off with a component plugged into it raises an alarm on the PDU. Shipped correlation rules make it the cause of the component on that outlet: within 10 minutes, or within 24 hours once a battery is at 10% or less. A power cycle sent from Omniglass holds the alarm back."
refs: [4175, 4411, 4174, 2927]
---

- **Date:** 2027-01-02 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#an-outlet-switched-off), [rules and severity](/admin-guide/automation/rules/#the-rules-that-ship), [what makes a rule run again](/concepts/rules/#what-makes-a-rule-run-again)
- **Decision:** (#4175)
  1. **A shipped event rule, `outlet-off`.** It fires when `outlet-state` reads `off` for 15 s on an outlet a
     power cord comes from (`component.connection_ports.ac_power.source`), and clears when the outlet reads
     `on` or nothing is plugged into it. The alarm is `average`, as `port-link-down` is: the PDU reads degraded.
  2. **Two shipped correlation rules, both `caused_by` over `ac_power` with the same port.**
     `outlet-switched-off`: a component that reports no `battery-charge`, within 10 minutes.
     `outlet-off-battery-empty`: one whose charge was read at 0.1 or less as its alarm opened, within 24 hours.
     One rule cannot say both, since the time limit differs and a `when` cannot read the time.
  3. **A power cycle holds the alarm.** While the newest command Omniglass sent the outlet that is still inside
     its hold is a reboot (`set-outlet`) or a `power-cycle`, the rule does not fire. A switch off sent after it
     is the newer one and is not held.
  4. **A power cord taken away counts as a network link does** for a rule that reads the ports
     ([ADR-4411](/developer/architecture/decisions/adr-4411/)).
- **Context:** nothing read whether an outlet was off, so a component that went dark had no cause to point to.
- **Rejected:** one rule for both cases, which would need a day's limit for a component on mains and so blame an
  outlet left off for a failure hours later.
- **Limits:** a component with a second supply on another outlet is grouped under the outlet that went off if
  its own alarm opens within 10 minutes of it ([#3637](https://github.com/hyperscaleav/omniglass/issues/3637)).
  A switch port with its PoE turned off has no such alarm ([#3769](https://github.com/hyperscaleav/omniglass/issues/3769)).
  Polling behind an outlet that is off goes on.
  A component behind a UPS that still runs is grouped under the switched off outlet feeding the UPS, if it
  stops answering within the time limit: the walk passes a component with no alarm.
  A component with two battery packs is never grouped by either rule, since neither can name a pack.
  A notification rule that asks for `high` severity only is told of neither the `average` outlet alarm nor the
  `high` alarm it caused ([#3108](https://github.com/hyperscaleav/omniglass/issues/3108)).
