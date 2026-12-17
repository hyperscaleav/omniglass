---
title: "A driver's match links a service's records, inside the service's location"
date: 2026-12-17
status: "Accepted"
summary: "The driver says how a record is told from another, by comparing values and never names. Exactly one component or system that fits is linked; two or more never are. It looks only at the service's location and below, which the query enforces, and widening that takes update on all it adds. A person's link is never touched."
refs: [3760, 3624, 3639, 3761, 3087, 1395, 1282, 3294]
---

- **Date:** 2026-12-17 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#when-a-driver-links-things-by-itself), [the driver spec](/developer/integration/driver-spec/#a-driver-that-matches-its-records), [identity and access](/concepts/access/identity-access/#placing-a-service-that-links-things-by-itself), [collection](/concepts/collection/#shared-api-collection-one-component-many-owners), [workers](/developer/architecture/workers/), [time](/developer/architecture/time/)
- **Context:** a UCC platform reports on every room and codec of a company. Each one had to be linked by hand
  before its values landed anywhere. Yet the platform says each codec's serial number, and so does the codec.
  Linking them by itself is easy to get wrong in two ways. A wrong guess puts one codec's values on another,
  and nobody sees it. And whoever holds the service's token writes every word it sends, so a match decided by
  what it sends must not let it choose whose page its values land on.
- **Decision:** (#3760)
  1. **The driver declares it.** Match lines sit under `provides`, beside the record key. There is no switch to
     turn on. They are tried in order, and the first line that finds anything settles it.
  2. **Values, never names.** Each line holds one plain equals between a value of the record and one of the
     candidate. The server keeps both sides by value, for the compared keys only, and looks them up. It never
     compares every record with every component.
  3. **One links, two never do.** None and several both stay unmatched and say why. A component whose reported and
     typed values differ is not one clear answer, so it is not linked either.
  4. **The service's location is the fence.** A match looks at the service's own location and below, or that of the
     nearest component above it. Only a service at the top of the fleet with no location matches everywhere.
     One inside a component with no location anywhere above matches nothing. The fence is in the query that finds
     and again in the one that writes.
  5. **Widening the fence takes update on what is added.** Making, moving or re-typing a service so that it can
     match more takes `component:update` and `system:update` over all it newly reaches.
  6. **A person's link wins.** A match never moves or ends a link, whoever made it. It says when it would no longer
     make it. A link a match made and a person ended is not made again.
  7. **A value cannot prove its own link.** A value that came through a link counts only if the links behind it
     lead back to something the component said itself or a person typed, and not through the link in question.
  8. **Management comes with it** when the driver manages by the same record key. A command still takes
     `command:issue` on both components.
  9. **It runs after the landing**, every 5 seconds, over what changed. So a landing never waits on it.
     It writes no audit row, since no person did it; the relationship's history has it.
- **Rejected:**
  - Matching by name, even as a last line. Names are shared and changed, and the link would look as sure as one
    made by serial number. Offering it as a suggestion is for later.
  - Matching while the record lands. Every landing would pay for a lookup that almost always finds nothing new.
  - Taking a component's location from its system for the service itself. Being added to a system would then
    widen where a service's values can land, and nobody would be asked. Where a component being looked for sits may
    come from its system.
  - Letting the sender say where a record belongs. A stolen token would then reach the whole fleet.
