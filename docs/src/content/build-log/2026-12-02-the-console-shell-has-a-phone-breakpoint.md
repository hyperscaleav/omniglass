---
title: "The console shell has a phone breakpoint (#1879)"
date: 2026-12-02
refs: [1879]
---

Below 768px the nav rail is no longer a fixed column that squeezed the page to a sliver (the main
area was 150px wide at 390px, and 22px at 360px with the document scrolling sideways). It is a
drawer the top bar opens ("Open navigation"), always expanded, closed by a navigation or Esc; the
page body takes the viewport. At 768px and up nothing moves, and the persisted collapse choice
still applies there. A measured browser check (`web/e2e/phone-shell.spec.ts`) fails on the fixed
rail and passes with the drawer.
