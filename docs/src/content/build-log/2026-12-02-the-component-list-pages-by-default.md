---
title: "The component list pages by default (#2942)"
date: 2026-12-02
refs: [2942]
---

`GET /components` had no default page size, so every console page that needed a component name
pulled the whole fleet (4.1 MB and 5,438 rows on the large scenario). It now returns at most 1,000
rows, the default and the ceiling of `limit`, and answers a `next_page_token` to pass back as
`page_token` for the rest, as `GET /alarms` does (the API page says pages are cursors, never
offsets); `total` still counts every match. The token names the last row read, so a row created or
removed between two pages neither repeats nor skips one, and a token whose row is gone is a 400 that
asks the caller to start again. The list is ordered by name and then id, so the order is total. The console's `listComponents` reads every page, so its
pickers and outline see the same set as before. `limit=0` (no cap) is gone: the page is the cap.
This changes a released route's default, so the PR carries `BREAKING CHANGE:`.
