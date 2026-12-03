---
title: "A component's Overview says whether each probe is up or down (#1729)"
date: 2026-12-02
refs: [1729, 1595]
---

Since #1595 a probe's reachable result is a property kept on transition, so the Overview Vitals card, which
reads only the metric lane, showed ICMP RTT and TCP connect time but never whether the device answered. Vitals
now also lists **ICMP Reachable** and **TCP Port Open** for each probed endpoint, from the component's
reachability read, with the last result's age. The rows are derived by `probeRows` in
`web/src/lib/component_leaf.ts`; no API changed.
