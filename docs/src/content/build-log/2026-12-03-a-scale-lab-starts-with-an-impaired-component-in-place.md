---
title: "A scale lab starts with an impaired component in place (#3074)"
date: 2026-12-03
refs: [3074]
---

Restarting a scale lab with a simulated camera still unplugged left `lab run` at "105 of 106
simulated components up" until someone plugged it back in: readiness counted only the scene's own
faults as accounted for, not an impairment a presenter had left. A listed component its simulator
reports impaired (an impairment on its record, or one the simulator applies) is now down by an
injected fault: counted apart, never waited on, and read afresh each poll so plugging it back in
makes it wait like any other. The progress line reads "104 of 106 simulated components up, 2 down
by an injected fault", and a timeout names the components that are not up for any other reason
beside the count of those down by fault, which still hold readiness.
