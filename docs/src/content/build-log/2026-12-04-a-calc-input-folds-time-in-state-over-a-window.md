---
title: "A calc input folds a property's time in state over a window (#3168)"
date: 2026-12-04
refs: [3168, 3103]
---

The second slice of named windows (#3103) puts the standard windows to work. A calc rule's input can now
fold its key over a window on the server: `window` (a standard window), `zone` and `fold` go together, and
the alias binds one number. The first fold is `time_in_state("<value>")`, the share of the window's span a
property held a value, read in one aggregate statement over the owner's transitions with the value
carried into the span counted from its start, so availability over a month never loads a month of
samples into an expression. The rule's state records the resolved span and the part of it recorded data
covers (an owner created mid-window covers less), and the state route returns both. A fold is due again
at the sooner of its window's boundary and a minute on, so a calendar figure rolls over and a rolling
share moves with no new sample. A window that reaches further back than property transitions are kept is
refused at write, naming the fold, its reach and the setting that limits it. A new migration adds the
input's window, zone and fold and the state's span columns, and lets one key be folded over two windows
in one rule.
