---
title: "A menu primitive for row actions (#3090)"
date: 2026-12-03
refs: [3090, 3061]
---

The console gains `Menu` in `web/src/components/ui/`, a wrapper over Kobalte's dropdown menu. It opens
from one button into a portalled panel (so a card or scroll box never clips it) with grouped items
under eyebrow headings and an optional heading naming the target. An item either runs and closes the
menu or carries a detail that swaps into the same panel, with Back (the focus moves to Back, and Back
hands it to the item that opened the detail). Escape returns focus to the
trigger. Its keyboard contract is covered by `Menu.test.tsx`, and its row sits in the design-system
page's wrapper table.
