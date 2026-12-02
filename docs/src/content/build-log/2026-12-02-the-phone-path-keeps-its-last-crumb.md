---
title: "On a phone the location path keeps its last crumb and its menu in view (#2592)"
date: 2026-12-02
refs: [2592]
---

Below 640px a detail page's path line (the header's second line) clipped its tail crumb to a
stub ("B.") beside the system link. It now shows the last crumb, ellipsised when long, and folds
every crumb before it into the "..." menu, which stays inside the bar; the lead system link is
capped at 30% of the line. Desktop collapse is unchanged. The rule is `collapseTrail`'s `phone`
argument, pinned in `web/src/lib/breadcrumb.test.ts`.
