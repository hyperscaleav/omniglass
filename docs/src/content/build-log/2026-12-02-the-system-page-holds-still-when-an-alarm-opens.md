---
title: "The system page holds still when an alarm opens (#2568)"
date: 2026-12-02
refs: [2568]
---

The Why slot on the system page was held at a guessed one-row height, so a one-alarm strip with its
buttons, a wrapped message or a second alarm still pushed the Components section and the map down
(measured: 390px to 394px with one alarm, to 425px with two, on a desktop width; 544px to 681px on a
phone). The slot is now one fixed height by layout, quiet or alarmed: room for three one-line rows
from 640px up, two wrapped rows on a phone, the alarm list scrolling inside it beyond that. An open
alarm timeline releases the height, since that is the operator's own action. A measured browser
check (`web/e2e/system-why-slot.spec.ts`) holds the Components section and the map at the same y
and height for no, one and two alarms, and fails on the old slot. The map's height itself did not
change with the alarm count in that check; the 181px to 50px collapse seen once was the expanded
rail squeezing the page on a phone (#1879).
