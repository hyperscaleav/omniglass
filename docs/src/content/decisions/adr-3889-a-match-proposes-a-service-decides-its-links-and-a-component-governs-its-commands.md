---
title: "A match proposes, a service decides its links, and a component governs its commands"
date: 2026-12-22
status: Accepted
summary: "Two rules. `command:issue` on a component is the whole check for a command that goes through the platform that manages it, and the caller gains nothing else there. Because reads and commands follow a link, a person who runs the platform decides each one: a driver's match only proposes, and making or approving a link takes `component:update` on the service and read of what it links to. Update on either end ends one. A new platform's proposals are listed on its own page, to approve in one go."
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
     and the platform. The same rule holds for an action on a switch port or an outlet, when #3753 builds
     those.
  3. **The service decides its links.** Reads and commands follow a link, so whoever runs the service
     decides who its records are about. Making a manages or a schedules relationship by hand, or approving
     one, takes `component:update` on the service and read of what it links to. Update of what it links to
     is no longer asked. A caller cannot approve what it cannot see: it is counted for them, not named.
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
     value can only add a proposal. A link a match made before this decision stands too.
- **Context:** the architect, 2026-12-22: "When we delegate commands and telemetry to a component, access
  to those commands and telemetry is governed by the component." The point is to hand an integrator the
  service work for one system without giving them the platform, its other displays, or its secrets. That
  makes the link itself matter more, so the same talk settled that whoever may edit the service decides
  every link.
- **Tried and dropped:** a rule that tracked who typed or reported each compared value, and linked by
  itself only when that person or component could have made the link by hand. It guarded every way a value can
  come in, instead of the one place a link is made. Each new way in needed its own check, and a miss in
  any of them was a hole. Linking by itself was dropped too, with a setting on each service to turn it off:
  a link carries reads and commands, so a person decides it.
- **Cost accepted:** a new platform links nothing until someone approves its list, and a component added
  later waits for one more approval.
- **Not chosen:** asking for the permission on both ends of a command (one system could not be handed over
  without the platform); a separate permission to send through a platform (a second grant to keep for each
  hand-over); asking for update on both ends of a link (someone who runs the platform could not link a
  display they can only see).
