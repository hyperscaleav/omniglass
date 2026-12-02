---
title: "The Activity range picker sits with the history it sets (#2943)"
date: 2026-12-02
refs: [2943]
---

A system's Activity tab (and its blade over Explore) showed a "Last 30 days" pill on the tab rail while
its Events and Logs panels said "No events in the last 24 hours". The pill sets only the health
history; the events and logs read a fixed 24 hours, so a reader took an empty panel under a 30-day pill
for a month with no events.

On Activity the picker now sits above the uptime and history, beside a "History range" label, and
the tab rail carries none there. Overview and the Timeline keep it on the rail, where it governs the
whole tab. The range, its default and its address are unchanged; the events and logs still read 24
hours (a ranged events read is a separate change to the API).
