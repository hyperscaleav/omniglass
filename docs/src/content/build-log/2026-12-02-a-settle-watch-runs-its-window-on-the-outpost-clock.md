---
title: "A settle watch runs its window on the outpost's own clock (#2912)"
date: 2026-12-02
refs: [2912, 2891]
---

A delivered command's settle watch carried `until`, a server timestamp (issue plus the window), that the
outpost compared to its own clock. An outpost clock ahead by more than the window read nothing fast; one
behind kept reading past the window. The wire now carries `for_ms`, the window left when the server answers
the pull (computed in the same statement from the database clock, issue plus the window less now; a window
already closed delivers no watch), and the outpost counts it from receipt on its clock, so the two clocks
are never compared. Chosen over correcting the outpost by a server time on the pull, which needs a skew
estimate the pull does not otherwise carry. A redelivered command re-arms the watch with the time that is
left then, so a lost report shortens nothing. `until` leaves the wire in the same change (no production
install yet; outposts and server ship together).
