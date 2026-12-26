---
title: "A service fills a slot through its link and never joins the system"
date: 2026-12-24
status: Accepted
summary: "A meeting platform fills a system's slot through the manages relationship that links its record to the system, so one approval links it and fills the slot. It never becomes a member of the system. A slot asks for it by its component type, like any other. A system rule reads its alarms and never its values: one shipped rule for a service that is down, and one for a service that no longer lists the system, both degrading it. Everyone who can read the system sees its name in the slot."
refs: [3756, 3624, 3755, 3760, 3869, 3889, 3062]
---

- **Date:** 2026-12-24 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#how-a-service-fills-a-slot), [approvals](/admin-guide/approvals/), [health](/concepts/health-and-alarms/health/), [standards](/admin-guide/catalog/standards/#slots-what-a-conforming-system-needs-filled), [core entities](/concepts/fleet/core-entities/#system-slots-what-a-system-needs-filled), [identity and access](/concepts/access/identity-access/#who-decides-a-link)
- **Context:** a conference room's AV system that needs a meeting platform should show when the platform is missing or down.
  Slots already say what a system needs, but a slot could only be filled by a member. Putting a platform in as a
  member would add it to every system it serves, thousands of them. Each system's rules would then read all of its
  values, and each system would own it as if it sat there.
- **Decision:** (#3756)
  1. **The link is what fills the slot.** A fill hangs on a membership or on a manages relationship, exactly one of
     the two. A service's hangs on its manages relationship to the system. The database holds the two to the same
     system, and the fill goes when the link ends.
  2. **Nothing new to set.** A slot asks for a service by the component types it accepts or the products it pins,
     as it asks for a display. A slot that accepts any type asks for nothing, so a link never fills it.
  3. **Only when there is one answer.** A link fills a slot when exactly one open slot fits. With none, or with
     several, it is only a link, and a person picks the slot. A service fills one slot of a system at most.
  4. **One approval, and it says so.** The item names the slot it fills. If the slot changed since the list was
     read, the item is refused and nothing is made. It takes the same two rights as the link.
  5. **A slot added later fills from the links already there**, the oldest first when there is not room for all.
  6. **A service needs a link to go in by hand.** With none the assign is refused, and says to link one first.
  7. **A rule reads a service's alarms, never its values.** Its values are about every system it looks after, so
     none of them says anything of this one. What a record says of the system lands on the system itself.
  8. **The slot names it to every reader of the system**, by name and label, with its id and its own health only for
     someone who may read it ([ADR-3869](/developer/architecture/decisions/adr-3869/)). A person whose
     system is down because of a platform still sees that: the slot's counts and the system's own alarm say so. The
     alarm names the service to them too, and so does the message about that alarm. No grant reaches further because of a fill.
  9. **Two shipped rules say what it means, both at Average.** `service-outage`: a service this system needs is down.
     `not-listed-by-needed-service`: it works, but no longer lists this system. They are two facts, and a person does
     something different about each: wait for the platform or call its vendor, or put the system back on the platform's
     list. Components already have a rule for each (Not heard, and Not listed by its service). Two rules also let a customer raise
     one and leave the other. An outage never opens the second: a service that is down can't be said to have dropped
     anyone. Nor can it be said to list a system again, so a drop already open waits until the service is back, leaves the slot, or is
     covered there by another service, and
     nobody is told of a recovery that did not happen. A system dropped before the outage then has both alarms, and both
     are true. The outage is not the cause of the drop, so the drop stands on its own. A service has dropped a system only when it lists it under none of its links there: a record made again under a
     new ID leaves an old link behind, and nothing is wrong. The two component rules leave services out, so changing
     one of these touches no display.
  10. **Degraded, not outage.** Most systems still work without the service. A standard that does not raises the
     severity in its own override.
  11. **A link never reported on fills nothing yet.** The slot stays short, with the Warning an empty slot has, so a
     record typed wrong by hand does not read as a working platform.
  12. **One lock stands for every fill of a service.** Each write that puts a service in a slot shares it, and a
     write that changes what a slot asks for takes it alone. A slot of a standard is one row for every system
     built to it, so one edit can fill thousands, and a lock for each system would fill the database's lock table.
     With one platform on 3,000 systems, all of them read its outage within 15 seconds, and editing one was no slower
     meanwhile. Evaluating values costs about 3% more than with three shipped rules.
- **Rejected:**
  - The service as a member of each system it serves. See the context; it would also have to be left out of every
    list of what is in a system.
  - A kind of slot of its own for services, or a "services this system needs" list beside the slots. Both are a
    second way to say what a system needs.
  - Filling the first slot that fits when several do. It would be right by luck, and nobody would look again.
  - One rule for both failures. An alarm has one message, so it would have to say "is down, or no longer lists it", and
    a customer could not change one alone.
  - A setting on the slot for how much losing it matters. A rule already says that, and is changed per standard and per system.
  - Counting the service among the ones a reader may not open, as for a hidden component. "1 not visible to you"
    beside a red system tells the reader nothing about what is wrong.
