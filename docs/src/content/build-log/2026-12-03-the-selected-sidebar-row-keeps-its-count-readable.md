---
title: "The selected sidebar row keeps its count readable (#3027)"
date: 2026-12-03
refs: [3027, 972]
---

A selected menu row paints daisyUI's neutral ground and neutral-content ink, but the count pill in the
catalog sidebar wore the page-ink `text-faint` tier, which on the light theme is dark ink on that dark
ground (about 1.2:1). Inside `.menu-active` the muted and faint tiers now restate over the row's own ink
at a per-theme alpha (`--og-selected-muted-alpha`, `--og-selected-faint-alpha` in `app.css`), and
`contrast.test.ts` holds both tiers against the neutral ground in both themes.
