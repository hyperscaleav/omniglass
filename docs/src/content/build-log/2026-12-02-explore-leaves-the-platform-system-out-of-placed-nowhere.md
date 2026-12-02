---
title: "Explore no longer lists the platform system as placed nowhere (#2989)"
date: 2026-12-02
refs: [2989, 2934]
---

The default lab's Explore showed "Placed nowhere you can see: 1 system, no components yet". The one
system was the reserved platform system that holds Omniglass's own parts, which is placed nowhere by
design and which the platform refuses to move, so there was nothing for an operator to place. Every
other system the corporate world seeds already sits at its site's room (a test pins it). Explore now
leaves the platform system out of the outline and its system count, so the default lab shows no
unplaced group; a system an operator really left unplaced still shows in it. The platform's health
stays on the Platform page.
