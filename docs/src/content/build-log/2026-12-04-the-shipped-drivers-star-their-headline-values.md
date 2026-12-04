---
title: "The shipped drivers star their headline values (#3160)"
date: 2026-12-04
refs: [3160, 3069]
---

Every shipped driver with a spec now stars the few keys an operator reads at a glance: a display's
power and input, a codec's call state and participant count, a switch's link state, a PDU's outlet
state. The boot seed upserts them with the rest of the spec, so a lab's driver reads list them from
first boot, and a test fails on any shipped driver that stars nothing or stars a key its spec does
not emit. The [declarative menu](/architecture/collection/#drivers-the-declarative-menu) table lists
each driver's stars, rendered from the seed.
