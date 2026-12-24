---
title: "A driver's match links a service's records, inside the service's location"
date: 2026-12-17
status: "Accepted"
summary: "The driver says how a record is told from another, by comparing values and never names. Exactly one component or system that fits is proposed, and a person with rights on both ends approves it ([ADR-3889](/developer/architecture/decisions/adr-3889/) ended linking by itself); two or more never link, and neither are two records that fit one thing. It looks only at the service's location and below, which the query enforces, and every change that widens that takes update on all it adds. A person's link is never touched, and a link a person ended is never made again."
refs: [3760, 3756, 3624, 3639, 3761, 3087, 1395, 1282, 3294, 3062, 4038]
---

- **Date:** 2026-12-17 | **Status:** Accepted | **Pages:** [relationships](/concepts/fleet/relationships/#when-a-driver-matches-its-records), [the driver spec](/developer/integration/driver-spec/#a-driver-that-matches-its-records), [identity and access](/concepts/access/identity-access/#placing-a-service-that-matches-its-records), [collection](/concepts/collection/#shared-api-collection-one-component-many-owners), [workers](/developer/architecture/workers/), [time](/developer/architecture/time/)
- **Context:** a UCC platform reports on every room and codec of a company. Each one had to be linked by hand
  before its values landed anywhere. Yet the platform says each codec's serial number, and so does the codec.
  Linking them by itself is easy to get wrong in two ways. A wrong guess puts one codec's values on another,
  and nobody sees it. And whoever holds the service's token writes every word it sends, so a match decided by
  what it sends must not let it choose whose page its values land on.
- **Decision:** (#3760)
  1. **The driver declares it.** Match lines sit under `provides`, beside the record key. There is no switch to
     turn on. (**Amended (#3889):** a match no longer links by itself. It proposes each link as data
     arrives, and a person with edit and command rights on both ends approves it,
     [ADR-3889](/developer/architecture/decisions/adr-3889/). Read "links" below as "proposes to link".) The
     lines are tried in order, and the first line that finds anything settles it.
  2. **Values, never names.** Each line holds one plain equals between a value of the record and one of the
     candidate. The server keeps both sides by value, for the compared keys only, and looks them up. It never
     compares every record with every component. Asks are made distinct by value first and counting stops at
     two, so a value hundreds share, such as `N/A`, costs one lookup. (Revised 2026-12-21, with the approvals
     inbox, [#3761](https://github.com/hyperscaleav/omniglass/issues/3761): counting now stops one past the 20
     candidates a record keeps, so whoever approves sees every one; a shared value still costs one
     lookup per distinct value.) It keeps the compared values of every
     record, with no bound, so every record is matched. One not heard for seven days goes, unless a live link
     names it, a bounded batch at a time, when the service next reports a record no link names
     ([#3773](https://github.com/hyperscaleav/omniglass/issues/3773)). **Amended (#3820):** what a record sends
     is now stored, so only one with nothing stored goes after seven days. One that sent values goes whole, once
     the service has not reported it for the retention window, and one that was ever linked stays
     ([ADR-3820](/developer/architecture/decisions/adr-3820/), decision 10).
  3. **One links, two never do.** (**Amended (#3889):** one waits for approval.) None and several both stay unmatched and say why. A component whose reported and
     typed values differ is not one clear answer, so it is not linked either. Two records of one service that fit
     one component are several too: neither links, since that component's values would flip between them.
  4. **The managing component's location is the fence.** A match looks at the managing component's own location
     and below, or that of the nearest component above it. That is often the top location; a location below it
     matters when one install holds several customers or colleges. Only a service at the top of the fleet with no location matches everywhere.
     One inside a component with no location anywhere above matches nothing. The fence is in the query that finds
     and again in the one that writes. (**Amended (#3889):** the match writes no link, so the fence bounds
     what it proposes. A person may link anything they hold the rights for.)
  5. **Widening the fence takes update on what is added.** Making, moving or re-typing a service so that it can
     match more takes `component:update` and `system:update` over all it newly reaches. So does every other change
     that widens it: moving a location or a system under a service's location, and adding or changing a driver's
     match lines or giving a product such a driver. Each is checked under the placement lock, over what is added.
  6. **A person's link wins.** A match never moves or ends a link, whoever made it. It says when it would no longer
     make it. A link a person ended, whoever made it, is not made again, even once it is removed: a small row
     (service, record, target) is kept for it.
  7. **A value cannot prove its own link.** A value that came through a link counts only if the links behind it
     lead back to something the component said itself or a person typed, and not through the link in question.
     (**Amended (#4038):** a record's own ID, such as a room's ID on a platform, counts only from the service
     that gave it, since two platforms of one product each give their own. A one-time backfill marks every record
     the match found something for, so the next pass judges it again under this rule.)
     (**Amended (#3889):** a person approves each link now, so a live link counts, but never the record's own.)
  8. **A match makes a manages relationship and nothing else** (revised 2026-12-19, when observation and
     management became the one `manages` type). The one row lands the record's values and, when the driver says
     how, carries the component's commands; a command still takes `command:issue` on both components
     (**Amended (#3889):** it now takes `command:issue` on the component it is for alone). A match
     never makes a `schedules` relationship: a booking service's rooms are related by a person (or the lab
     seed) until bookings come ([#3062](https://github.com/hyperscaleav/omniglass/issues/3062)). A match to a
     system makes only the relationship, never a slot fill. (**Amended (#3756):** approving it also fills the one
     open slot of the system that asks for this service, on that same relationship,
     [ADR-3756](/developer/architecture/decisions/adr-3756/).) A match that would close a loop of managing
     components is not made, as a person would be refused.
  9. **It runs after the landing**, every 5 seconds, over what changed. So a landing never waits on it.
     It writes no audit row, since no person did it; the relationship's history has it. A round that fails is
     split in half until the failing record is found, and that record is set aside and tried again later, so
     one bad record never holds up the rest.
  10. **An unmatched record keeps its latest values to read.** The latest value of each metric and property it
     sent, with no history, events or logs, beside its compared values, for people who may update the managing
     component, as the unmatched list asks (**amended (#3889):** approving the match takes more than that).
     They go when it links or leaves the unmatched list. **Amended (#3820):** every value, event and log
     line the record sent is kept beside them, with its history, and goes to what the record is linked to
     ([ADR-3820](/developer/architecture/decisions/adr-3820/)).
- **Rejected:**
  - Matching by name, even as a last line. Names are shared and changed, and the link would look as sure as one
    made by serial number. Offering it as a suggestion is for later.
  - Matching while the record lands. Every landing would pay for a lookup that almost always finds nothing new.
  - Taking a component's location from its system for the service itself. Being added to a system would then
    widen where a service's values can land, and nobody would be asked. Where a component being looked for sits may
    come from its system.
  - Letting the sender say where a record belongs. A stolen token would then reach the whole fleet.
