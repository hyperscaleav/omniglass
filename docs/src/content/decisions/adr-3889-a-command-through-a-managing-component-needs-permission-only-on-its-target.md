---
title: "A command through a managing component needs permission only on its target"
date: 2026-12-22
status: Accepted
summary: "Access to the commands a component hands to the component that manages it is governed by the component. `command:issue` on a display is the whole check for a command that goes through its platform: no grant on the platform is asked for, and none is gained. It replaces #3764's check on both ends. A link a match made from a value a person typed, before typists were recorded, also needs `command:issue` on the platform (amended by ADR-3889.2). A refusal names the platform by its name alone; the audit row names the person, the display and the platform."
refs: [3889, 3764, 3633, 3753, 3040]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#a-command-sent-through-a-managing-component), [commands](/concepts/telemetry/commands/#sent-through-another-component), [relationships](/concepts/fleet/relationships/#sending-through-a-managing-component), [commands in daily work](/user-guide/daily-work/commands/#sent-through-another-component)
- **Decision:** (#3889) When a component hands its commands to a component that manages it (a display a
  cloud display platform controls, a codec a meeting room platform controls), access to those commands is
  governed by the component.
  1. **The target's grant is the whole check.** `command:issue` on the display, resolved as for any
     command (outside its `component:read` a 404, readable but not commandable a 403), lets the caller send
     the display's command through the platform. The server picks the platform among all live manages
     relationships for the display, the oldest one that can pass the command on now, whatever the caller
     may do to the platform (save the one case in point 5). This replaces the check #3764 built, which asked for `command:issue` on the
     platform too, and `component:read` on it to be told its name.
  2. **Nothing else is gained.** The caller still cannot read the platform, its other components, its
     endpoints, credentials or secrets, and cannot command another display the platform manages without a
     grant on that display. A grant on the platform alone commands none of the components it manages.
  3. **The platform is named, and no more.** The command's answer and reads hide the platform from a
     caller who may not read it (`via.hidden`), as before. A refusal because the platform cannot pass the
     command on (an open outage alarm, not answering, the record never reported, the relationship gone)
     names it by its name alone, in line with [ADR-3633](/developer/architecture/decisions/adr-3633/); it
     no longer quotes the platform's endpoint or the record the platform knows the display by.
  4. **The audit row says who, what and through what.** Each command's audit row names the person, the
     display and the platform it went through (`via`), so the platform's owner can see every command that
     went through it.
  5. **A link made from a typed value also takes the platform.** A manages relationship a match made only
     from a value a person typed on the display (no compared field of the record agrees with a value the
     display reported itself) also needs `command:issue` on the platform, else a 403 that names the
     platform by its name alone. Whoever may update the display could type the id of a record the platform
     lists for another device, and the match would link it, so the display's grant would reach a device
     nobody gave them. A link made by hand takes `update` on both ends, and a value the display reported
     is its own word, so either needs the display alone. A link whose value came through another
     service's link is treated as typed.
     **Amended (#3889):** [ADR-3889.2](/developer/architecture/decisions/adr-3889-2/) replaces this interim
     gate. The match no longer makes a link from a typed value unless the person who typed it could have
     made it by hand, so every link it makes now is trusted and needs the display alone. The gate stays
     only for a link a match made before typists were recorded, whose display does not report the value
     itself.
  6. **The same rule for ports and outlets.** An action on a switch port or a power outlet that a
     component hands to the switch or power unit it plugs into (#3753) takes the same rule when it is built:
     permission on the component it is for, nothing on the switch or power unit.
- **Context:** the architect, 2026-12-22: "When we delegate commands and telemetry to a component, access
  to those commands and telemetry is governed by the component." And: "you should be able to trigger those
  commands if you have access to run commands on that display. It doesn't require the ability to see the
  whole management platform or to run commands on every display." The point is to hand an integrator the
  service work for one system without giving them the platform, its other displays, or its secrets and API
  keys. Under the two-sided check, rebooting one display through a meeting room platform took a command
  grant on the whole platform, which is the opposite.
- **Cost accepted:** a person who may command a display can make the platform act for it, and learns the
  platform's name when the platform cannot (amending [ADR-3040](/developer/architecture/decisions/adr-3040/),
  which otherwise answers a row outside read as no row). The platform does only what its driver declares it can do for
  that one display, and nothing about the platform beyond its name reaches the caller.
- **Not chosen:** keeping the check on both ends (it makes delegation of one system impossible without
  handing over the platform); a separate "may route through" permission on the platform (a second grant to
  manage for every delegation, which the ruling says the component's grant already covers).
