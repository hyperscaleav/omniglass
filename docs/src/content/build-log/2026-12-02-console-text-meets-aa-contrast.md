---
title: "Console text meets AA contrast in both themes (#972)"
date: 2026-12-02
refs: [972]
---

Axe's `color-contrast` rule failed on every probed console surface, in both themes, because muted
text was an opacity of the ink spelled at each use site (`text-base-content/40` to `/60`, 475 of
them): `/40` is 3.4:1 on the dark ground and 2.5:1 on the light one, and even `/60` falls short on
light. The fix is at the token. Two named tiers, `text-muted` and `text-faint`, are the ink at a
per-theme alpha defined once in `app.css` (dark 64% and 54%, light 74% and 66%), each at least 4.8:1
on `base-100`, `base-200` and `base-300`, and every old site now wears one. `contrast.test.ts`
computes the ratios from `app.css` and fails a theme edit that breaks them, and fails any
`text-base-content/<n>` of 60 or under in `web/src`. On a lab, axe's `color-contrast` over every
console route went from 1031 nodes (dark) and 1409 nodes (light) on all 48 surfaces to the counts
in the pull request. The rule and the tiers are in the design system's Muted text section.
