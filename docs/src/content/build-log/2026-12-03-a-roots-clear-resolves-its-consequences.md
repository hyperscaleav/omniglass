---
title: "When a root clears, its consequences clear with it or become roots of their own (#3101)"
date: 2026-12-03
refs: [3101, 2895]
---

`alarm` gains `promoted_at`. The rule sweep promotes a consequence whose root has cleared and whose
rule is still firing, with no clear pending, once the rule's own fire sustain has run since that clear:
it is stamped, audited as `promote` (the timeline reads "promoted to a root"), its health recomputed,
and it is told as raised through the one queue seam. A consequence whose condition cleared closes
quietly, its clear's audit naming the root. A hand-raised consequence is promoted at the first sweep
after its root clears, and one still under another outage moves to that root. Alongside, review of
the previous slice: an outage adopts a dependent's alarm row only when it can take it without waiting,
a port explains only through a rule on its link, and a clear is told unless its raise never went out.
