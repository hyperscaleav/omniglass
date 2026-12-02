---
title: "No ARIA attribute on an element whose role disallows it (#1970)"
date: 2026-12-02
refs: [1970]
---

A Platform health server-panel row carried `aria-expanded` on its `tr`, which a row takes only inside
a treegrid, so assistive tech dropped the state (axe `aria-conditional-attr`, 83 nodes with every
section open). The disclosure is now a native button inside the row's first cell, visually hidden,
that carries `aria-expanded`; the row's click still opens the chart, a button's Enter and Space reach
it as that click, and the row keeps its focus ring while the button has focus. The health-count span
named itself with an `aria-label` and no role (`aria-prohibited-attr`); it now has the `img` role its
single-glyph sibling already had. Both are pinned by jsdom axe tests.
