---
title: "An ambiguous component name lists its candidates (#2858)"
date: 2026-12-02
refs: [2858]
---

Opening `/components/<name>` for a name more than one component shares ended on "More than one
component has this name; open it from Explore." and nothing else. The page now lists the components
the name could mean, each by its label with the location it sits at (the chain of location labels),
each linking to its own page. `DetailGate` takes an optional `candidates` slot for this; the
location and system pages, which pass none, keep their message. The lab's corporate world names every
component uniquely, so the lab no longer produces the case on its own; the page test and the live
capture use two components sharing a name.
