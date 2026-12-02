---
title: "The component list pages by default (#2942)"
date: 2026-12-02
refs: [2942]
---

`GET /components` had no default page size, so every console page that needed a component name
pulled the whole fleet (4.1 MB and 5,438 rows on the large scenario). It now returns at most 1,000
rows, the default and the ceiling of `limit`, and takes an `offset` to step to the rest; `total`
still counts every match, so a caller knows when to ask again. The list is ordered by name and then
id, so pages never repeat or skip a row. The console's `listComponents` reads every page, so its
pickers and outline see the same set as before. `limit=0` (no cap) is gone: the page is the cap.
This changes a released route's default, so the PR carries `BREAKING CHANGE:`.
