---
title: "A dark port's cause is found from the wiring alone"
date: 2026-12-30
status: Accepted
summary: "A power strip that loses power is one root alarm, and the switch ports facing what it fed are under it. What caused a dark port is found again from nothing each time, in an order that says nothing of which alarm opened first. An answer that keeps undoing itself leaves the port on its own, and people are told."
refs: [4166, 4174, 3752, 3637, 3638, 4165]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [alarms](/user-guide/daily-work/alarms/#one-outage-not-a-storm), [rules and severity](/admin-guide/automation/rules/#correlation-rules)
- **Decision:** (#4166)
  1. **A fourth correlation rule ships, `connected-component-down`.** A component's outage explains link down on
     the switch port it is plugged into, only when that outage already has a cause and the cause is not this port's
     alarm. With no such cause the port stays the root, so a pulled cable still points at the port.
  2. **The side `downstream` and `caused` are read now, and only together.** A rule on that side must also say
     `same_port`. Without `caused` a pulled cable would be blamed on the device it cut off. `caused: false`, and
     `caused` on the side `upstream`, are refused by name, as
     [ADR-4174](/developer/architecture/decisions/adr-4174/) does for a key nothing reads.
  3. **For this rule, a dead power feed does not count while another shows no outage.** (Architect,
     2026-12-30.) The component's own alarm still goes under the dead strip, until
     [#3638](https://github.com/hyperscaleav/omniglass/issues/3638). A second feed that is dead but that nothing
     reports counts as live, so the port keeps an alarm of its own, until
     [#3637](https://github.com/hyperscaleav/omniglass/issues/3637). Both power protocols of the connection
     catalog count as a feed, `ac_power` and `poe`. No connection stores `poe` today, so in practice a feed is
     an AC connection. A feed is out when it shows an outage, or when it has feeds of its own and all of them are
     out. So a transfer switch with one of its two PDUs dead still counts as live.
  4. **What a dark port is under is asked from nothing.** The chooser lets go of the port alarms in reach, asks
     the components, then asks the ports, and goes on until nothing moves. It takes the ports in one fixed order, by
     component and port. So the answer does not depend on which alarm opened first. Where two dark ports could each
     explain the other, that same order decides. Components wired in a loop, each above the other, are the
     exception: there the outage that came first stays the root, as before this rule, and what the ports are under can
     follow from that.
  5. **A port whose answer keeps undoing itself stands alone.** Wiring with loops in it can do that. People are told, which
     is the safe side.
  6. **A strip plugged into the switch it takes down is under its own port.** The strip lost its link, so its
     port alarm is the root. The switch's other ports, facing what the strip fed, go under that port alarm, though all of
     them are alarms of one switch. No alarm is ever its own root, at any depth.
  7. **A strip that comes back does not take a port's cause away.** Two strips die, and a display and its port go
     under the first. When the second comes back and the display stays dark, the port stays where it is until the
     first strip clears. Asking at once would tell people of the port each time a power cut ends one strip at a
     time. A connection recorded late asks nothing again, as with every other rule.
- **Context:** a power strip that lost power showed up as several causes: the strip, and link down on each port
  facing a dark device. Which one was the root changed from run to run, since it hung on which alarm opened first.
- **Rejected:** taking a device's outage as the cause of its port with no `caused`, since the device and its port each
  explain the other and a pulled cable would lose its port. Letting the first alarm opened win, since that order is
  only the order in which polls noticed the outage.
