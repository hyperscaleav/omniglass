---
title: "Every section of a detail page reads the one time range (#2750)"
date: 2026-12-03
refs: [2750, 2741, 3061]
---

The component and system events and logs reads take `since` and `until`, default to the last 24 hours
and refuse `since` after `until`, on the same range type the health read uses. The console's occurrence
lists read the page's range and label it, a component's Activity offers the picker, and every tab on both
pages opens on the last 24 hours; the 30-day Activity opening (ADR-2741) is reversed by ADR-2750. Uptime
stays the fixed 30-day KPI. The `fleet-history` shot moves with the new default and is recaptured on main.
