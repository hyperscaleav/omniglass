---
title: "A server's bare address opens the console (#3386)"
date: 2026-12-08
refs: [3386, 2145]
---

`GET /` now redirects to `/web/`, so the address a person types (the host alone) lands on the console
instead of a plain 404. It is a 302 rather than a permanent redirect, so a later landing page can take
`/` without a cached redirect in the way. Found on the public demo, where an edge redirect covered it
until this shipped.
