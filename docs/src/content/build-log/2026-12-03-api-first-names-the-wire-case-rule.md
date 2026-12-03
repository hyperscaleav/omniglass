---
title: "The API-first page names the wire's case rule (#3028)"
date: 2026-12-03
refs: [3028]
---

The contributing page spelled the list conventions as `orderBy`, `pageSize` and `pageToken`, while every
query parameter and field the API serves is snake_case. It now states the rule (custom verbs in the URL are
lowerCamelCase, parameters and fields snake_case, with the AG-UI run input as the one protocol-owned
exception) and names the list parameters as served, separating the `page_token` and `limit` that exist today
from the `filter`, `order_by`, `page_size` and `fields` still to come. A docs-lint scan, its names read from the generated OpenAPI document, now fails a page that
names a served parameter in camelCase.
