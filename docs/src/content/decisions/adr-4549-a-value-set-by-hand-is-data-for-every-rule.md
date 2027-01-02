---
title: "A value set by hand is data for every kind of rule"
date: 2027-01-01
status: Accepted
summary: "Setting or clearing a property by hand runs every rule that reads it, and every kind of rule reads the hand-set value before a reported or calculated one."
refs: [4549]
---

- **Date:** 2027-01-01 | **Status:** Accepted | **Pages:** [rules](/concepts/rules/), [properties](/concepts/telemetry/properties/)
- **Decision:** a value a person sets by hand counts as data for event rules, calculated values and system rules. Setting it runs the rules that read it. Clearing it runs them again on the newest reported or calculated value; with neither, the alarm lets go. While it stands, a new reading does not take its place.
- **Context:** the page showed the hand-set value ([ADR-3343](/developer/architecture/decisions/adr-3343/)) while some rules read the reading under it, and some ran on neither set nor clear. Two limits stay ([#4582](https://github.com/hyperscaleav/omniglass/issues/4582)): no rule reads a contract default, and a window, a fold over time and an event rule's preview read only reported and calculated values. Both were left out because they change what rules read far beyond a set or a clear. Only a value set for the whole property counts: a pin on one instance is an endpoint's key pin. On upgrade, every component and system with a value of a whole property set by hand, standing or cleared, is evaluated once, since setting or clearing it ran no rule before. So is a component with a command's intended value, which rules used to read. The look changes nothing that is right already: it opens an alarm a reading should hold, and closes one with nothing reported behind it, as `link_ended`. A plan evaluates the event rules of the components it creates just after it commits, not inside it, so a large plan does not hold a lock for each component and rule.
