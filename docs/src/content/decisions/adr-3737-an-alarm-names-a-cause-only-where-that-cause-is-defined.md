---
title: "An alarm names a cause only where that cause is defined"
date: 2026-12-17
status: "Accepted, amended (#3752, #4174)"
summary: "One alarm caused another only by a defined cause: what its rule reads, the kind of relationship, and what the caused alarm's rule reads. Three ship, as correlation rules with a time limit and a switch (ADR-4174). Everything else stands alone and people are told, and so does an alarm that opened more than five minutes before the outage."
refs: [3737, 2895, 3099, 3101, 3663, 3730, 3736, 3638, 3752, 3756]
---

- **Date:** 2026-12-17 | **Status:** Accepted, amended | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms), [alarms](/user-guide/daily-work/alarms/#one-outage-not-a-storm), [core entities](/concepts/fleet/core-entities/#connections-and-hosts-what-a-component-needs), [health](/concepts/health-and-alarms/health/#health-carries-its-cause)
- **Context:** points 2 and 3 of [ADR-2895](/developer/architecture/decisions/adr-2895/) let any outage on an
  upstream explain every alarm below it, whatever either was about. So a worn lamp on a display behind a dead
  switch read as caused by the switch, and nobody was told about the lamp. A switch that ran hot hid the
  alarms of everything plugged into it. Saying "caused" when we do not know is worse than saying nothing: it
  hides a real fault.
- **Decision:** (#3737)
  1. **Three defined causes, in one list** (`internal/correlate`). A component that stops answering
     (`endpoint-reachable`) causes what depends on it by `path`, `power` or `host` to stop answering. A dark
     switch port (`link-state`) causes what is plugged into that port to stop answering. A component that
     stops answering causes what it feeds by `signal` to have no signal (`signal-state`).
     **Amended (#3752):** only along the roles `media` and `audio`, since `control` carries commands
     ([ADR-3752](/developer/architecture/decisions/adr-3752/)). The server and the docs table read the same list.
     **Amended (2026-12-29, #4165):** the list says `network`, `ac_power`, `host`, `video` and `audio`, where it said
     `path`, `power`, `host` and `signal` ([ADR-4165](/developer/architecture/decisions/adr-4165/)).
     **Amended (#4174):** the three are now shipped correlation rules in a table, each with a time limit and a switch
     ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
  2. **Anything else stands alone.** It has its own line and people are told. This includes an alarm raised by
     hand, since no rule says what it is about. The key must be the shipped one: an operator's own key of the
     same name is not a cause.
     **Amended (#4174):** an operator's own rule can link other keys too ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
  3. **The outage must still be an outage.** Except for a port, the first alarm must be at a level that takes
     its component out, as before.
     **Amended (#4174):** the shipped rules ask for this. An operator's own rule says what the first alarm must do to
     its component, or leaves it out ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
  4. **An alarm that opened more than five minutes before its root is not caused by it.** A component can be
     noticed a little before the switch that took it down, but not an hour before. This replaces "no time
     window". The time is compared with the root the alarm would name, not with the alarm next above it, so no
     alarm is shown under one that opened more than five minutes after it. An alarm whose root moves under
     one that opened too late for it stands alone and is told. A root that clears and fails again is a new outage.
     **Amended (#4174):** the time is compared with the direct cause too, by the five minutes or the rule's time limit,
     whichever is shorter ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
  5. **A chain is causes end to end.** A PDU takes down a switch, which takes down a display, and all name the
     PDU. Each step must be a defined cause, so "no signal" passes nothing on by itself.
  6. **System alarms do not change.** They still take their root from their members' alarms, then from a rule
     that explains them. (**Amended (#3756):** but for the alarm of a rule that fires on what a service lists. A
     member's alarm is not why the service dropped the system,
     [ADR-3756](/developer/architecture/decisions/adr-3756/).)
  7. **An upgrade checks what is open.** A migration marks every component with a caused alarm, and the
     check that runs when a relationship is removed (#3663) goes over them. An alarm the list does not cover
     stands alone and is told, once.
- **Rejected:** a field on the rule or a setting for the causes: nobody can add one yet, and how people will is
  [#3736](https://github.com/hyperscaleav/omniglass/issues/3736). Guessing from alarms that open close together: that is a correlation,
  not a cause. Comparing the time with the alarm next above: a chain could then show an alarm
  under a root that opened long after it.
  **Amended (#4174):** the causes are rules an operator can add to, and the time is compared with both alarms
  ([ADR-4174](/developer/architecture/decisions/adr-4174/)).
- **Not changed here:** a component with two supplies or two paths, and a chain through a component that is
  still up, are [#3638](https://github.com/hyperscaleav/omniglass/issues/3638).
