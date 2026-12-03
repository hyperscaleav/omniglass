---
title: "An emit's name[instance] suffix fills the instance (#1252)"
date: 2026-11-29
refs: [1252, 2877]
---

The third slice of the table-instances epic, ADR-2877 point 4's static instance. A driver names which
of several values of one key an emit is with a suffix: `fan-speed[intake]` and `fan-speed[exhaust]` land
two series of the one catalog key `fan-speed` on the component, the endpoint that collected them in
`source`.

**One grammar.** The spec's write parses the suffix once, for every emit of every poll and listener:
the name splits at its last `[`, a `]` must end it, the bare name and the instance are non-empty and
bracket-free, and an instance naming a transport is refused (an endpoint is an observer). Each refusal
names the function and the emit. The catalog, the writer ruling and a calc rule's collision check are
held to the bare name. A function with an `identity` refuses a suffix, since its records fan out to each
owner's own value.

**The wire.** The bake writes the bare name and the instance into the task (an unsuffixed emit bakes to
the bytes it always did, so its task keeps its hash), the interpreter carries the instance, and the
outpost sends it in the wire's `instance`, which the consumer already let win. The webhook receiver
sends it the same way; before, it stamped its endpoint as every emit's instance, which liveness reads as
no value of a non-probe key since #2885, so an unidentified webhook value now lands at the empty
instance with the endpoint as its source.

**Liveness.** A static instance is live while its driver's current spec still emits it and ends when
the spec stops: dropping `fan-speed[exhaust]` takes exhaust out of every owner-level read at once, its
history kept. The empty instance is the bare key's emit, so a spec emitting only `fan-speed` keeps no
suffixed instance live. Rules already keyed by instance: a rule on `fan-speed` raises one alarm per hot
instance, named by it.

**Still ahead.** The seeded drivers that wait on per-instance emits move with their own slices: the
Ferrite PDU's outlets with #2891 and the simulated PoE switch's ports with #2892; the Polaris DSP's
channel strips stay with their class set (#1360). Table rows, whose instances come from a read rather
than the spec, are #2886.
