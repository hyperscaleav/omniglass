---
title: "A kept lab's refusal names its own scenario, not --scenario dev (#2987)"
date: 2026-12-02
refs: [2987, 2938]
---

A kept scale lab that no longer matches the plan is refused with a hint that fits it. A lab that
recorded the plan it was seeded with (#2938) is told the exact flags to run it again, for example
`--scenario corporate --systems 30`, or to start over with `--fresh`. A lab kept before the record
existed is told to run it at the scenario and size it was kept at, or start over; the retired
`--scenario dev` hint is gone from the refusal.
