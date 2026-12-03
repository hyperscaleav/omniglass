---
title: "A simulated PDU outlet powers what it feeds, dark while off and back after a boot delay (#2915)"
date: 2026-11-30
refs: [2915, 2649, 1648, 2891]
---

Part 2, step 2 of #2649. The simulator is handed each component's `power` dependencies on its device
list, so the outlets it darkens are the platform's own fact, and the impairment arbiter derives each
fed component's unplugged state on every settle (`Arbiter.DeriveWants`, source `power`): dark from
the cut while every outlet feeding it is off, and for its product's boot delay once one is back on
(`spec.Identity.BootDelay`: a Boreal display 20 s, a Kestrel bar 30 s, the Relay codec 40 s). A
component fed by two outlets stays up while either is on. The Ferrite PDU stamps each switch and
declares a power face, and no longer says it "models only the outlet". A corporate standard's new
`feeds` declare the wiring once: the conference room's PDU powers the display, the bar and the codec
on outlet 1, the DSP and the control processor on 2, the amplifier on 3, which the seed records as
power dependencies, and a test fails if what the simulator is handed differs from the manifest. A
`set-outlet` reboot now darkens the fed components for the 5 s cycle plus their boot, their
endpoints held until each reads up again, and the command still settles on the PDU's walk. The
outpost's package joins the NET_ADMIN lane for the real-network twin of that test.
