---
title: "A command reads as what was asked, so a reboot is not read as on (#2915)"
date: 2026-11-30
refs: [2915, 2891]
---

The architect's ruling of 2026-11-30 on #2915. A command whose type carries its value in a param (a
`value_param`, with or without a `value_map`) reads on a component's Commands list as that param as
the operator gave it, then the instance param by the row noun of the table it names: `set-outlet
reboot, outlet 1`, where it read `set-outlet to on`, its intended value, which hid the power cycle.
The opened row repeats it as **Asked**. The settle reason is unchanged ("observed on, the intended
value"), and a command that sets one value still reads "to" it. Its phase tooltip, awaiting its observation,
says the cycle it waits to see in the same terms ("Waiting to see outlet 1 off, then on after 10 s"),
the delay the mapped value's own, else the type's; a value the type does not map keeps "reads <value>".
