---
title: "An expanded event stays open through a poll (#2936)"
date: 2026-12-02
refs: [2936]
---

Expanding an event on a system or component page closed again within seconds. The list polls, and
each answer carried new row objects, so the list rebuilt every row and the open detail went with it;
a row's id also held its position, which a newer event shifts.

A row's id now names it by what it says (time, key, message), a repeated identical line takes a
running suffix, and `keepRows` in `web/src/lib/occurrence.ts` (the pure core) hands back the previous
object for a row a re-read left unchanged. The list keeps that row's DOM, so a detail and any alarm
timeline opened inside it stay open until the operator closes them or the page is reloaded. Polling
itself is unchanged.
