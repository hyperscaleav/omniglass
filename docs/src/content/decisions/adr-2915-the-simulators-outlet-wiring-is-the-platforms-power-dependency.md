---
title: "The simulator's outlet wiring is the platform's power dependency"
date: 2026-11-30
status: "Folded into [Simulation](/concepts/collection/simulation/)"
summary: "Accepted: the simulator is handed each component's power dependencies on its device list and darkens it by them, rather than reading a second copy of the wiring from the world file. A fed component is unplugged, derived by the impairment arbiter on every settle, while every outlet feeding it is off and for its product's boot delay after one returns. A lab standard's feeds are the one declaration the seed turns into those dependencies."
refs: [2915, 2649, 1648]
---

- **Date:** 2026-11-30 | **Status:** Folded into [Simulation](/concepts/collection/simulation/) | **Pages:** [simulation](/concepts/collection/simulation/#an-outlet-powers-what-it-feeds), [lab](/developer/contributing/lab/manifest/#the-manifest-format), [commands](/concepts/telemetry/commands/#the-hold-set-follows-connections-and-hosts)
- **Decision:**
  1. **One fact, read twice.** Which outlet feeds which component is a `power` dependency
     (ADR-1648) on the fed component. The server's simulator device list carries, for each
     component, the outlets its power dependencies name (the source's component id and the
     outlet), and the simulator wires exactly those. The world file carries no wiring. A lab
     standard declares its `feeds` once and the seed records them as the dependencies, so the
     scenario, the platform and the simulator cannot disagree, and an operator's edit to a
     dependency rewires the simulation on the next pull.
  2. **Derived, not held.** The impairment arbiter gains a derived-wants source
     (`Arbiter.DeriveWants`): on every settle the engine reads each power source's outlets (a
     family's `Outlets` face) and wants each fed component unplugged under the source `power`,
     dated from the cut, while every outlet feeding it is off and for its product's boot delay once
     one is back on. Several outlets keep a component up while any is on, and an outlet switched
     on while another still held it costs no boot. The run mode settles on its beat while anything
     is wired.
  3. **The boot delay is product data.** `spec.Identity.BootDelay`, on a family or a model of it;
     none answers the moment power returns.
- **Context:** #2649 Part 2 needs a console reboot of a PDU outlet to darken the room's gear for real.
  The issue offered the world file (a second list, generated from the scenario) or the platform's
  edges. The edges are already the fact a power command's hold set reads, and the device list
  already carries the simulator's other server facts (the operator's impairment, a webhook's
  subscription), so reading them there leaves nothing to generate twice and keeps a hand-built fleet
  (a test, an operator's lab) wired the same way as a seeded one. Dark is the network's unplugged,
  needing `NET_ADMIN` like every unplug; a component-level power-off that answered no protocol
  without it was weighed and left out, since ping on loopback would still answer.
