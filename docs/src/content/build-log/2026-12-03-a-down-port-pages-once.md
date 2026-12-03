---
title: "A switch port going dark under a dependent pages once, for the port (#2895)"
date: 2026-12-03
refs: [2895]
---

A shipped event rule, `port-link-down`, watches `link-state` and fires after 15 s down on a port that a
path dependency names, raising one `high` alarm on the switch about that port (high so a storm's root never ranks below its
consequences; a port alarm explains its own port alone, whatever its level). The rule criteria
environment gains `component.dependent_ports`, the component's ports a declared dependency names, read
in the statements that already bind the component's name and type, so a port nothing is plugged into
raises nothing. The alarm is the root the dependent's alarms are consequences of: the storm under a
pulled cable is one page.
