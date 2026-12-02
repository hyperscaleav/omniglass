---
title: "A kept lab remembers the plan it was seeded with (#2938)"
date: 2026-12-02
refs: [2938]
---

A kept learner lab told its own size from another by checking that each planned system sat in its
planned room, so a learner who moved a system to another room got a refusal and had to start over
with `--fresh`. The lab's mark now carries the scenario, the size, the scene and a digest of the plan
(four nullable columns on `lab_mark`, a forward migration), written when the seed lays the fleet
down. The next run compares that record: another scenario or size is refused, naming both, and the
room placement is no longer read, so a moved system stays moved. The seed only creates what is
missing, so it never moves a system back.

A lab kept before the record existed has none and is judged by room placement as before; the first
re-run of it writes the record. The site-outpost check (a simulated component the plan's world does
not name) is independent of where anything sits and runs either way. The digest is recorded for the
reader, not compared: a newer release that adds a room to the same scenario and size reconciles
rather than refusing.
