---
title: "A reader sees what touched a thing it can read, by name"
date: 2026-12-18
status: Accepted
summary: "A reader who can read a component or a system sees all of its data, and each outside thing that touched it by that thing's name and label, as plain text: the component whose alarm caused one of its alarms, and each service that reported the values behind one. No id, no link, and nothing else of the outside thing travels. The reader still cannot open it. A relationship list leaves out each row whose other end the reader cannot read, with no count."
refs: [3633, 3764, 3040, 3100]
---

- **Date:** 2026-12-18 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#scopes-and-scope-operators), [relationships](/concepts/fleet/relationships/#which-services-reported-the-values-behind-an-alarm), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [health](/concepts/health-and-alarms/health/#health-carries-its-cause), [alarms](/user-guide/daily-work/alarms/#one-outage-not-a-storm)
- **Decision:** (#3633) The rule of [ADR-3040.2](/developer/architecture/decisions/adr-3040-2/), that a read
  names a related row only where its reader can open it, has one exception: what touched the row being read.
  1. **A hidden cause is named.** An alarm's `root_alarm` whose component the reader may not read
     (`component:read`) carries `component` and `component_label` and nothing else: no root alarm id, no
     `component_id`, no message, no raise or clear time. This holds on every read that returns an alarm or a
     root: `GET /alarms`, a component's and a system's alarms, the one-alarm bodies the acknowledge and snooze
     routes return, the health reads and their transitions, and the notification reads.
  2. **A hidden service is named.** An entry of an alarm's `managed_by` or `scheduled_by` for a service the
     reader may not read carries `name` and `label`, with no `id`, as a value's origin already names its
     service.
  3. **Plain text in the console.** The console names the thing by its label, or its name when it has no
     label, as it names a value's origin. A root with no id reads as "an alarm on Main PDU" and links
     nowhere; a health header reads "impacted by Main PDU" with no link.
     **Amended (2026-12-25, #4050):** the cause no longer shows in a health header. The Alarms
     card names it on the alarm's row, "caused by Main PDU", as plain text with no link.
  4. **What stays hidden.** The reader cannot open the outside thing or read any of its other data. A list of
     relationships leaves out each one whose other end the reader cannot read, and says nothing of it: no
     name and no count ([ADR-3624](/developer/architecture/decisions/adr-3624/) decision 9). (**Amended
     (#4165):** what feeds a component through a connection is named, with its port and no id. What it feeds is still
     left out, [ADR-4165](/developer/architecture/decisions/adr-4165/).) A slot's
     `hidden` and the members a health read leaves out stay counted, not named, as before. **Amended (#4472):** every relationship
     is listed and the hidden occupants and members are named,
     [ADR-4472](/developer/architecture/decisions/adr-4472/).
  5. **The guard holds it.** `TestNoReadNamesARowItsReaderCannotOpen` exempts `root_alarm`, `managed_by` and
     `scheduled_by` by key: only those name keys are dropped before the scan, so an id or any other field of a
     hidden root or service still fails it. `TestAHiddenRootOrManagerIsNamedAndNothingMore` pins the exact keys.
- **Context:** the architect, 2026-12-18: "if I have access to see room A, then I need to know everything there
  is to know about room A. It means all the data in room A. That doesn't mean I can see room B or the
  components in room B, but I need to be able to see how it impacts room A." A review of #3764 had found an
  alarm's `observed_by` (now `managed_by`) naming a service its reader could not read, and a fix had dropped such a service from
  the list, as a hidden root was dropped (#3100). That fix is undone: an operator who reads a room must see
  that its codec's alarm came from a power unit, and which one, even when the power unit sits in another room.
- **Cost accepted:** a hidden thing's name and label now show to anyone who can read what it touched, so a
  sensitive name would show too. The id, the location, the alarm's own words and every other field of it stay
  hidden.
- **Not chosen:** keeping the cause unnamed ("caused by an upstream outage"). It leaves an operator unable to
  say what is wrong with the room they own, which is the point of the alarm.
- **Amended (2026-12-22, #3869):** decisions 1, 2 and 5 are superseded by
  [ADR-3869](/developer/architecture/decisions/adr-3869/). Its one rule covers these cases and more: a
  component's systems, location and parent, a system's location and parent, what sent a command and what
  holds an endpoint. The guard knows a name-only reference by its shape, not by a list of keys. Decisions 3
  and 4 stand.
