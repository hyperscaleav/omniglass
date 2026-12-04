---
title: "A switch port is a path dependency, and the switch's tables propose them (#2875)"
date: 2026-12-03
refs: [2875, 2877, 2861, 2895]
---

A path dependency now names the switch port a component is plugged into, as a power dependency names
its outlet, and the dependency list reads the port's link as the switch reports it: a component's
Dependencies card marks **port ge2 down** on its switch, and the switch's card marks it on the
component, which is what explains a camera gone dark. The Gantry PoE driver reads two more tables,
the switch's LLDP neighbors and its forwarding table, and a server pass proposes each component they
find on one port, with the table entries as evidence, in a new `dependency_proposal` table an
operator works from the card (**Accept**, **Dismiss**), the API (`/dependency-proposals`, `:accept`,
`:dismiss`) or the CLI (`omniglass dependency-proposal`). Nothing is applied until someone accepts it,
and a change in the tables is a new proposal, never a rewrite
([ADR-2875](/architecture/decisions/#adr-2875-a-switch-port-is-a-path-dependency-and-discovery-proposes-edges-an-operator-decides)).
The simulated switch drops a port's link while its peer is dark, so unplugging a camera in the lab
shows its port down.
