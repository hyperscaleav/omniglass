---
title: "The filter combobox has an accessible name (#1971)"
date: 2026-12-02
refs: [1971]
---

The filter bar's text input was named only by its placeholder, and the placeholder is empty once a
chip is staged, so a screen reader announced an unnamed combobox (axe `label`, critical). The input
now carries its own `aria-label`, the same words as the placeholder. A new `axeViolations` test
helper runs axe-core on a rendered subtree in a unit test, so the next unnamed control fails
`make test-short` and not only the lab probe.
