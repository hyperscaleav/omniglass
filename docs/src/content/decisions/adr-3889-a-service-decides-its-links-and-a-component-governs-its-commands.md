---
title: "A service decides its links, and a component governs its commands"
date: 2026-12-22
status: Accepted
summary: "Two rules. `command:issue` on a component is the whole check for a command that goes through the platform that manages it, and the caller gains nothing else there. Because reads and commands follow a link, the platform's side decides links: making or approving one takes `component:update` on the service and read of what it links to, and update on either end ends it. A service links the first match of each record by itself unless its Link matches automatically is turned off, and then each one waits in Approvals."
refs: [3889, 3764, 3633, 3753, 3760, 3761, 1282]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#who-decides-a-link), [relationships](/concepts/fleet/relationships/#link-matches-automatically), [approvals](/admin-guide/approvals/), [commands](/concepts/telemetry/commands/#sent-through-another-component), [commands in daily work](/user-guide/daily-work/commands/#sent-through-another-component), [drivers](/admin-guide/catalog/drivers/), [the fleet](/user-guide/basics/fleet/)
- **Decision:** (#3889)
  1. **The component governs its commands.** Some components hand their commands to a component that
     manages them, such as a display a cloud display platform controls. `command:issue` on the display is
     then the whole check. It is resolved as for any command: a display outside the caller's
     `component:read` is a 404, and one it can read but not command is a 403. The server picks the platform
     from every live manages relationship on the display: the oldest one that can pass the command on now.
     This replaces the check #3764 built, which asked for `command:issue` on the platform too.
  2. **Nothing else is gained.** The caller cannot read the platform, its other components, its endpoints
     or its secrets. It cannot command another display without a grant on that one. The command's answer
     hides the platform from someone who may not read it. A refusal names the platform by its name alone,
     in line with [ADR-3633](/developer/architecture/decisions/adr-3633/). The audit row names the person,
     the display and the platform. The same rule holds for an action on a switch port or an outlet, when
     #3753 builds those.
  3. **The service decides its links.** Reads and commands follow a link, so whoever runs the service
     decides who its records are about. Making a manages or a schedules relationship by hand, or approving
     one, takes `component:update` on the service and read of what it links to. Update of what it links to
     is no longer asked. A caller cannot approve what it cannot see: it is counted for them, not named.
  4. **Either side ends a link.** Update on the service or on what it links to is enough, whether or not
     the caller can read the other end. Someone who sees wrong data on their own component can stop it. A
     manages link a person ended is remembered, so the match never makes it again. Removing an ended
     relationship and its history for good still takes update on both ends.
  5. **A match proposes, and one setting says whether first matches wait.** Each service whose driver
     matches records has **Link matches automatically**, on by default. On, a record with no link that fits
     one component or system links to it. Off, it waits in Approvals as a **First match**, and nothing
     links, lands or is sent through it until someone approves it. Changing the setting takes
     `component:update` on the service and writes an audit row. Turning it off leaves the links there are.
     Turning it on links the first matches that wait, but not one a person rejected: a rejected first match
     is kept the way an ended link is. An unclear match, a move and a re-point always wait, whatever the
     setting says.
  6. **A link stands once made.** No later edit of a value, and nobody's leaving, changes it. An edited
     value can only add a proposal.
- **What leaving it on means:** anyone who can edit a component the service covers can bring one of the
  service's unlinked records onto that component, and then read it and send it commands. An admin who
  wants tighter control turns the setting off and approves each first match. It is on by default so that
  setting up a platform with hundreds of devices does not take hundreds of approvals.
- **Context:** the architect, 2026-12-22: "When we delegate commands and telemetry to a component, access
  to those commands and telemetry is governed by the component." The point is to hand an integrator the
  service work for one system without giving them the platform, its other displays, or its secrets. That
  makes the link itself matter more, so the same talk settled that whoever may edit the service decides its
  links.
- **Tried and dropped:** a rule that tracked who typed or reported each compared value, and linked by
  itself only when that person or device could have made the link by hand. It guarded every way a value can
  come in, instead of the one place a link is made. Each new way in needed its own check, and a miss in
  any of them was a hole. One check at the link is smaller, and an admin can see it and turn it.
- **Not chosen:** asking for the permission on both ends of a command (one system could not be handed over
  without the platform); a separate permission to send through a platform (a second grant to keep for each
  hand-over); asking for update on both ends of a link (someone who runs the platform could not link a
  display they can only see).
