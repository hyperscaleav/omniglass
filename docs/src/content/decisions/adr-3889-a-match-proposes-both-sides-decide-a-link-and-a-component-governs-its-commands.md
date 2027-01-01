---
title: "A match proposes, both sides decide a link, and a component governs its commands"
date: 2026-12-22
status: Accepted
summary: "Two rules. `command:issue` on a component is the whole check for a command that goes through the platform that manages it, and the caller gains nothing else there. Because reads and commands follow a link, a person with rights on both sides decides each one: a driver's match only proposes, and making a link, or approving or rejecting one, takes `component:update` and `command:issue` on both the service and the component. A link to a system takes update on both ends. Update on either end ends one. A new platform's proposals are listed on its own page, to approve in one go."
refs: [3889, 3764, 3633, 3753, 3760, 3761, 1282]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#who-decides-a-link), [relationships](/concepts/fleet/relationships/#when-a-driver-matches-its-records), [approvals](/admin-guide/approvals/), [commands](/concepts/telemetry/commands/#sent-through-another-component), [commands in daily work](/user-guide/daily-work/commands/#sent-through-another-component), [drivers](/admin-guide/catalog/drivers/), [the fleet](/user-guide/basics/fleet/)
- **Decision:** (#3889)
  1. **The component governs its commands.** Some components hand their commands to a component that
     manages them, such as a display a cloud display platform controls. `command:issue` on the display is
     then the whole check. It is resolved as for any command: a display outside the caller's
     `component:read` is a 404, and one it can read but not command is a 403. The server picks the platform
     from every live manages relationship on the display: the oldest one that can pass the command on now.
     This replaces the check #3764 built, which asked for `command:issue` on the platform too.
  2. **Nothing else is gained.** The caller cannot read the platform, its other components, its endpoints
     or its secrets. It cannot command another display without a grant on that one. To someone who may not
     read the platform, the command gives its name and label with no id, and a refusal gives its name, in
     line with [ADR-3869](/developer/architecture/decisions/adr-3869/). The audit row names the person, the display
     and the platform. The same rule holds for a power cycle through a switch port or an outlet, which
     [ADR-3753](/developer/architecture/decisions/adr-3753/) built.
  3. **Both sides decide a link, with edit and command rights.** A link lets a platform write about a
     component, and lets people send commands to the component through the platform. So making one by hand, or
     approving a first match, an ambiguous match, a move or a re-point, takes `component:update` and
     `command:issue` on the service and on the component. A system takes no commands itself, so a link to one
     takes `component:update` on the service and `system:update` on the system. It is one check, the same for a
     manages and a schedules relationship. Missing one is a 403 that says which right, and on what.
     Rejecting a proposal takes the same rights, since deciding it is one act either way.
     This is what keeps point 2 true: nobody can link a platform's record to a component of their own and
     then command the real device through it.
     Someone who may edit one side only sees the proposal, with what they are missing, and cannot decide it.
     They have to be able to read the service. A caller cannot approve what it cannot see: it is counted for
     them, not named. The [roles page](/admin-guide/access/roles/#roles) shows which roles hold each right.
  4. **Either side ends a link.** Update on the service or on what it links to is enough, whether or not
     the caller can read the other end. Someone who sees wrong data on their own component can stop it. A
     manages link a person ended is remembered, so the match never proposes it again. Removing an ended
     relationship and its history for good still takes update on both ends.
  5. **A match proposes and never links.** A record with no link that fits one component or system waits in
     Approvals as a **First match**, with the field and value it matched on. Nothing links, lands or is sent through it until
     someone approves it. An unclear match, a move and a re-point wait as before. A rejected proposal stays
     gone until the match finds something else.
  6. **An approved link starts when it was proposed.** Its start is when the match first proposed that same
     thing for the record, not the approval, so what the service reported while the proposal waited counts.
     For an ambiguous match it is when the chosen thing first became a choice. It is never before an earlier
     link of the record, of either type, ended. A move or a re-point starts when it was proposed, and the old
     link ends at that same time: no overlap and no gap. A link made by hand starts when it is made, unless
     that same link was waiting. The audit row has the time of the approval and names the start.
  7. **A new platform is set up from its own page.** The page lists first what waits on that one service, and
     approves all of it in one go. It is the Approvals list, narrowed to one service. The match already runs
     as records arrive, so there is nothing to start, and what turns up later lands in the same list.
  8. **A link stands once made.** No later edit of a value, and nobody's leaving, changes it. An edited
     value can only add a proposal.
  9. **A link from before this rule stands too, and is not checked again.** Such a link came from one of two
     places. In v0.2.0 a person tied a service's record to its owner with an identity binding, which took
     `component:update` on the service and update on the owner (`component:update`, or `system:update` for a
     system), and no command right. The upgrade turns each one into a link. Later, while this was in development,
     a match made links by itself. Both keep working. From this version a manages link also carries commands,
     for anyone with `command:issue` on the component. Checking each one again would stop a platform's data on
     the day of the upgrade, so an admin looks them over instead: they are listed on the platform's own page,
     and any that is wrong can be ended there.
- **Context:** the architect, 2026-12-22: "When we delegate commands and telemetry to a component, access
  to those commands and telemetry is governed by the component." The point is to hand an integrator the
  service work for one system without giving them the platform, its other displays, or its secrets. That
  makes the link itself matter more, so a person decides every link. On 2026-12-23 the architect settled who:
  someone with edit and command rights on both ends, since most of the time the same admins own both.
- **Tried and dropped:** a rule that tracked who typed or reported each compared value, and linked by
  itself only when that person or component could have made the link by hand. It guarded every way a value can
  come in, instead of the one place a link is made. Each new way in needed its own check, and a miss in
  any of them was a hole. Linking by itself was dropped too, with a setting on each service to turn it off:
  a link carries reads and commands, so a person decides it.
- **Cost accepted:** a new platform links nothing until someone approves its list, and a component added
  later waits for one more approval. Someone who holds only some of the rights asks
  someone who holds them all to approve. An older link that ties a platform's record to the wrong component lets whoever may
  command that component command the wrong device, until an admin ends it.
- **Not chosen:** asking for the permission on both ends of a command (one system could not be handed over
  without the platform); a separate permission to send through a platform (a second grant to keep for each
  hand-over); letting whoever may edit the service decide its links with read of the component (built first:
  someone who may edit a platform but not command it could link its record of a boardroom display to a spare
  component of their own, then reboot the display through it); a different rule for each kind of link.
- **Amended by [ADR-4036](/developer/architecture/decisions/adr-4036/):** the word is pending, not waiting, and what is pending on a
  service is on its Relationships tab, not at the top of its page.
- **Amended by [ADR-4167](/developer/architecture/decisions/adr-4167/):** a connection a switch proposes takes the same
  rights, and also takes them on both ends of a connection that approving it ends.
