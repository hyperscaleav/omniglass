---
title: "A checkName advisory no longer says whether an unreadable parent exists (#3008)"
date: 2026-12-02
refs: [3008, 1964, 1343]
---

`POST /locations:checkName`, `/systems:checkName` and `/components:checkName` resolved the parent and
the location they were asked about with no scope, so a caller holding only the route's `:update`
learned whether a parent outside its read existed (200 against 404) and, by asking about child names,
which names sat under it. The reference now resolves within the caller's read scope on its tier, so an
unreadable reference and one to nothing get the same answer, byte for byte; whether the name is free
is still answered across the whole bucket, readable or not, because the unique constraint is
([ADR-3008](/architecture/decisions/#adr-3008-a-checkname-advisory-resolves-its-reference-within-read)).
Tests: `TestACheckNameReferenceOutsideReadIsNotDisclosed`, `TestLocationCheckNameIsScopedToPlacement`
and `TestSystemCheckNameIsScopedToPlacement` (`internal/api`).
