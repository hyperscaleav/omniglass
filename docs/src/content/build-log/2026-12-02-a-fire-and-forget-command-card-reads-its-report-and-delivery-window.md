---
title: "A fire-and-forget command's opened card reads its report and its delivery window (#2975)"
date: 2026-12-02
refs: [2975, 1711]
---

The opened card of a fire-and-forget command (`reboot`, `settle_mode: "none"`) read "Settles from: nothing (it sets
no value)" and "Window: 0s", though its outpost's report settles it within a ten minute delivery window. It now
reads **Settles from** its outpost's report and **Delivery window** as the time from its issue to its deadline
(`10m`), each with a hint saying so. A command that sets a value reads its settle mode and settle window as
before. The words live in `settleRows` in `web/src/lib/commands.ts`.
