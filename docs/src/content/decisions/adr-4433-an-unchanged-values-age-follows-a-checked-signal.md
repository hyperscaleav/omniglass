---
title: "An unchanged value's age follows a signal that it was read again"
date: 2026-12-30
status: Accepted
summary: "A watch may name topics in observed. The server then says, at most once each 30 s a topic, that a property value there was read again, with no value and no time, and the page reads its route again. The signal crosses servers on the bus. Chosen over carrying the times, which would need the stream to repeat the read's series choice and redaction."
refs: [4433, 2731, 3091]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [views](/developer/architecture/views/), [API](/developer/architecture/api/), [UI](/developer/architecture/ui/)
- **Decision:** `/views:watch` takes `observed`, a subset of its component and system topics. It sends
  `observed` events: a topic, no value and no time. The page reads again what shows the age. At most
  one event each 30 seconds a topic, whatever was read in between. The event has no id and is not
  replayed. The server that lands a reading publishes its owners on the bus, and every server keeps only
  those one of its open streams follows.
- **Context:** A property that does not change stores no sample and moves no topic. Its last observed
  time still moves ([ADR-3091](/developer/architecture/decisions/adr-3091/)), so an open page showed an
  age that grew while collection was checking the value. The console may not read on a timer
  ([ADR-2731](/developer/architecture/decisions/adr-2731/)).
- **Alternative: carry the times in the event.** It would save the read. It was not taken. The time a
  row shows belongs to the series the read picked among several observers, and a value another component
  reported has its source hidden from a reader who may not see that component. The stream would have to
  repeat both rules. The read already has them, so authorization and redaction stay in one place.
- **A system hears its members.** A system's At a glance is mostly its members' values, and many
  systems have none of their own. So an observed system topic also hears a check of any member the
  caller's `component:read` admits, the members that read shows. The event names the system, never the
  member. The stream reads the members when it opens, and again before it says a change to that system,
  which is how a member joins or leaves.
- **Cost:** An open page reads what shows its ages again at most once each 30 seconds while values
  there are being read: a system's At a glance is one read (about 14 KB for one lab meeting system), and
  a property widget up to three reads a followed component. A batch that stores a time pays one publish
  on the bus, whether or not anyone follows. Opening a watch that follows a system's checks, and each
  change to that system after, reads its members: 4 statements, 12 rows returned for 12 members,
  the same among 500 or 5,000 other components.
- **Limits:** Only a property read sends the signal. A metric read again sends none, so where an owner
  reports only metrics, their ages still grow on a page that does not read on its own schedule. A member with no starred value is followed too, so its check can cost one read that
  moves no age. A component that leaves the caller's scope without a change to the system stays
  followed until the stream ends, at most 15 minutes, as its change notices do; the read refuses it.
